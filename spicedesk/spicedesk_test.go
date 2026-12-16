// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package spicedesk

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tailscale/yardparty/rdp"
)

func TestSpiceButton(t *testing.T) {
	tests := []struct {
		in   rdp.MouseButton
		want uint8
	}{
		{rdp.ButtonNone, 0},
		{rdp.ButtonLeft, 1},
		{rdp.ButtonMiddle, 2},
		{rdp.ButtonRight, 3},
		{rdp.ButtonX1, 6},
		{rdp.ButtonX2, 7},
	}
	for _, tc := range tests {
		if got := spiceButton(tc.in); got != tc.want {
			t.Errorf("spiceButton(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestCapBits(t *testing.T) {
	got := capBits(0, 5, 33)
	if len(got) != 2 || got[0] != (1<<0|1<<5) || got[1] != (1<<1) {
		t.Fatalf("capBits(0, 5, 33) = %#x, want [0x21 0x2]", got)
	}
}

// TestQEMU exercises spicedesk against real QEMU instances serving SPICE.
// Set YARDPARTY_TEST_SPICE=1 to require QEMU with SPICE support instead of
// skipping when it is unavailable.
func TestQEMU(t *testing.T) {
	require := os.Getenv("YARDPARTY_TEST_SPICE") == "1"
	if !require && testing.Short() {
		t.Skip("skipping QEMU SPICE integration test in -short mode")
	}
	qemu, err := findQEMUWithSpice()
	if err != nil {
		if require {
			t.Fatalf("QEMU with SPICE support is required: %v", err)
		}
		t.Skipf("skipping QEMU SPICE test: %v", err)
	}

	t.Run("std_vga", func(t *testing.T) {
		addr := startQEMU(t, qemu, "std", "")
		d, err := New(Options{Addr: addr})
		if err != nil {
			t.Fatalf("New(%s): %v", addr, err)
		}
		defer d.Close()

		f := waitForNonBlankFrame(t, d, 10*time.Second)
		t.Logf("std VGA captured %dx%d frame", f.Width, f.Height)

		// Verify a second Desktop shares the session via fanout.
		d2, err := New(Options{Addr: addr})
		if err != nil {
			t.Fatalf("second New(%s): %v", addr, err)
		}
		defer d2.Close()
		f2 := waitForNonBlankFrame(t, d2, 5*time.Second)
		if f2.Width != f.Width || f2.Height != f.Height {
			t.Fatalf("second view size = %dx%d, want %dx%d", f2.Width, f2.Height, f.Width, f.Height)
		}

		// Exercise keyboard, pointer, and toggle injection.
		d.Key(rdp.KeyEvent{Down: true, Scancode: 0x01}) // Escape
		d.Key(rdp.KeyEvent{Down: false, Scancode: 0x01})
		d.Key(rdp.KeyEvent{Down: true, Scancode: 0x48, Extended: true}) // Up arrow
		d.Key(rdp.KeyEvent{Down: false, Scancode: 0x48, Extended: true})
		d.Key(rdp.KeyEvent{Down: true, Scancode: 0x1D, Extended1: true}) // Pause
		d.Key(rdp.KeyEvent{Down: false, Scancode: 0x1D, Extended1: true})
		d.Mouse(rdp.MouseEvent{X: 100, Y: 100})
		d.Mouse(rdp.MouseEvent{X: 120, Y: 140, Button: rdp.ButtonLeft, Down: true})
		d.Mouse(rdp.MouseEvent{X: 120, Y: 140, Button: rdp.ButtonLeft, Down: false})
		d.Mouse(rdp.MouseEvent{NoMove: true, Wheel: 120})
		d.Mouse(rdp.MouseEvent{NoMove: true, Wheel: -120})
		d.SyncToggles(rdp.ToggleCapsLock | rdp.ToggleNumLock)

		if _, err := d.Capture(); err != nil {
			t.Fatalf("Capture after input: %v", err)
		}
	})

	t.Run("qxl_vga", func(t *testing.T) {
		addr := startQEMU(t, qemu, "qxl", "")
		d, err := New(Options{Addr: addr})
		if err != nil {
			t.Fatalf("New(%s): %v", addr, err)
		}
		defer d.Close()

		f := waitForNonBlankFrame(t, d, 10*time.Second)
		t.Logf("QXL captured %dx%d frame", f.Width, f.Height)

		if _, err := d.Pointer(); err != nil {
			t.Fatalf("QXL Pointer(): %v", err)
		}
	})

	t.Run("password_auth", func(t *testing.T) {
		const secret = "yardparty-spice-test"
		addr := startQEMU(t, qemu, "std", secret)

		if d, err := New(Options{Addr: addr, Password: "wrong-password"}); err == nil {
			d.Close()
			t.Fatal("New with wrong password succeeded, want error")
		}

		d, err := New(Options{Addr: addr, Password: secret})
		if err != nil {
			t.Fatalf("New with valid password: %v", err)
		}
		defer d.Close()

		f := waitForNonBlankFrame(t, d, 10*time.Second)
		t.Logf("authenticated SPICE captured %dx%d frame", f.Width, f.Height)
	})
}

func findQEMUWithSpice() (string, error) {
	// Prefer the system QEMU if it supports SPICE, falling back to PATH.
	candidates := []string{}
	if p, err := exec.LookPath("qemu-system-x86_64"); err == nil {
		candidates = append(candidates, p)
	}
	if _, err := os.Stat("/usr/bin/qemu-system-x86_64"); err == nil {
		candidates = append(candidates, "/usr/bin/qemu-system-x86_64")
	}
	var lastErr error
	for _, p := range candidates {
		out, err := exec.Command(p, "-spice", "help").CombinedOutput()
		if strings.Contains(string(out), "spice options") {
			return p, nil
		}
		lastErr = fmt.Errorf("%s -spice help: %v (%s)", p, err, bytes.TrimSpace(out))
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("qemu-system-x86_64 not found in PATH")
	}
	return "", lastErr
}

func startQEMU(t *testing.T, qemu, vga, password string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	args := []string{
		"-m", "128",
		"-vga", vga,
		"-device", "qemu-xhci",
		"-device", "usb-tablet",
		"-boot", "menu=on",
		"-display", "none",
		"-no-reboot",
	}
	if password != "" {
		args = append(args,
			"-object", "secret,id=spicepw,data="+password,
			"-spice", fmt.Sprintf("port=%d,addr=127.0.0.1,password-secret=spicepw", port),
		)
	} else {
		args = append(args,
			"-spice", fmt.Sprintf("port=%d,addr=127.0.0.1,disable-ticketing=on", port),
		)
	}

	var stderr syncBuffer
	cmd := exec.Command(qemu, args...)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting qemu: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})

	// Wait for QEMU's SPICE port to accept connections.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			c.Close()
			return addr
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for QEMU SPICE on %s; stderr:\n%s", addr, stderr.String())
	return ""
}

func waitForNonBlankFrame(t *testing.T, d *Desktop, timeout time.Duration) *rdp.Frame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f, err := d.Capture()
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		if f.Width > 0 && f.Height > 0 && f.Stride == f.Width*4 && len(f.Pix) == f.Width*f.Height*4 {
			if hasNonZeroRGB(f.Pix) {
				return f
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for non-blank SPICE frame from QEMU")
	return nil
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

func hasNonZeroRGB(pix []byte) bool {
	for i := 0; i+3 < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 0 || pix[i+2] != 0 {
			return true
		}
	}
	return false
}
