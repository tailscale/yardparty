// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package notify

import (
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	procCreateDesktop = user32.NewProc("CreateDesktopW")
	procSwitchDesktop = user32.NewProc("SwitchDesktop")
)

// TestBannerFollowsInputDesktop checks that the banner moves to the input
// desktop when it changes, as it does when the session is locked or unlocked.
// It briefly switches the screen to an empty desktop.
func TestBannerFollowsInputDesktop(t *testing.T) {
	const testDeskName = "yardparty-notify-test"

	orig := openInputDesktop(0, false, genericAll)
	if orig == 0 {
		t.Skip("cannot open the input desktop")
	}
	defer closeDesktop(orig)
	origName := desktopName(orig)

	testDesk, _, err := procCreateDesktop.Call(uintptr(unsafe.Pointer(mustUTF16Ptr(testDeskName))), 0, 0, 0, genericAll, 0)
	if testDesk == 0 {
		t.Skipf("CreateDesktop: %v", err)
	}
	defer closeDesktop(testDesk)

	b, err := Observe(Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	defer b.Close()

	// bannerDesktop returns the active banner window
	// and the name of the desktop it is on.
	bannerDesktop := func() (hwnd uintptr, name string) {
		bannerMu.Lock()
		hwnd = activeBanner
		bannerMu.Unlock()
		if hwnd == 0 {
			return 0, ""
		}
		tid, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), nil)
		if err != nil {
			return hwnd, ""
		}
		return hwnd, desktopName(getThreadDesktop(tid))
	}
	waitForDesktop := func(want string) uintptr {
		t.Helper()
		var hwnd uintptr
		var got string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if hwnd, got = bannerDesktop(); got == want {
				return hwnd
			}
		}
		t.Fatalf("banner is on desktop %q, want %q", got, want)
		return 0
	}

	hwnd1 := waitForDesktop(origName)

	if ok, _, err := procSwitchDesktop.Call(testDesk); ok == 0 {
		t.Skipf("SwitchDesktop: %v", err)
	}
	defer procSwitchDesktop.Call(orig)
	hwnd2 := waitForDesktop(testDeskName)
	if hwnd2 == hwnd1 {
		t.Fatalf("banner window %#x was not replaced", hwnd1)
	}

	if ok, _, err := procSwitchDesktop.Call(orig); ok == 0 {
		t.Fatalf("SwitchDesktop back: %v", err)
	}
	waitForDesktop(origName)

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if hwnd, _ := bannerDesktop(); hwnd != 0 {
		t.Fatalf("activeBanner = %#x after Close, want 0", hwnd)
	}
}
