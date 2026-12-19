// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package rdp

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/rand/v2"
	"testing"
	"time"
)

type keyCounter struct{ asked int }

func (*keyCounter) ReadH264(ctx context.Context) (*H264Frame, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (k *keyCounter) RequestKeyFrame() { k.asked++ }

func TestH264PumpQueue(t *testing.T) {
	src := &keyCounter{}
	p := &h264Pump{src: src, wake: func() {}}
	p.restart()
	if src.asked != 1 {
		t.Fatalf("asked for %d key frames at the start, want 1", src.asked)
	}
	delta := &H264Frame{Width: 64, Height: 64, Data: []byte{1}}
	key := &H264Frame{Width: 64, Height: 64, Data: []byte{2}, Key: true}

	if p.add(delta) {
		t.Fatal("queued a frame before the first key frame")
	}
	if !p.add(key) || !p.add(delta) {
		t.Fatal("did not queue a key frame and the frame after it")
	}
	f, err := p.next()
	if err != nil || f == nil || !f.Key || !bytes.Equal(f.Data, key.Data) {
		t.Fatalf("next = %+v, %v; want the key frame", f, err)
	}
	p.release(f)

	// A key frame replaces the frames that wait.
	p.add(delta)
	p.add(key)
	if len(p.queue) != 1 || !p.queue[0].Key {
		t.Fatalf("queue after a key frame has %d frames, want the key frame only", len(p.queue))
	}

	// A full queue is dropped, with the frames up to the next key frame.
	for range h264MaxQueue - 1 {
		if !p.add(delta) {
			t.Fatal("did not queue a frame below the limit")
		}
	}
	asked := src.asked
	if p.add(delta) || len(p.queue) != 0 {
		t.Fatalf("frame above the limit: queue has %d frames, want 0", len(p.queue))
	}
	if src.asked != asked+1 {
		t.Fatalf("asked for %d key frames after a full queue, want 1", src.asked-asked)
	}
	if p.add(delta) {
		t.Fatal("queued a frame after a full queue and before a key frame")
	}
	if !p.add(key) {
		t.Fatal("did not queue the key frame after a full queue")
	}

	// A paused queue takes nothing and continues with a key frame.
	p.setPaused(true)
	if p.add(key) {
		t.Fatal("queued a frame while paused")
	}
	asked = src.asked
	p.setPaused(false)
	if src.asked != asked+1 {
		t.Fatalf("asked for %d key frames after a pause, want 1", src.asked-asked)
	}
	if p.add(delta) || !p.add(key) {
		t.Fatal("after a pause, want the queue to start at a key frame")
	}
}

func TestWireToSurfaceAVC420(t *testing.T) {
	data := []byte{0, 0, 0, 1, 0x65, 0xAA}
	pdu := wireToSurfaceAVC420(&H264Frame{Width: 1920, Height: 1080, Data: data})
	want := []byte{
		0x01, 0x00, 0x00, 0x00, // cmdId: WireToSurface1; flags
		0x2D, 0x00, 0x00, 0x00, // pduLength
		0x01, 0x00, // surfaceId
		0x0B, 0x00, // codecId: AVC420
		0x20,                                           // pixelFormat
		0x00, 0x00, 0x00, 0x00, 0x80, 0x07, 0x38, 0x04, // destRect
		0x14, 0x00, 0x00, 0x00, // bitmapDataLength
		0x01, 0x00, 0x00, 0x00, // numRegionRects
		0x00, 0x00, 0x00, 0x00, 0x80, 0x07, 0x38, 0x04, // regionRects
		avc420QP, 100, // quantQualityVals
	}
	want = append(want, data...)
	if !bytes.Equal(pdu, want) {
		t.Fatalf("PDU\n got %x\nwant %x", pdu, want)
	}
	if n := binary.LittleEndian.Uint32(pdu[4:]); int(n) != len(pdu) {
		t.Fatalf("pduLength = %d, PDU has %d bytes", n, len(pdu))
	}
}

func TestCanSendH264(t *testing.T) {
	g := &gfxHandler{nextFrame: 1}
	if !g.canSendH264() {
		t.Fatal("can't send the first frame")
	}
	now := time.Now()
	// Frames 1 to 20 are sent, frame 10 is acknowledged, and the round
	// trip is 100ms.
	g.sentAny, g.nextFrame, g.lastAcked, g.lastAckAt, g.rtt = true, 21, 10, now, 100*time.Millisecond
	g.sentAt = map[uint32]time.Time{}
	for id := uint32(11); id <= 20; id++ {
		g.sentAt[id] = now.Add(-150 * time.Millisecond)
	}
	if g.canSend() {
		t.Fatal("the limit for captured frames allows 10 frames without an acknowledgement")
	}
	if !g.canSendH264() {
		t.Fatal("can't send with acknowledgements one and a half round trips behind")
	}
	g.sentAt[11] = now.Add(-400 * time.Millisecond)
	if g.canSendH264() {
		t.Fatal("can send with acknowledgements four round trips behind")
	}
	g.suspendAck = true
	if !g.canSendH264() {
		t.Fatal("can't send to a client that suspended acknowledgements")
	}
}

func TestH264PumpBuffers(t *testing.T) {
	p := &h264Pump{src: &keyCounter{}, wake: func() {}}
	p.add(&H264Frame{Data: make([]byte, h264PoolMax+1), Key: true})
	p.add(&H264Frame{Data: make([]byte, 100)})
	for range 2 {
		f, _ := p.next()
		p.release(f)
	}
	for _, f := range p.free {
		if cap(f.Data) > h264PoolMax {
			t.Fatalf("the queue kept a buffer of %d bytes", cap(f.Data))
		}
	}
	if len(p.free) != 2 {
		t.Fatalf("%d frames to use again, want 2", len(p.free))
	}
}

func TestZGFXStored(t *testing.T) {
	z := newZGFX()
	var d zgfxDecoder
	// Random bytes compress only as a match of their earlier copy, which
	// has the stored messages between it and its repeat: the stored bytes
	// count in the history of both sides.
	random := make([]byte, 3000)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range random {
		random[i] = byte(rng.Uint32())
	}
	for i, m := range []struct {
		msg    []byte
		stored bool
	}{
		{random, false},
		{bytes.Repeat([]byte("abcdefgh"), 500), true},
		{bytes.Repeat([]byte{7, 8, 9}, 60000), true}, // multipart
		{random, false},
	} {
		enc := z.segment(m.msg, m.stored)
		if m.stored && len(enc) < len(m.msg) {
			t.Fatalf("message %d: stored %d bytes as %d", i, len(m.msg), len(enc))
		}
		if i == 3 && len(enc) > len(m.msg)/10 {
			t.Fatalf("message %d: compressed %d bytes to %d", i, len(m.msg), len(enc))
		}
		if got := d.decode(t, enc); !bytes.Equal(got, m.msg) {
			t.Fatalf("message %d: round trip mismatch", i)
		}
	}
}
