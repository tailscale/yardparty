// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package gnomedesk

import (
	"bytes"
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
