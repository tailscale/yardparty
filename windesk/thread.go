// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A desktop thread runs all of a Desktop's Win32 calls (GDI capture,
// cursor queries, SendInput) on one OS thread. Windows associates each
// thread with a desktop (Default, or Winlogon for the lock screen, UAC
// prompts and the logon screen), and capture and input only work on the
// thread's own desktop. The thread follows whichever desktop currently
// receives input; switching to Winlogon requires running as SYSTEM, so
// as an ordinary user process it stays on Default.

const (
	uoiName    = 2
	genericAll = 0x10000000
)

type deskThread struct {
	reqs chan func()
	done chan struct{}
	follower
}

// follower tracks which desktop an OS thread is attached to and moves it
// to the input desktop. It must only be used from that thread.
type follower struct {
	cur     uintptr // desktop handle we opened and switched to, or 0
	curName string
}

// init records the calling thread's current desktop.
func (t *follower) init() {
	h := getThreadDesktop(windows.GetCurrentThreadId())
	t.curName = desktopName(h)
}

func (t *follower) close() {
	if t.cur != 0 {
		closeDesktop(t.cur)
		t.cur = 0
	}
}

func newDeskThread() *deskThread {
	t := &deskThread{reqs: make(chan func()), done: make(chan struct{})}
	go t.loop()
	return t
}

func (t *deskThread) loop() {
	// Never unlocked: when this goroutine returns, the runtime terminates
	// the thread, dropping its desktop association.
	runtime.LockOSThread()
	t.follower.init()
	for f := range t.reqs {
		f()
	}
	t.follower.close()
	close(t.done)
}

// do runs f on the desktop thread and waits for it to finish.
func (t *deskThread) do(f func()) {
	done := make(chan struct{})
	t.reqs <- func() { f(); close(done) }
	<-done
}

// stop ends the thread after pending calls finish.
func (t *deskThread) stop() {
	close(t.reqs)
	<-t.done
}

// follow switches the calling (desktop) thread to the current input
// desktop if it differs from the thread's desktop. It reports whether
// the thread switched, in which case GDI state must be recreated, and
// returns the name of the thread's desktop.
func (t *follower) follow() (switched bool, name string) {
	h := openInputDesktop(0, false, genericAll)
	if h == 0 {
		// Typically access denied: the input desktop is Winlogon and we
		// aren't SYSTEM. Stay where we are.
		return false, t.curName
	}
	n := desktopName(h)
	if n == t.curName {
		closeDesktop(h)
		return false, n
	}
	if !setThreadDesktop(h) {
		closeDesktop(h)
		return false, t.curName
	}
	if t.cur != 0 {
		closeDesktop(t.cur)
	}
	t.cur, t.curName = h, n
	return true, n
}

func desktopName(h uintptr) string {
	var buf [256]uint16
	var needed uint32
	if !getUserObjectInformation(h, uoiName, &buf[0], uint32(unsafe.Sizeof(buf)), &needed) {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}
