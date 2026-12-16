// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package portaldesk

import (
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type fakePortalObject struct {
	dbus.BusObject
	call func(method string, args ...any) *dbus.Call
}

func (f *fakePortalObject) Call(method string, flags dbus.Flags, args ...any) *dbus.Call {
	return f.call(method, args...)
}

func waitForPortalClipboard(t *testing.T, d *Desktop, want string, seqBefore uint32, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if text, ok := d.ClipboardText(); ok && text == want {
			if d.ClipboardSequence() == seqBefore {
				t.Error("ClipboardSequence did not advance after selection change")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, ok := d.ClipboardText()
	t.Fatalf("timed out waiting for clipboard text %q; got %q (ok=%v)", want, got, ok)
}

// TestClipboardTransferBeforeSetSelectionReturns reproduces the race where the
// portal broadcasts SelectionOwnerChanged and delivers SelectionTransfer back
// to the caller before the SetSelection D-Bus reply is processed.
func TestClipboardTransferBeforeSetSelectionReturns(t *testing.T) {
	var (
		mu       sync.Mutex
		owner    *session
		nextSer  uint32
		writeFDs = map[uint32]int{}
		doneCh   chan struct{}
		failSet  bool
	)
	t.Cleanup(func() {
		mu.Lock()
		for _, fd := range writeFDs {
			syscall.Close(fd)
		}
		mu.Unlock()
	})

	a := &session{
		handle: "/org/freedesktop/portal/desktop/session/a",
		clip:   &clipboard{enabled: true},
	}
	b := &session{
		handle: "/org/freedesktop/portal/desktop/session/b",
		clip:   &clipboard{enabled: true},
	}
	deskA := &Desktop{s: a}
	deskB := &Desktop{s: b}

	makeObj := func(self, peer *session) dbus.BusObject {
		return &fakePortalObject{
			call: func(method string, args ...any) *dbus.Call {
				switch method {
				case ifaceClipboard + ".SetSelection":
					mu.Lock()
					if failSet {
						mu.Unlock()
						return &dbus.Call{Err: errors.New("SetSelection failed")}
					}
					owner = self
					ch := make(chan struct{})
					doneCh = ch
					mu.Unlock()

					self.handleClipboardSignal(&dbus.Signal{
						Name: ifaceClipboard + ".SelectionOwnerChanged",
						Body: []any{
							self.handle,
							map[string]dbus.Variant{
								"session_is_owner": dbus.MakeVariant(true),
								"mime_types":       dbus.MakeVariant(textMimes),
							},
						},
					})
					peer.handleClipboardSignal(&dbus.Signal{
						Name: ifaceClipboard + ".SelectionOwnerChanged",
						Body: []any{
							peer.handle,
							map[string]dbus.Variant{
								"session_is_owner": dbus.MakeVariant(false),
								"mime_types":       dbus.MakeVariant(textMimes),
							},
						},
					})
					select {
					case <-ch:
					case <-time.After(5 * time.Second):
						return &dbus.Call{Err: errors.New("timed out waiting for SelectionTransfer")}
					}
					return &dbus.Call{}

				case ifaceClipboard + ".SelectionRead":
					mime := args[1].(string)
					var fds [2]int
					if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
						return &dbus.Call{Err: err}
					}
					mu.Lock()
					nextSer++
					ser := nextSer
					writeFDs[ser] = fds[1]
					curOwner := owner
					mu.Unlock()
					curOwner.handleClipboardSignal(&dbus.Signal{
						Name: ifaceClipboard + ".SelectionTransfer",
						Body: []any{curOwner.handle, mime, ser},
					})
					return &dbus.Call{Body: []any{dbus.UnixFD(fds[0])}}

				case ifaceClipboard + ".SelectionWrite":
					ser := args[1].(uint32)
					mu.Lock()
					fd, ok := writeFDs[ser]
					delete(writeFDs, ser)
					mu.Unlock()
					if !ok {
						return &dbus.Call{Err: errors.New("unknown transfer serial")}
					}
					return &dbus.Call{Body: []any{dbus.UnixFD(fd)}}

				case ifaceClipboard + ".SelectionWriteDone":
					mu.Lock()
					ch := doneCh
					doneCh = nil
					mu.Unlock()
					if ch != nil {
						close(ch)
					}
					return &dbus.Call{}

				default:
					return &dbus.Call{Err: errors.New("unexpected D-Bus method: " + method)}
				}
			},
		}
	}
	a.portal = makeObj(a, b)
	b.portal = makeObj(b, a)

	const fromA = "hello portal 世界"
	seqBefore := deskB.ClipboardSequence()
	if _, err := deskA.SetClipboardText(fromA); err != nil {
		t.Fatalf("SetClipboardText(A): %v", err)
	}
	waitForPortalClipboard(t, deskB, fromA, seqBefore, 2*time.Second)

	const fromB = "reply from portal peer"
	seqBefore = deskA.ClipboardSequence()
	if _, err := deskB.SetClipboardText(fromB); err != nil {
		t.Fatalf("SetClipboardText(B): %v", err)
	}
	waitForPortalClipboard(t, deskA, fromB, seqBefore, 2*time.Second)

	// Verify a failed SetSelection restores the previous owned text and does
	// not alter the visible clipboard state.
	mu.Lock()
	failSet = true
	mu.Unlock()
	prevSeq := deskB.ClipboardSequence()
	if _, err := deskB.SetClipboardText("should fail"); err == nil {
		t.Fatal("SetClipboardText succeeded, want error")
	}
	if got, ok := deskB.ClipboardText(); !ok || got != fromB {
		t.Fatalf("ClipboardText after failed SetSelection = %q (ok=%v), want %q", got, ok, fromB)
	}
	if got := deskB.ClipboardSequence(); got != prevSeq {
		t.Fatalf("ClipboardSequence after failed SetSelection = %d, want %d", got, prevSeq)
	}
	b.mu.Lock()
	gotOurs := b.clip.ours
	b.mu.Unlock()
	if gotOurs != fromB {
		t.Fatalf("clip.ours after failed SetSelection = %q, want %q", gotOurs, fromB)
	}
}

// TestClipboardStaleReadIgnored verifies that a slow SelectionRead from an
// earlier SelectionOwnerChanged cannot overwrite a newer clipboard value.
func TestClipboardStaleReadIgnored(t *testing.T) {
	var (
		mu       sync.Mutex
		callNum  int
		release1 = make(chan struct{})
		read1End = make(chan struct{})
	)

	s := &session{
		handle: "/org/freedesktop/portal/desktop/session/test",
		clip:   &clipboard{enabled: true},
	}
	s.portal = &fakePortalObject{
		call: func(method string, args ...any) *dbus.Call {
			if method != ifaceClipboard+".SelectionRead" {
				return &dbus.Call{Err: errors.New("unexpected D-Bus method: " + method)}
			}
			var fds [2]int
			if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
				return &dbus.Call{Err: err}
			}
			mu.Lock()
			callNum++
			n := callNum
			mu.Unlock()

			wf := os.NewFile(uintptr(fds[1]), "clipboard-write")
			if n == 1 {
				go func() {
					<-release1
					_, _ = io.WriteString(wf, "stale text")
					wf.Close()
					close(read1End)
				}()
			} else {
				go func() {
					_, _ = io.WriteString(wf, "fresh text")
					wf.Close()
				}()
			}
			return &dbus.Call{Body: []any{dbus.UnixFD(fds[0])}}
		},
	}
	d := &Desktop{s: s}

	sig := &dbus.Signal{
		Name: ifaceClipboard + ".SelectionOwnerChanged",
		Body: []any{
			s.handle,
			map[string]dbus.Variant{
				"session_is_owner": dbus.MakeVariant(false),
				"mime_types":       dbus.MakeVariant(textMimes),
			},
		},
	}
	s.handleClipboardSignal(sig)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := callNum
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	seqBefore := d.ClipboardSequence()
	s.handleClipboardSignal(sig)
	waitForPortalClipboard(t, d, "fresh text", seqBefore, 2*time.Second)

	seqFresh := d.ClipboardSequence()
	close(release1)
	<-read1End
	time.Sleep(50 * time.Millisecond)

	if got, ok := d.ClipboardText(); !ok || got != "fresh text" {
		t.Fatalf("ClipboardText after stale read = %q (ok=%v), want %q", got, ok, "fresh text")
	}
	if got := d.ClipboardSequence(); got != seqFresh {
		t.Fatalf("ClipboardSequence changed after stale read: got %d, want %d", got, seqFresh)
	}
}
