// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package notify

import (
	"testing"
	"time"
	"unsafe"
)

var procGetWindowRect = user32.NewProc("GetWindowRect")

// SetExcludeFromCaptureForTest toggles WDA_EXCLUDEFROMCAPTURE for tests
// that intentionally capture the banner's pixels on the desktop.
func SetExcludeFromCaptureForTest(t *testing.T, v bool) {
	t.Helper()
	prev := excludeFromCapture
	excludeFromCapture = v
	t.Cleanup(func() { excludeFromCapture = prev })
}

func TestStructSizes(t *testing.T) {
	is32 := unsafe.Sizeof(uintptr(0)) == 4
	pickSize := func(want64, want32 uintptr) uintptr {
		if is32 {
			return want32
		}
		return want64
	}
	checkSize := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("%s is %d bytes, want %d", name, got, want)
		}
	}
	checkOffset := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("offsetof(%s) is %d, want %d", name, got, want)
		}
	}

	checkSize("RECT", unsafe.Sizeof(rect{}), 16)
	checkSize("LOGFONTW", unsafe.Sizeof(logFontW{}), 92)
	checkSize("MSG", unsafe.Sizeof(msgT{}), pickSize(48, 32))
	checkSize("WNDCLASSEXW", unsafe.Sizeof(wndClassExW{}), pickSize(80, 48))
	checkSize("PAINTSTRUCT", unsafe.Sizeof(paintStruct{}), pickSize(72, 64))

	checkOffset("WNDCLASSEXW.ClassName", unsafe.Offsetof(wndClassExW{}.ClassName), pickSize(64, 40))
	checkOffset("PAINTSTRUCT.Paint", unsafe.Offsetof(paintStruct{}.Paint), pickSize(12, 8))
	checkOffset("LOGFONTW.FaceName", unsafe.Offsetof(logFontW{}.FaceName), 28)
}

func TestObserveBanner(t *testing.T) {
	b1, err := Observe(Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("first Observe: %v", err)
	}
	defer b1.Close()

	bannerMu.Lock()
	hwnd1 := activeBanner
	bannerMu.Unlock()
	if hwnd1 == 0 {
		t.Fatal("activeBanner is 0 after Observe")
	}

	// External WM_CLOSE messages must not dismiss the persistent warning.
	postMessage(hwnd1, wmClose, 0, 0)
	time.Sleep(100 * time.Millisecond)
	bannerMu.Lock()
	hwndAfterClose := activeBanner
	bannerMu.Unlock()
	if hwndAfterClose != hwnd1 {
		t.Fatalf("banner closed on external WM_CLOSE: got %#x, want %#x", hwndAfterClose, hwnd1)
	}

	// Neither must the private destroy message when sent by someone else.
	postMessage(hwnd1, wmBannerDestroy, 0, 0)
	time.Sleep(100 * time.Millisecond)
	bannerMu.Lock()
	hwndAfterDestroy := activeBanner
	bannerMu.Unlock()
	if hwndAfterDestroy != hwnd1 {
		t.Fatalf("banner closed on external destroy message: got %#x, want %#x", hwndAfterDestroy, hwnd1)
	}

	// A second concurrent observer updates the existing window in place.
	b2, err := Observe(Notice{Message: "alice@example.com (100.64.1.2)"})
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	defer b2.Close()

	bannerMu.Lock()
	hwnd2 := activeBanner
	bannerMu.Unlock()
	if hwnd2 != hwnd1 {
		t.Fatalf("second Observe recreated window: got %#x, want %#x", hwnd2, hwnd1)
	}

	// Closing the first observer leaves the banner open while b2 is active.
	if err := b1.Close(); err != nil {
		t.Fatalf("b1.Close: %v", err)
	}
	bannerMu.Lock()
	hwndAfterB1 := activeBanner
	bannerMu.Unlock()
	if hwndAfterB1 != hwnd1 {
		t.Fatalf("banner closed while b2 still active: got %#x, want %#x", hwndAfterB1, hwnd1)
	}

	// Closing the last observer dismisses the banner.
	if err := b2.Close(); err != nil {
		t.Fatalf("b2.Close: %v", err)
	}
	bannerMu.Lock()
	hwndAfterB2 := activeBanner
	bannerMu.Unlock()
	if hwndAfterB2 != 0 {
		t.Fatalf("activeBanner = %#x after closing all observers, want 0", hwndAfterB2)
	}
}

// TestBannerDisplayChange checks that the banner returns to the top center
// of the screen when the display resolution changes.
func TestBannerDisplayChange(t *testing.T) {
	b, err := Observe(Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	defer b.Close()

	bannerMu.Lock()
	hwnd := activeBanner
	bannerMu.Unlock()

	bannerRect := func() (rc rect) {
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		return rc
	}
	want := bannerRect()
	if screenW := getSystemMetrics(smCXScreen); want.Left+want.Right != screenW {
		t.Fatalf("banner spans %d to %d and is not centered on a screen %d wide", want.Left, want.Right, screenW)
	}

	// Stand in for a resolution change by moving the window away.
	setWindowPos(hwnd, 0, 0, 300, want.Right-want.Left, want.Bottom-want.Top, swpNoZOrder|swpNoActivate)
	if got := bannerRect(); got == want {
		t.Fatal("banner did not move")
	}
	postMessage(hwnd, wmDisplayChange, 0, 0)

	var got rect
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = bannerRect(); got == want {
			return
		}
	}
	t.Fatalf("banner is at %+v after WM_DISPLAYCHANGE, want %+v", got, want)
}

// TestBannerLost checks that Lost reports a banner window that goes away
// while its observer is still open.
func TestBannerLost(t *testing.T) {
	b, err := Observe(Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	defer b.Close()

	select {
	case <-b.Lost():
		t.Fatal("banner reported lost while its window exists")
	case <-time.After(100 * time.Millisecond):
	}

	// The window procedure treats WM_DESTROY as the end of the window,
	// which also ends the thread that owns it.
	bannerMu.Lock()
	hwnd := activeBanner
	bannerMu.Unlock()
	postMessage(hwnd, wmDestroy, 0, 0)

	select {
	case <-b.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("banner not reported lost after its window was destroyed")
	}
}
