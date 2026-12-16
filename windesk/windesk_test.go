// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestStructSizes checks that Go struct definitions match the Win32 ABI.
func TestStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(bitmapInfoHeader{}); got != 40 {
		t.Errorf("BITMAPINFOHEADER is %d bytes, want 40", got)
	}
	if got := unsafe.Sizeof(texture2DDesc{}); got != 44 {
		t.Errorf("D3D11_TEXTURE2D_DESC is %d bytes, want 44", got)
	}
	// WAVEFORMATEX is 18 bytes in C and padded to 20 bytes in Go.
	if got := unsafe.Sizeof(waveFormatEx{}); got != 20 {
		t.Errorf("waveFormatEx is %d bytes, want 20", got)
	}
	wantInput := uintptr(40)
	wantCursor := uintptr(24)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		wantInput = 28
		wantCursor = 20
	}
	if got := unsafe.Sizeof(input{}); got != wantInput {
		t.Errorf("INPUT is %d bytes, want %d", got, wantInput)
	}
	if got := unsafe.Sizeof(cursorInfo{}); got != wantCursor {
		t.Errorf("CURSORINFO is %d bytes, want %d", got, wantCursor)
	}
}

func TestGDICapture(t *testing.T) {
	prev := UseGDI
	UseGDI = true
	t.Cleanup(func() { UseGDI = prev })

	d, err := New()
	if err != nil {
		t.Fatalf("New (GDI): %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture (GDI): %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	for i := 3; i < len(f.Pix); i += 4 {
		if f.Pix[i] != 0xFF {
			t.Fatalf("pixel alpha at byte %d = %#x, want 0xFF", i, f.Pix[i])
		}
	}
	t.Logf("GDI captured %dx%d frame", f.Width, f.Height)

	if st, err := d.Pointer(); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Logf("Pointer returned access denied in non-interactive session: %v", err)
		} else {
			t.Fatalf("Pointer: %v", err)
		}
	} else if st.Shape != nil {
		t.Logf("cursor %dx%d hot=(%d,%d) at (%d,%d)",
			st.Shape.Width, st.Shape.Height, st.Shape.HotX, st.Shape.HotY, st.X, st.Y)
	}
}

func TestDefaultCapture(t *testing.T) {
	prev := UseGDI
	UseGDI = false
	t.Cleanup(func() { UseGDI = prev })

	d, err := New()
	if err != nil {
		t.Fatalf("New (default): %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture (default): %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	t.Logf("default capture returned %dx%d frame (dirtyValid=%v)", f.Width, f.Height, f.DirtyValid)
}

func TestClipboard(t *testing.T) {
	var d Desktop
	const want = "yardparty Windows clipboard 世界"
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
