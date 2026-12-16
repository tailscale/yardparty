// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Clipboard access needs a window to own the clipboard while setting it,
// and Windows sends messages (WM_DESTROYCLIPBOARD and friends) to the
// owner's thread synchronously, so that thread must keep pumping messages
// or other applications' clipboard calls would stall. All clipboard work
// therefore runs on one dedicated, OS-locked thread with a message-only
// window.

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	hwndMessage   = ^uintptr(2) // (HWND)-3
	pmRemove      = 0x0001
	qsAllInput    = 0x04FF
	infinite      = 0xFFFFFFFF
)

type msgT struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

type clipService struct {
	reqs  chan func()
	event windows.Handle
	hwnd  uintptr
	err   error
}

var (
	clipOnce sync.Once
	clipSvc  *clipService
)

// clip returns the process-wide clipboard service, starting it on first
// use.
func clip() (*clipService, error) {
	clipOnce.Do(func() {
		s := &clipService{reqs: make(chan func(), 16)}
		ready := make(chan struct{})
		go s.loop(ready)
		<-ready
		clipSvc = s
	})
	return clipSvc, clipSvc.err
}

func (s *clipService) loop(ready chan struct{}) {
	runtime.LockOSThread() // forever: the window belongs to this thread
	ev, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		s.err = err
		close(ready)
		return
	}
	s.event = ev
	cls, _ := windows.UTF16PtrFromString("STATIC")
	s.hwnd, err = createWindowEx(0, cls, nil, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if err != nil {
		s.err = fmt.Errorf("CreateWindowEx: %w", err)
		close(ready)
		return
	}
	close(ready)
	var m msgT
	for {
		msgWaitForMultipleObjects(1, &s.event, false, infinite, qsAllInput)
		for {
			if !peekMessage(&m, 0, 0, 0, pmRemove) {
				break
			}
			translateMessage(&m)
			dispatchMessage(&m)
		}
		for {
			select {
			case f := <-s.reqs:
				f()
				continue
			default:
			}
			break
		}
	}
}

// do runs f on the clipboard thread and waits for it.
func (s *clipService) do(f func()) {
	done := make(chan struct{})
	s.reqs <- func() { f(); close(done) }
	windows.SetEvent(s.event)
	<-done
}

// open opens the clipboard, retrying briefly since other applications
// may hold it open.
func (s *clipService) open() error {
	var err error
	for range 10 {
		if err = openClipboard(s.hwnd); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("OpenClipboard: %w", err)
}

// ClipboardSequence implements rdp.Clipboard.
func (d *Desktop) ClipboardSequence() uint32 {
	return getClipboardSequenceNumber()
}

// ClipboardText implements rdp.Clipboard.
func (d *Desktop) ClipboardText() (text string, ok bool) {
	s, err := clip()
	if err != nil {
		return "", false
	}
	s.do(func() {
		if !isClipboardFormatAvailable(cfUnicodeText) {
			return
		}
		if s.open() != nil {
			return
		}
		defer closeClipboard()
		h := getClipboardData(cfUnicodeText)
		if h == 0 {
			return
		}
		size := globalSize(h)
		p := globalLock(h)
		if p == 0 {
			return
		}
		defer globalUnlock(h)
		u := unsafe.Slice((*uint16)(globalPtr(p)), size/2)
		for i, c := range u {
			if c == 0 {
				u = u[:i]
				break
			}
		}
		text, ok = string(utf16.Decode(u)), true
	})
	return text, ok
}

// SetClipboardText implements rdp.Clipboard.
func (d *Desktop) SetClipboardText(text string) (seq uint32, err error) {
	s, err := clip()
	if err != nil {
		return 0, err
	}
	u := append(utf16.Encode([]rune(text)), 0)
	s.do(func() {
		h, e := globalAlloc(gmemMoveable, uintptr(len(u)*2))
		if e != nil {
			err = fmt.Errorf("GlobalAlloc: %w", e)
			return
		}
		p := globalLock(h)
		if p == 0 {
			globalFree(h)
			err = errors.New("GlobalLock failed")
			return
		}
		copy(unsafe.Slice((*uint16)(globalPtr(p)), len(u)), u)
		globalUnlock(h)
		if err = s.open(); err != nil {
			globalFree(h)
			return
		}
		defer closeClipboard()
		emptyClipboard()
		if _, e := setClipboardData(cfUnicodeText, h); e != nil {
			globalFree(h)
			err = fmt.Errorf("SetClipboardData: %w", e)
			return
		}
		// The system owns h now.
	})
	if err != nil {
		return 0, err
	}
	return d.ClipboardSequence(), nil
}

// globalPtr converts an address returned by GlobalLock to a pointer. The
// memory belongs to Windows, not the Go heap, so holding it as an
// unsafe.Pointer is safe while the block is locked.
func globalPtr(addr uintptr) unsafe.Pointer {
	return unsafe.Add(unsafe.Pointer(nil), addr)
}
