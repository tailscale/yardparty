// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"image"
	"testing"

	"github.com/tailscale/yardparty/rdp"
)

func TestDXGICapturerBoundsPendingAndWakes(t *testing.T) {
	const w, h = 4, 4
	c := &dxgiCapturer{
		wake: make(chan struct{}, 1),
		w:    w,
		h:    h,
		pix:  make([]byte, w*h*4),
		gen:  1,
	}

	var dst rdp.Frame
	gen := 0

	// Snapshot while !ok should return false, record lastSnap, and signal wake.
	if c.snapshot(&dst, &gen) {
		t.Fatal("snapshot returned true while !ok")
	}
	if c.lastSnap.IsZero() {
		t.Fatal("snapshot did not set lastSnap")
	}
	select {
	case <-c.wake:
	default:
		t.Fatal("snapshot did not signal wake")
	}

	// Mark ready and take initial full frame.
	c.ok = true
	c.pix[0] = 0xAA
	if !c.snapshot(&dst, &gen) {
		t.Fatal("initial snapshot returned false")
	}
	if dst.DirtyValid {
		t.Fatal("initial snapshot should be a full frame")
	}
	if dst.Pix[0] != 0xAA {
		t.Fatalf("dst.Pix[0] = %#x, want 0xAA", dst.Pix[0])
	}

	// Overflow pending rects and moves beyond maxPending.
	rect := image.Rect(0, 0, 1, 1)
	mv := rdp.Move{Src: image.Pt(0, 0), Dst: rect}
	for range maxPending + 100 {
		c.recordLocked([]image.Rectangle{rect}, []rdp.Move{mv})
	}
	if !c.full {
		t.Fatal("expected c.full after exceeding maxPending")
	}
	if len(c.pending) != 0 || len(c.moves) != 0 {
		t.Fatalf("pending=%d moves=%d after overflow; want 0, 0", len(c.pending), len(c.moves))
	}

	// Next snapshot must deliver a full frame and reset c.full.
	c.pix[4] = 0xBB
	if !c.snapshot(&dst, &gen) {
		t.Fatal("snapshot after overflow returned false")
	}
	if dst.DirtyValid {
		t.Fatal("snapshot after overflow should be a full frame")
	}
	if dst.Pix[4] != 0xBB {
		t.Fatalf("dst.Pix[4] = %#x, want 0xBB", dst.Pix[4])
	}
	if c.full {
		t.Fatal("c.full was not cleared by snapshot")
	}

	// Subsequent small update should be incremental again.
	c.pix[0] = 0xCC
	c.recordLocked([]image.Rectangle{rect}, nil)
	if !c.snapshot(&dst, &gen) {
		t.Fatal("incremental snapshot returned false")
	}
	if !dst.DirtyValid || len(dst.Dirty) != 1 || dst.Dirty[0] != rect {
		t.Fatalf("got DirtyValid=%v Dirty=%v, want true [%v]", dst.DirtyValid, dst.Dirty, rect)
	}
	if dst.Pix[0] != 0xCC {
		t.Fatalf("dst.Pix[0] = %#x, want 0xCC", dst.Pix[0])
	}
}
