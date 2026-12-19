// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package rdp

import (
	"context"
	"sync"
	"time"
)

// This file forwards a desktop's own H.264 stream to the client with the
// AVC420 codec of the graphics pipeline ([MS-RDPEGFX] 2.2.4.4), for
// desktops that come with a hardware encoder, such as a KVM.

// H264Frame is one picture of an H.264 stream.
type H264Frame struct {
	// Width and Height are the size of the picture in pixels.
	Width, Height int

	// Data is the access unit as an Annex B byte stream: NAL units,
	// each after a start code. The stream is 4:2:0 and has no frame
	// reordering, so each access unit decodes to the next picture.
	Data []byte

	// Key reports that the picture is an IDR picture that comes with
	// its parameter sets, so decoding can start from it.
	Key bool
}

// H264Source is an optional interface for desktops whose screen is
// already encoded as H.264. For a client that decodes H.264 the server
// forwards the frames as they are and doesn't call Capture after the
// first time, which gives the session its size. Other clients get
// Capture's frames.
type H264Source interface {
	// ReadH264 waits for the next frame of the stream. The frame is
	// valid until the next call. ReadH264 returns ctx's error when ctx
	// is done. The server calls it from a goroutine of its own, which
	// may still be in the call when the server closes the desktop.
	ReadH264(ctx context.Context) (*H264Frame, error)

	// RequestKeyFrame asks the encoder to make a key frame soon. The
	// server calls it when a client starts and after it dropped frames,
	// from the goroutine that calls ReadH264.
	RequestKeyFrame()
}

// h264MaxQueue is the number of frames that may wait for the client's
// acknowledgements. With more, the server drops them all and asks for a
// key frame.
const h264MaxQueue = 30

// h264PoolMax is the largest frame whose buffer the queue uses again. Key
// frames are many times the size of the others; without the limit every
// buffer would grow to the size of a key frame.
const h264PoolMax = 64 << 10

// h264KeyRetry is how long the server waits for a key frame before it
// asks again.
const h264KeyRetry = 2 * time.Second

// h264Pump reads a source's frames into a queue for the frame loop.
type h264Pump struct {
	src  H264Source
	wake func() // tells the frame loop that the queue or err changed

	mu       sync.Mutex
	queue    []*H264Frame
	free     []*H264Frame
	needKey  bool // frames are dropped until the next key frame
	askedKey time.Time
	paused   bool
	err      error
}

func newH264Pump(ctx context.Context, src H264Source, wake func()) *h264Pump {
	p := &h264Pump{src: src, wake: wake}
	p.restart()
	go p.run(ctx)
	return p
}

func (p *h264Pump) run(ctx context.Context) {
	for {
		f, err := p.src.ReadH264(ctx)
		if err != nil {
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			p.wake()
			return
		}
		if p.add(f) {
			p.wake()
		}
	}
}

// add queues a copy of f and reports whether it did.
func (p *h264Pump) add(f *H264Frame) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paused {
		return false
	}
	if p.needKey && !f.Key {
		if time.Since(p.askedKey) > h264KeyRetry {
			p.askKeyLocked()
		}
		return false
	}
	if f.Key {
		// The key frame replaces what the client didn't get yet.
		p.dropLocked()
		p.needKey = false
	} else if len(p.queue) >= h264MaxQueue {
		p.dropLocked()
		p.askKeyLocked()
		return false
	}
	var c *H264Frame
	if n := len(p.free); n > 0 {
		c, p.free = p.free[n-1], p.free[:n-1]
	} else {
		c = new(H264Frame)
	}
	c.Width, c.Height, c.Key = f.Width, f.Height, f.Key
	c.Data = append(c.Data[:0], f.Data...)
	p.queue = append(p.queue, c)
	return true
}

func (p *h264Pump) dropLocked() {
	for _, f := range p.queue {
		p.freeLocked(f)
	}
	clear(p.queue)
	p.queue = p.queue[:0]
}

func (p *h264Pump) freeLocked(f *H264Frame) {
	if cap(f.Data) > h264PoolMax {
		f.Data = nil
	}
	p.free = append(p.free, f)
}

func (p *h264Pump) askKeyLocked() {
	p.needKey = true
	p.askedKey = time.Now()
	p.src.RequestKeyFrame()
}

// next returns the oldest frame in the queue, or nil if there is none,
// and the source's error. The caller gives the frame back with release.
func (p *h264Pump) next() (*H264Frame, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil, p.err
	}
	f := p.queue[0]
	p.queue = append(p.queue[:0], p.queue[1:]...)
	return f, nil
}

func (p *h264Pump) release(f *H264Frame) {
	p.mu.Lock()
	p.freeLocked(f)
	p.mu.Unlock()
}

// restart drops the queue and continues with the next key frame, for a
// client that lost the picture it had.
func (p *h264Pump) restart() {
	p.mu.Lock()
	p.dropLocked()
	p.askKeyLocked()
	p.mu.Unlock()
}

// setPaused stops or continues the queue. A client that asked for no
// output gets a key frame first when it wants output again.
func (p *h264Pump) setPaused(paused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if paused == p.paused {
		return
	}
	p.paused = paused
	p.dropLocked()
	if paused {
		p.needKey = true
	} else {
		p.askKeyLocked()
	}
}

// wireToSurfaceAVC420 is the WireToSurface1 PDU that shows f on the
// whole surface.
func wireToSurfaceAVC420(f *H264Frame) []byte {
	w := &writer{b: make([]byte, 0, 32+len(f.Data))}
	w.u16(gfxSurfaceID)
	w.u16(gfxCodecAVC420)
	w.u8(gfxPixelFormatXRGB)
	w.u16(0)
	w.u16(0)
	w.u16(uint16(f.Width))
	w.u16(uint16(f.Height))
	w.u32(uint32(4 + 8 + 2 + len(f.Data)))
	// RFX_AVC420_METABLOCK: one region, the whole picture.
	w.u32(1)
	w.u16(0)
	w.u16(0)
	w.u16(uint16(f.Width))
	w.u16(uint16(f.Height))
	w.u8(avc420QP)
	w.u8(100) // quality
	w.bytes(f.Data)
	return gfxPDU(gfxWireToSurface1, w.b)
}

// avc420QP is the quantization parameter reported for each region. The
// server doesn't know the encoder's, and clients only use the value for
// statistics.
const avc420QP = 22
