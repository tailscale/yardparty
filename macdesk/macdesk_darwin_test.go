// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin && cgo

package macdesk

import "testing"

func TestPermissions(t *testing.T) {
	screen, ax := Permissions()
	t.Logf("macOS permissions: Screen Recording=%v, Accessibility=%v", screen, ax)
}

func TestClipboard(t *testing.T) {
	var d Desktop
	const want = "yardparty macOS clipboard 世界"
	seq, err := d.SetClipboardText(want)
	if err != nil {
		t.Fatalf("SetClipboardText: %v", err)
	}
	if got := d.ClipboardSequence(); got != seq {
		t.Errorf("ClipboardSequence = %d, want %d", got, seq)
	}
	got, ok := d.ClipboardText()
	if !ok || got != want {
		t.Fatalf("ClipboardText = (%q, %v), want (%q, true)", got, ok, want)
	}
}

func TestPointer(t *testing.T) {
	var d Desktop
	st, err := d.Pointer()
	if err != nil {
		t.Fatalf("Pointer: %v", err)
	}
	if st.Shape != nil {
		if st.Shape.Width <= 0 || st.Shape.Height <= 0 {
			t.Fatalf("invalid cursor dimensions: %dx%d", st.Shape.Width, st.Shape.Height)
		}
		if len(st.Shape.BGRA) != st.Shape.Width*st.Shape.Height*4 {
			t.Fatalf("cursor BGRA len = %d, want %d", len(st.Shape.BGRA), st.Shape.Width*st.Shape.Height*4)
		}
		t.Logf("cursor %dx%d hot=(%d,%d) at (%d,%d)",
			st.Shape.Width, st.Shape.Height, st.Shape.HotX, st.Shape.HotY, st.X, st.Y)
	}
}

func TestCapture(t *testing.T) {
	screen, _ := Permissions()
	if !screen {
		t.Skip("Screen Recording permission not granted on this host")
	}
	d, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	t.Logf("captured macOS display: %dx%d", f.Width, f.Height)
}
