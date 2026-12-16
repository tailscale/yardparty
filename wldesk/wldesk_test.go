// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package wldesk

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tailscale/yardparty/rdp"
)

// TestCompositors exercises wldesk against real headless wlroots compositors
// (sway and labwc). Set YARDPARTY_TEST_WAYLAND=1 to require both compositors
// and wl-clipboard instead of skipping when they are unavailable.
func TestCompositors(t *testing.T) {
	require := os.Getenv("YARDPARTY_TEST_WAYLAND") == "1"
	if !require && testing.Short() {
		t.Skip("skipping Wayland compositor integration test in -short mode")
	}

	compositors := []struct {
		name  string
		bin   string
		color [3]byte // expected RGB of the solid background
		start func(t *testing.T, runtimeDir string) *exec.Cmd
	}{
		{
			name:  "sway",
			bin:   "sway",
			color: [3]byte{0x33, 0x66, 0x99},
			start: func(t *testing.T, runtimeDir string) *exec.Cmd {
				cfg := filepath.Join(t.TempDir(), "sway.cfg")
				body := "xwayland disable\noutput HEADLESS-1 mode 640x480 bg #336699 solid_color\n"
				if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				return exec.Command("sway", "-c", cfg)
			},
		},
		{
			name:  "labwc",
			bin:   "labwc",
			color: [3]byte{0x11, 0x33, 0x44},
			start: func(t *testing.T, runtimeDir string) *exec.Cmd {
				cfgDir := t.TempDir()
				cmd := exec.Command("labwc", "-C", cfgDir)
				cmd.Env = append(os.Environ(), "XWAYLAND_DISABLED=1")
				return cmd
			},
		},
	}

	for _, comp := range compositors {
		t.Run(comp.name, func(t *testing.T) {
			if _, err := exec.LookPath(comp.bin); err != nil {
				if require {
					t.Fatalf("%s is required when YARDPARTY_TEST_WAYLAND=1: %v", comp.bin, err)
				}
				t.Skipf("%s not found in PATH", comp.bin)
			}

			runtimeDir := t.TempDir()
			if err := os.Chmod(runtimeDir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
			t.Setenv("WLR_BACKENDS", "headless")
			t.Setenv("WLR_LIBINPUT_NO_DEVICES", "1")
			t.Setenv("WLR_RENDERER", "pixman")

			cmd := comp.start(t, runtimeDir)
			if cmd.Env == nil {
				cmd.Env = os.Environ()
			}
			var logBuf syncBuffer
			cmd.Stdout = &logBuf
			cmd.Stderr = &logBuf
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatalf("starting %s: %v", comp.name, err)
			}
			t.Cleanup(func() {
				killProcessGroup(cmd)
			})

			sockName, err := waitForWaylandSocket(runtimeDir, 10*time.Second)
			if err != nil {
				t.Fatalf("%s did not create a Wayland socket: %v\nlog:\n%s", comp.name, err, logBuf.String())
			}
			t.Setenv("WAYLAND_DISPLAY", sockName)

			// For labwc, start swaybg directly to paint a known solid color.
			checkColor := comp.name == "sway"
			if comp.name == "labwc" {
				if swaybg, err := exec.LookPath("swaybg"); err == nil {
					bgCmd := exec.Command(swaybg, "-c", "#113344")
					bgCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
					if err := bgCmd.Start(); err != nil {
						t.Fatalf("starting swaybg: %v", err)
					}
					t.Cleanup(func() {
						killProcessGroup(bgCmd)
					})
					checkColor = true
				}
			}

			d, err := New(Options{})
			if err != nil {
				t.Fatalf("New: %v\nlog:\n%s", err, logBuf.String())
			}
			defer d.Close()

			// Wait for the compositor (and swaybg, when used) to draw the solid background.
			wantBGR := [3]byte{comp.color[2], comp.color[1], comp.color[0]}
			f := waitForFrame(t, d, checkColor, wantBGR, 10*time.Second)
			t.Logf("%s captured %dx%d frame", comp.name, f.Width, f.Height)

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
			if f2.Width != f.Width || f2.Height != f.Height {
				t.Fatalf("second view size = %dx%d, want %dx%d", f2.Width, f2.Height, f.Width, f.Height)
			}

			// Exercise keyboard, pointer, and toggle injection.
			d.Key(rdp.KeyEvent{Down: true, Scancode: 0x2A}) // Left Shift
			d.Key(rdp.KeyEvent{Down: true, Scancode: 0x1E}) // A
			d.Key(rdp.KeyEvent{Down: false, Scancode: 0x1E})
			d.Key(rdp.KeyEvent{Down: false, Scancode: 0x2A})
			d.Mouse(rdp.MouseEvent{X: 100, Y: 100})
			d.Mouse(rdp.MouseEvent{X: 120, Y: 140, Button: rdp.ButtonLeft, Down: true})
			d.Mouse(rdp.MouseEvent{X: 120, Y: 140, Button: rdp.ButtonLeft, Down: false})
			d.Mouse(rdp.MouseEvent{NoMove: true, Wheel: 120})
			d.Mouse(rdp.MouseEvent{NoMove: true, HWheel: 60})
			d.SyncToggles(rdp.ToggleCapsLock | rdp.ToggleNumLock)

			if _, err := d.Capture(); err != nil {
				t.Fatalf("Capture after input: %v", err)
			}

			testWaylandClipboard(t, d, require)
		})
	}
}

func testWaylandClipboard(t *testing.T, d *Desktop, require bool) {
	t.Helper()
	wlCopy, errCopy := exec.LookPath("wl-copy")
	wlPaste, errPaste := exec.LookPath("wl-paste")
	if errCopy != nil || errPaste != nil {
		if require {
			t.Fatalf("wl-copy and wl-paste are required when YARDPARTY_TEST_WAYLAND=1: %v, %v", errCopy, errPaste)
		}
		t.Log("wl-clipboard not installed; skipping clipboard round-trip")
		return
	}

	// Verify clipboard transfer from yardparty to the compositor.
	const fromYardparty = "hello from yardparty 世界"
	if _, err := d.SetClipboardText(fromYardparty); err != nil {
		t.Fatalf("SetClipboardText: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, wlPaste, "--no-newline").CombinedOutput()
	if err != nil {
		t.Fatalf("wl-paste: %v (output: %q)", err, out)
	}
	if string(out) != fromYardparty {
		t.Fatalf("wl-paste = %q, want %q", out, fromYardparty)
	}

	// Verify clipboard transfer from the compositor to yardparty.
	const fromWayland = "hello from wayland"
	seqBefore := d.ClipboardSequence()
	cpCmd := exec.Command(wlCopy, "--foreground", "--type", "text/plain;charset=utf-8")
	cpCmd.Stdin = strings.NewReader(fromWayland)
	cpCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cpCmd.Start(); err != nil {
		t.Fatalf("starting wl-copy: %v", err)
	}
	t.Cleanup(func() {
		killProcessGroup(cpCmd)
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if text, ok := d.ClipboardText(); ok && text == fromWayland {
			if d.ClipboardSequence() == seqBefore {
				t.Error("ClipboardSequence did not advance after selection change")
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	got, ok := d.ClipboardText()
	t.Fatalf("timed out waiting for clipboard text %q; got %q (ok=%v)", fromWayland, got, ok)
}

func waitForWaylandSocket(runtimeDir string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		entries, _ := os.ReadDir(runtimeDir)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "wayland-") || strings.HasSuffix(e.Name(), ".lock") {
				continue
			}
			info, err := os.Stat(filepath.Join(runtimeDir, e.Name()))
			if err == nil && info.Mode()&os.ModeSocket != 0 {
				return e.Name(), nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "", fmt.Errorf("no wayland-* socket in %s within %v", runtimeDir, timeout)
}

func waitForFrame(t *testing.T, d *Desktop, checkColor bool, wantBGR [3]byte, timeout time.Duration) *rdp.Frame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *rdp.Frame
	for time.Now().Before(deadline) {
		f, err := d.Capture()
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		last = f
		if f.Width > 64 && f.Height > 64 && f.Stride == f.Width*4 && len(f.Pix) == f.Width*f.Height*4 {
			if !checkColor {
				return f
			}
			// Sample the center pixel to avoid any cursor drawn near the corner.
			// Allow a small per-channel tolerance for Cairo/pixman rounding.
			off := (f.Height/2)*f.Stride + (f.Width/2)*4
			if channelNear(f.Pix[off], wantBGR[0]) &&
				channelNear(f.Pix[off+1], wantBGR[1]) &&
				channelNear(f.Pix[off+2], wantBGR[2]) {
				return f
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last != nil && len(last.Pix) >= 4 {
		off := (last.Height/2)*last.Stride + (last.Width/2)*4
		t.Fatalf("timed out waiting for frame with BGR %x; last was %dx%d center BGR=%x",
			wantBGR, last.Width, last.Height, last.Pix[off:off+3])
	}
	t.Fatal("timed out waiting for Wayland frame")
	return nil
}

func channelNear(a, b byte) bool {
	d := int(a) - int(b)
	return d >= -2 && d <= 2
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

func killProcessGroup(cmd *exec.Cmd) {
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
