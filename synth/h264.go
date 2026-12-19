// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package synth

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/tailscale/yardparty/rdp"
)

// H264 is a synthetic desktop that also has its screen as an H.264
// stream, like a desktop with a hardware encoder. The stream holds
// uncompressed (I_PCM) pictures only, so it needs no real encoder; every
// frame is a key frame.
type H264 struct {
	*Desktop

	// Interval is the time between frames. If zero, 100ms is used.
	Interval time.Duration

	keyRequests atomic.Int64
	frames      int
	buf         []byte
	frame       rdp.H264Frame
}

// NewH264 returns a synthetic desktop of the given size with an H.264
// stream.
func NewH264(w, h int) *H264 {
	return &H264{Desktop: New(w, h)}
}

func (d *H264) ReadH264(ctx context.Context) (*rdp.H264Frame, error) {
	interval := d.Interval
	if interval == 0 {
		interval = 100 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(interval):
	}
	f, err := d.Desktop.Capture()
	if err != nil {
		return nil, err
	}
	d.Desktop.mu.Lock()
	d.buf = encodePCM(d.buf[:0], f, d.frames)
	d.Desktop.mu.Unlock()
	d.frames++
	d.frame = rdp.H264Frame{Width: f.Width, Height: f.Height, Data: d.buf, Key: true}
	return &d.frame, nil
}

func (d *H264) RequestKeyFrame() { d.keyRequests.Add(1) }

// KeyFrameRequests returns the number of RequestKeyFrame calls.
func (d *H264) KeyFrameRequests() int { return int(d.keyRequests.Load()) }

// h264Bits writes the bits of an H.264 header.
type h264Bits struct {
	b    []byte
	cur  uint32
	ncur uint
}

func (w *h264Bits) u(n uint, v uint32) {
	for i := int(n) - 1; i >= 0; i-- {
		w.cur = w.cur<<1 | v>>uint(i)&1
		if w.ncur++; w.ncur == 8 {
			w.b = append(w.b, byte(w.cur))
			w.cur, w.ncur = 0, 0
		}
	}
}

// ue writes v as an unsigned Exp-Golomb code.
func (w *h264Bits) ue(v uint32) {
	v++
	n := uint(0)
	for v>>(n+1) != 0 {
		n++
	}
	w.u(n, 0)
	w.u(n+1, v)
}

// align writes zero bits up to the next byte.
func (w *h264Bits) align() {
	for w.ncur != 0 {
		w.u(1, 0)
	}
}

// trailing writes the stop bit of an RBSP and aligns.
func (w *h264Bits) trailing() {
	w.u(1, 1)
	w.align()
}

// appendNAL appends a NAL unit with the header byte and the RBSP to dst,
// after a start code and with emulation prevention bytes.
func appendNAL(dst []byte, header byte, rbsp []byte) []byte {
	dst = append(dst, 0, 0, 0, 1, header)
	zeros := 0
	for _, c := range rbsp {
		if zeros >= 2 && c <= 3 {
			dst = append(dst, 3)
			zeros = 0
		}
		dst = append(dst, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return dst
}

// encodePCM appends f to dst as an H.264 access unit: parameter sets and
// one IDR slice of I_PCM macroblocks in the baseline profile. Colors are
// converted as [MS-RDPEGFX] 3.3.8.3.1 says (BT.709, full range). n is
// the number of the frame.
func encodePCM(dst []byte, f *rdp.Frame, n int) []byte {
	mbW, mbH := (f.Width+15)/16, (f.Height+15)/16

	sps := &h264Bits{}
	sps.u(8, 66)   // profile_idc: baseline
	sps.u(8, 0xC0) // constraint_set0_flag, constraint_set1_flag
	sps.u(8, 51)   // level_idc
	sps.ue(0)      // seq_parameter_set_id
	sps.ue(0)      // log2_max_frame_num_minus4
	sps.ue(2)      // pic_order_cnt_type: output order is decoding order
	sps.ue(0)      // max_num_ref_frames
	sps.u(1, 0)    // gaps_in_frame_num_value_allowed_flag
	sps.ue(uint32(mbW - 1))
	sps.ue(uint32(mbH - 1))
	sps.u(1, 1) // frame_mbs_only_flag
	sps.u(1, 1) // direct_8x8_inference_flag
	if cropR, cropB := mbW*16-f.Width, mbH*16-f.Height; cropR != 0 || cropB != 0 {
		sps.u(1, 1) // frame_cropping_flag; offsets are in units of 2 pixels
		sps.ue(0)
		sps.ue(uint32(cropR / 2))
		sps.ue(0)
		sps.ue(uint32(cropB / 2))
	} else {
		sps.u(1, 0)
	}
	sps.u(1, 0) // vui_parameters_present_flag
	sps.trailing()
	dst = appendNAL(dst, 0x67, sps.b)

	pps := &h264Bits{}
	pps.ue(0)   // pic_parameter_set_id
	pps.ue(0)   // seq_parameter_set_id
	pps.u(1, 0) // entropy_coding_mode_flag: CAVLC
	pps.u(1, 0) // bottom_field_pic_order_in_frame_present_flag
	pps.ue(0)   // num_slice_groups_minus1
	pps.ue(0)   // num_ref_idx_l0_default_active_minus1
	pps.ue(0)   // num_ref_idx_l1_default_active_minus1
	pps.u(1, 0) // weighted_pred_flag
	pps.u(2, 0) // weighted_bipred_idc
	pps.ue(0)   // pic_init_qp_minus26 (se)
	pps.ue(0)   // pic_init_qs_minus26 (se)
	pps.ue(0)   // chroma_qp_index_offset (se)
	pps.u(1, 1) // deblocking_filter_control_present_flag
	pps.u(1, 0) // constrained_intra_pred_flag
	pps.u(1, 0) // redundant_pic_cnt_present_flag
	pps.trailing()
	dst = appendNAL(dst, 0x68, pps.b)

	s := &h264Bits{b: make([]byte, 0, mbW*mbH*385+16)}
	s.ue(0)                 // first_mb_in_slice
	s.ue(7)                 // slice_type: I, as all slices of the picture
	s.ue(0)                 // pic_parameter_set_id
	s.u(4, 0)               // frame_num
	s.ue(uint32(n & 0xFFF)) // idr_pic_id
	s.u(1, 0)               // no_output_of_prior_pics_flag
	s.u(1, 0)               // long_term_reference_flag
	s.ue(0)                 // slice_qp_delta (se)
	s.ue(1)                 // disable_deblocking_filter_idc: no deblocking
	pixel := func(x, y int) (r, g, b int) {
		p := f.Pix[min(y, f.Height-1)*f.Stride+min(x, f.Width-1)*4:]
		return int(p[2]), int(p[1]), int(p[0])
	}
	for my := range mbH {
		for mx := range mbW {
			s.ue(25) // mb_type: I_PCM
			s.align()
			for y := my * 16; y < my*16+16; y++ {
				for x := mx * 16; x < mx*16+16; x++ {
					r, g, b := pixel(x, y)
					s.b = append(s.b, byte((54*r+183*g+18*b)>>8))
				}
			}
			for _, cr := range []bool{false, true} {
				for y := my * 16; y < my*16+16; y += 2 {
					for x := mx * 16; x < mx*16+16; x += 2 {
						var r, g, b int
						for i := range 4 {
							pr, pg, pb := pixel(x+i&1, y+i>>1)
							r, g, b = r+pr, g+pg, b+pb
						}
						c := (-29*r - 99*g + 128*b) >> 10
						if cr {
							c = (128*r - 116*g - 12*b) >> 10
						}
						s.b = append(s.b, byte(max(0, min(c+128, 255))))
					}
				}
			}
		}
	}
	s.trailing()
	return appendNAL(dst, 0x65, s.b)
}
