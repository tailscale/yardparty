// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package gnomedesk

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/tailscale/yardparty/rdp"
)

// TestHeadlessGNOME exercises gnomedesk (Mutter RemoteDesktop, ScreenCast,
// and the pure-Go PipeWire client) against a real headless gnome-shell.
// Set YARDPARTY_TEST_GNOME=1 to require all GNOME/PipeWire binaries instead
// of skipping when they are unavailable.
func TestHeadlessGNOME(t *testing.T) {
	require := os.Getenv("YARDPARTY_TEST_GNOME") == "1"
	if !require && testing.Short() {
		t.Skip("skipping headless GNOME integration test in -short mode")
	}

	for _, bin := range []string{"dbus-daemon", "pipewire", "wireplumber", "gnome-shell"} {
		if _, err := exec.LookPath(bin); err != nil {
			if require {
				t.Fatalf("%s is required when YARDPARTY_TEST_GNOME=1: %v", bin, err)
			}
			t.Skipf("%s not found in PATH", bin)
		}
	}

	runtimeDir := t.TempDir()
	if err := os.Chmod(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbusSock := filepath.Join(runtimeDir, "dbus.sock")
	dbusAddr := "unix:path=" + dbusSock
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", dbusAddr)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")

	// Start a private D-Bus session bus.
	var dbusLog syncBuffer
	dbusCmd := startProcGroup(t, &dbusLog, "dbus-daemon", "--session", "--nofork", "--address="+dbusAddr)
	_ = dbusCmd
	waitForSocket(t, dbusSock, 5*time.Second, &dbusLog, "dbus-daemon")

	// Start PipeWire and WirePlumber.
	var pwLog, wpLog, gsLog syncBuffer
	startProcGroup(t, &pwLog, "pipewire")
	waitForSocket(t, filepath.Join(runtimeDir, "pipewire-0"), 5*time.Second, &pwLog, "pipewire")
	startProcGroup(t, &wpLog, "wireplumber")

	// Start headless gnome-shell with a 640x480 virtual monitor and no Xwayland.
	startProcGroup(t, &gsLog, "gnome-shell",
		"--headless",
		"--virtual-monitor", "640x480",
		"--wayland",
		"--wayland-display=wayland-0",
		"--no-x11",
	)
	waitForMutter(t, 15*time.Second, &gsLog)

	d, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v\ngnome-shell log:\n%s\npipewire log:\n%s\nwireplumber log:\n%s",
			err, gsLog.String(), pwLog.String(), wpLog.String())
	}
	defer d.Close()

	// Wait for the first 640x480 frame over PipeWire.
	f := waitForGNOMEFrame(t, d, 640, 480, 15*time.Second, &gsLog, &pwLog, &wpLog)
	t.Logf("GNOME captured %dx%d frame over PipeWire", f.Width, f.Height)

	// Verify a second Desktop shares the session via fanout.
	d2, err := New(Options{})
	if err != nil {
		t.Fatalf("second New: %v", err)
	}
	defer d2.Close()
	f2, err := d2.Capture()
	if err != nil {
		t.Fatalf("second Capture: %v", err)
	}
	if f2.Width != 640 || f2.Height != 480 {
		t.Fatalf("second view size = %dx%d, want 640x480", f2.Width, f2.Height)
	}

	// Exercise PointerSource, keyboard (scancode + Unicode + surrogate pair),
	// pointer, scroll, and toggle synchronization.
	if _, err := d.Pointer(); err != nil {
		t.Fatalf("Pointer: %v", err)
	}
	d.Key(rdp.KeyEvent{Down: true, Scancode: 0x1E})
	d.Key(rdp.KeyEvent{Down: false, Scancode: 0x1E})
	d.Key(rdp.KeyEvent{Down: true, IsUnicode: true, Unicode: 'é'})
	d.Key(rdp.KeyEvent{Down: false, IsUnicode: true, Unicode: 'é'})
	// Send the UTF-16 surrogate pair for U+1F600.
	d.Key(rdp.KeyEvent{Down: true, IsUnicode: true, Unicode: 0xD83D})
	d.Key(rdp.KeyEvent{Down: true, IsUnicode: true, Unicode: 0xDE00})
	d.Key(rdp.KeyEvent{Down: false, IsUnicode: true, Unicode: 0xDE00})
	d.Mouse(rdp.MouseEvent{X: 200, Y: 150})
	d.Mouse(rdp.MouseEvent{X: 220, Y: 160, Button: rdp.ButtonLeft, Down: true})
	d.Mouse(rdp.MouseEvent{X: 220, Y: 160, Button: rdp.ButtonLeft, Down: false})
	d.Mouse(rdp.MouseEvent{NoMove: true, Wheel: 120})
	d.Mouse(rdp.MouseEvent{NoMove: true, Wheel: 60}) // smooth scroll path
	d.Mouse(rdp.MouseEvent{NoMove: true, HWheel: 120})
	d.SyncToggles(rdp.ToggleCapsLock)

	if _, err := d.Capture(); err != nil {
		t.Fatalf("Capture after input: %v", err)
	}

	testGNOMEClipboard(t, d)
}

// testGNOMEClipboard opens a second independent Mutter RemoteDesktop session
// and verifies bidirectional clipboard transfer between the two sessions
// through Mutter's SelectionOwnerChanged, SelectionRead, SelectionTransfer,
// and SelectionWrite D-Bus APIs.
func testGNOMEClipboard(t *testing.T, d *Desktop) {
	t.Helper()
	peer, err := newSession(Options{})
	if err != nil {
		t.Fatalf("creating peer Mutter session for clipboard test: %v", err)
	}
	defer peer.close()
	peerDesk := &Desktop{s: peer, View: peer.cap.NewView()}
	defer peerDesk.View.Close()

	// Transfer d -> peerDesk through Mutter.
	const fromA = "hello gnome 世界"
	seqBefore := peerDesk.ClipboardSequence()
	if _, err := d.SetClipboardText(fromA); err != nil {
		t.Fatalf("SetClipboardText(A): %v", err)
	}
	waitForClipboard(t, peerDesk, fromA, seqBefore, 5*time.Second)

	// Transfer peerDesk -> d through Mutter.
	const fromB = "reply from mutter peer"
	seqBefore = d.ClipboardSequence()
	if _, err := peerDesk.SetClipboardText(fromB); err != nil {
		t.Fatalf("SetClipboardText(B): %v", err)
	}
	waitForClipboard(t, d, fromB, seqBefore, 5*time.Second)
}

func waitForClipboard(t *testing.T, d *Desktop, want string, seqBefore uint32, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if text, ok := d.ClipboardText(); ok && text == want {
			if d.ClipboardSequence() == seqBefore {
				t.Error("ClipboardSequence did not advance after selection change")
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	got, ok := d.ClipboardText()
	t.Fatalf("timed out waiting for clipboard text %q; got %q (ok=%v)", want, got, ok)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startProcGroup(t *testing.T, logBuf *syncBuffer, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s: %v", name, err)
	}
	t.Cleanup(func() {
		killProcGroup(cmd)
	})
	return cmd
}

func killProcGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pgid := cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-done
	}
}

func waitForSocket(t *testing.T, path string, timeout time.Duration, logBuf *syncBuffer, name string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		info, err := os.Stat(path)
		if err == nil && info.Mode()&os.ModeSocket != 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s socket %s\nlog:\n%s", name, path, logBuf.String())
}

func waitForMutter(t *testing.T, timeout time.Duration, logBuf *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := dbus.ConnectSessionBus()
		if err == nil {
			err = conn.Object(rdBus, rdPath).Call("org.freedesktop.DBus.Peer.Ping", 0).Err
			conn.Close()
			if err == nil {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s on D-Bus\nlog:\n%s", rdBus, logBuf.String())
}

func waitForGNOMEFrame(t *testing.T, d *Desktop, wantW, wantH int, timeout time.Duration, gsLog, pwLog, wpLog *syncBuffer) *rdp.Frame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *rdp.Frame
	for time.Now().Before(deadline) {
		f, err := d.Capture()
		if err != nil {
			t.Fatalf("Capture: %v\ngnome-shell:\n%s\npipewire:\n%s\nwireplumber:\n%s",
				err, gsLog.String(), pwLog.String(), wpLog.String())
		}
		last = f
		if f.Width == wantW && f.Height == wantH && f.Stride == wantW*4 && len(f.Pix) == wantW*wantH*4 {
			return f
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last != nil {
		t.Fatalf("timed out waiting for %dx%d GNOME frame; last was %dx%d\ngnome-shell:\n%s\npipewire:\n%s\nwireplumber:\n%s",
			wantW, wantH, last.Width, last.Height, gsLog.String(), pwLog.String(), wpLog.String())
	}
	t.Fatalf("timed out waiting for GNOME frame\ngnome-shell:\n%s\npipewire:\n%s\nwireplumber:\n%s",
		gsLog.String(), pwLog.String(), wpLog.String())
	return nil
}

type fakeBusObject struct {
	dbus.BusObject
	call func(method string, args ...any) *dbus.Call
}

func (f *fakeBusObject) Call(method string, flags dbus.Flags, args ...any) *dbus.Call {
	return f.call(method, args...)
}

// TestClipboardTransferBeforeSetSelectionReturns reproduces the race where
// Mutter broadcasts SelectionOwnerChanged and delivers SelectionTransfer back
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

	a := &session{clip: clipState{enabled: true}}
	b := &session{clip: clipState{enabled: true}}
	deskA := &Desktop{s: a}
	deskB := &Desktop{s: b}

	makeObj := func(self, peer *session) dbus.BusObject {
		return &fakeBusObject{
			call: func(method string, args ...any) *dbus.Call {
				switch method {
				case rdSession + ".SetSelection":
					mu.Lock()
					if failSet {
						mu.Unlock()
						return &dbus.Call{Err: errors.New("SetSelection failed")}
					}
					owner = self
					ch := make(chan struct{})
					doneCh = ch
					mu.Unlock()

					// Notify self and peer before returning from SetSelection,
					// matching Mutter's synchronous owner-changed emission.
					self.selectionOwnerChanged(map[string]dbus.Variant{
						"session-is-owner": dbus.MakeVariant(true),
						"mime-types":       dbus.MakeVariant([]any{textMimes}),
					})
					peer.selectionOwnerChanged(map[string]dbus.Variant{
						"session-is-owner": dbus.MakeVariant(false),
						"mime-types":       dbus.MakeVariant([]any{textMimes}),
					})
					// Wait for the peer's SelectionRead and our SelectionTransfer
					// to complete before SetSelection returns.
					select {
					case <-ch:
					case <-time.After(5 * time.Second):
						return &dbus.Call{Err: errors.New("timed out waiting for SelectionTransfer")}
					}
					return &dbus.Call{}

				case rdSession + ".SelectionRead":
					mime := args[0].(string)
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
					go curOwner.selectionTransfer(mime, ser)
					return &dbus.Call{Body: []any{dbus.UnixFD(fds[0])}}

				case rdSession + ".SelectionWrite":
					ser := args[0].(uint32)
					mu.Lock()
					fd, ok := writeFDs[ser]
					delete(writeFDs, ser)
					mu.Unlock()
					if !ok {
						return &dbus.Call{Err: errors.New("unknown transfer serial")}
					}
					return &dbus.Call{Body: []any{dbus.UnixFD(fd)}}

				case rdSession + ".SelectionWriteDone":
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
	a.rd = makeObj(a, b)
	b.rd = makeObj(b, a)

	const fromA = "hello gnome 世界"
	seqBefore := deskB.ClipboardSequence()
	if _, err := deskA.SetClipboardText(fromA); err != nil {
		t.Fatalf("SetClipboardText(A): %v", err)
	}
	waitForClipboard(t, deskB, fromA, seqBefore, 2*time.Second)

	const fromB = "reply from mutter peer"
	seqBefore = deskA.ClipboardSequence()
	if _, err := deskB.SetClipboardText(fromB); err != nil {
		t.Fatalf("SetClipboardText(B): %v", err)
	}
	waitForClipboard(t, deskA, fromB, seqBefore, 2*time.Second)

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

	s := &session{clip: clipState{enabled: true}}
	s.rd = &fakeBusObject{
		call: func(method string, args ...any) *dbus.Call {
			if method != rdSession+".SelectionRead" {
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

	opts := map[string]dbus.Variant{
		"session-is-owner": dbus.MakeVariant(false),
		"mime-types":       dbus.MakeVariant([]any{textMimes}),
	}
	s.selectionOwnerChanged(opts)
	// Wait until the first SelectionRead has been invoked so its pipe is open.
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
	s.selectionOwnerChanged(opts)
	waitForClipboard(t, d, "fresh text", seqBefore, 2*time.Second)

	// Allow the first, stale read to finish and verify it does not overwrite
	// the newer text.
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
