// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package fbdesk

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/tailscale/yardparty/evdev"
	"github.com/tailscale/yardparty/rdp"
	"golang.org/x/sys/unix"
)

// TestStructSizes checks that Go struct layouts match the Linux kernel ABI.
// The kernel copies these structs into our memory, so their sizes must match
// the C definitions exactly.
func TestStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(fbVarScreenInfo{}); got != 160 {
		t.Errorf("fb_var_screeninfo is %d bytes, want 160", got)
	}
	want := uintptr(80)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 68
	}
	if got := unsafe.Sizeof(fbFixScreenInfo{}); got != want {
		t.Errorf("fb_fix_screeninfo is %d bytes, want %d", got, want)
	}
	if got := unsafe.Sizeof(uinputSetup{}); got != 92 {
		t.Errorf("uinput_setup is %d bytes, want 92", got)
	}
	if got := unsafe.Sizeof(uinputAbsSetup{}); got != 28 {
		t.Errorf("uinput_abs_setup is %d bytes, want 28", got)
	}
}

func TestChannel(t *testing.T) {
	tests := []struct {
		name string
		px   uint32
		bf   fbBitfield
		want byte
	}{
		{"empty", 0xFFFFFFFF, fbBitfield{Offset: 0, Length: 0}, 0},
		{"8bit", 0x12345678, fbBitfield{Offset: 16, Length: 8}, 0x34},
		{"10bit_max", 0x3FF << 10, fbBitfield{Offset: 10, Length: 10}, 0xFF},
		{"5bit_max", 0x1F << 11, fbBitfield{Offset: 11, Length: 5}, 0xFF},
		{"5bit_zero", 0, fbBitfield{Offset: 11, Length: 5}, 0x00},
		{"6bit_max", 0x3F << 5, fbBitfield{Offset: 5, Length: 6}, 0xFF},
		{"3bit", 0x5 << 2, fbBitfield{Offset: 2, Length: 3}, 0xA0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := channel(tc.px, tc.bf); got != tc.want {
				t.Errorf("channel(%#x, %+v) = %#x, want %#x", tc.px, tc.bf, got, tc.want)
			}
		})
	}
}

func TestCaptureFormats(t *testing.T) {
	t.Run("xrgb8888_fastpath", func(t *testing.T) {
		d := &Desktop{
			vinfo: fbVarScreenInfo{
				XRes: 2, YRes: 2, BitsPerPixel: 32,
				Red:   fbBitfield{Offset: 16, Length: 8},
				Green: fbBitfield{Offset: 8, Length: 8},
				Blue:  fbBitfield{Offset: 0, Length: 8},
			},
			finfo: fbFixScreenInfo{LineLength: 12}, // 4 bytes of row padding
			mem: []byte{
				0x11, 0x22, 0x33, 0xFF, 0x44, 0x55, 0x66, 0xFF, 0xAA, 0xAA, 0xAA, 0xAA,
				0x77, 0x88, 0x99, 0xFF, 0x10, 0x20, 0x30, 0xFF, 0xBB, 0xBB, 0xBB, 0xBB,
			},
			frame: rdp.Frame{Width: 2, Height: 2, Stride: 8, Pix: make([]byte, 16)},
		}
		f, err := d.Capture()
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			0x11, 0x22, 0x33, 0xFF, 0x44, 0x55, 0x66, 0xFF,
			0x77, 0x88, 0x99, 0xFF, 0x10, 0x20, 0x30, 0xFF,
		}
		if !bytes.Equal(f.Pix, want) {
			t.Fatalf("Pix = %x, want %x", f.Pix, want)
		}
	})

	t.Run("xbgr8888_with_offset", func(t *testing.T) {
		// Row 0 is skipped by YOffset=1; column 0 is skipped by XOffset=1.
		row0 := make([]byte, 8)
		row1 := []byte{
			0x00, 0x00, 0x00, 0x00, // skipped pixel at x=0
			0xCC, 0xBB, 0xAA, 0x00, // R=0xCC, G=0xBB, B=0xAA
		}
		d := &Desktop{
			vinfo: fbVarScreenInfo{
				XRes: 1, YRes: 1, XOffset: 1, YOffset: 1, BitsPerPixel: 32,
				Red:   fbBitfield{Offset: 0, Length: 8},
				Green: fbBitfield{Offset: 8, Length: 8},
				Blue:  fbBitfield{Offset: 16, Length: 8},
			},
			finfo: fbFixScreenInfo{LineLength: 8},
			mem:   append(row0, row1...),
			frame: rdp.Frame{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)},
		}
		f, err := d.Capture()
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{0xAA, 0xBB, 0xCC, 0xFF}
		if !bytes.Equal(f.Pix, want) {
			t.Fatalf("Pix = %x, want %x", f.Pix, want)
		}
	})

	t.Run("rgb888_24bpp", func(t *testing.T) {
		d := &Desktop{
			vinfo: fbVarScreenInfo{
				XRes: 1, YRes: 1, BitsPerPixel: 24,
				Red:   fbBitfield{Offset: 16, Length: 8},
				Green: fbBitfield{Offset: 8, Length: 8},
				Blue:  fbBitfield{Offset: 0, Length: 8},
			},
			finfo: fbFixScreenInfo{LineLength: 3},
			mem:   []byte{0x12, 0x34, 0x56},
			frame: rdp.Frame{Width: 1, Height: 1, Stride: 4, Pix: make([]byte, 4)},
		}
		f, err := d.Capture()
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{0x12, 0x34, 0x56, 0xFF}
		if !bytes.Equal(f.Pix, want) {
			t.Fatalf("Pix = %x, want %x", f.Pix, want)
		}
	})

	t.Run("rgb565_16bpp", func(t *testing.T) {
		// Encode pure red (R=31, G=0, B=0) followed by pure green (R=0, G=63, B=0).
		var mem [4]byte
		binary.LittleEndian.PutUint16(mem[0:2], 0x1F<<11)
		binary.LittleEndian.PutUint16(mem[2:4], 0x3F<<5)
		d := &Desktop{
			vinfo: fbVarScreenInfo{
				XRes: 2, YRes: 1, BitsPerPixel: 16,
				Red:   fbBitfield{Offset: 11, Length: 5},
				Green: fbBitfield{Offset: 5, Length: 6},
				Blue:  fbBitfield{Offset: 0, Length: 5},
			},
			finfo: fbFixScreenInfo{LineLength: 4},
			mem:   mem[:],
			frame: rdp.Frame{Width: 2, Height: 1, Stride: 8, Pix: make([]byte, 8)},
		}
		f, err := d.Capture()
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{0x00, 0x00, 0xFF, 0xFF, 0x00, 0xFF, 0x00, 0xFF}
		if !bytes.Equal(f.Pix, want) {
			t.Fatalf("Pix = %x, want %x", f.Pix, want)
		}
	})

	t.Run("closed", func(t *testing.T) {
		d := &Desktop{}
		if _, err := d.Capture(); err == nil {
			t.Fatal("Capture on closed Desktop succeeded, want error")
		}
	})
}

// TestFramebufferDevice exercises fbdesk against a real Linux framebuffer
// device and /dev/uinput. Set YARDPARTY_TEST_FB=1 to require the devices
// rather than skipping when they are unavailable or inaccessible.
func TestFramebufferDevice(t *testing.T) {
	require := os.Getenv("YARDPARTY_TEST_FB") == "1"
	dev := os.Getenv("YARDPARTY_FB_DEVICE")
	if dev == "" {
		dev = "/dev/fb0"
	}
	if _, err := os.Stat(dev); err != nil {
		if require {
			t.Fatalf("framebuffer device %s missing: %v", dev, err)
		}
		t.Skipf("no framebuffer device %s: %v", dev, err)
	}

	d, err := New(dev)
	if err != nil {
		if !require && errors.Is(err, os.ErrPermission) {
			t.Skipf("no permission to open %s: %v", dev, err)
		}
		t.Fatalf("New(%q): %v", dev, err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	t.Logf("captured %s: %dx%d (%dbpp, line=%d)", dev, f.Width, f.Height, d.vinfo.BitsPerPixel, d.finfo.LineLength)

	// When the framebuffer is writable (for example as root in CI), write a
	// known pixel value into the first visible pixel, capture it back, and
	// restore the original bytes.
	if rw, err := os.OpenFile(dev, os.O_RDWR, 0); err == nil {
		defer rw.Close()
		mem, err := unix.Mmap(int(rw.Fd()), 0, int(d.finfo.SMemLen), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			t.Fatalf("rw mmap %s: %v", dev, err)
		}
		defer unix.Munmap(mem)

		bypp := int(d.vinfo.BitsPerPixel / 8)
		off := int(d.vinfo.YOffset)*int(d.finfo.LineLength) + int(d.vinfo.XOffset)*bypp
		orig := bytes.Clone(mem[off : off+bypp])
		defer copy(mem[off:off+bypp], orig)

		// Encode pure red according to the device's bitfield layout.
		var red uint32
		if d.vinfo.Red.Length > 0 {
			red = ((1 << d.vinfo.Red.Length) - 1) << d.vinfo.Red.Offset
		}
		for i := range bypp {
			mem[off+i] = byte(red >> (8 * i))
		}
		f, err = d.Capture()
		if err != nil {
			t.Fatalf("Capture after write: %v", err)
		}
		if f.Pix[0] != 0x00 || f.Pix[1] != 0x00 || f.Pix[2] != 0xFF {
			t.Errorf("first pixel BGR = (%#x, %#x, %#x), want (0x00, 0x00, 0xFF)", f.Pix[0], f.Pix[1], f.Pix[2])
		}
	} else if require {
		t.Fatalf("opening %s read-write for pixel verification: %v", dev, err)
	}

	if d.in == nil {
		if require {
			t.Fatal("uinput device was not initialized")
		}
		t.Log("uinput unavailable; skipping input injection check")
		return
	}

	evPath := waitForUinputEventDevice(t, "yardparty virtual input", 3*time.Second)
	if evPath == "" {
		if require {
			t.Fatal("timed out waiting for /dev/input/event* for yardparty virtual input")
		}
		t.Log("could not locate /dev/input/event* device; skipping readback")
		return
	}
	evFile, err := os.OpenFile(evPath, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		if !require && errors.Is(err, os.ErrPermission) {
			t.Skipf("no permission to read %s: %v", evPath, err)
		}
		t.Fatalf("opening %s: %v", evPath, err)
	}
	defer evFile.Close()

	// Inject a keyboard press/release and a pointer move/click.
	d.Key(rdp.KeyEvent{Down: true, Scancode: 0x1E}) // KEY_A (30)
	d.Key(rdp.KeyEvent{Down: false, Scancode: 0x1E})
	d.Mouse(rdp.MouseEvent{X: 10, Y: 20, Button: rdp.ButtonLeft, Down: true})
	d.Mouse(rdp.MouseEvent{X: 10, Y: 20, Button: rdp.ButtonLeft, Down: false})

	wantKeyA := evdev.KeyCode(0x1E, false)
	var sawKeyDown, sawKeyUp, sawBtnDown, sawAbsX, sawAbsY bool
	evSize := int(unsafe.Sizeof(inputEvent{}))
	buf := make([]byte, evSize*64)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !(sawKeyDown && sawKeyUp && sawBtnDown && sawAbsX && sawAbsY) {
		n, err := evFile.Read(buf)
		if err != nil {
			if errors.Is(err, unix.EAGAIN) {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			t.Fatalf("reading %s: %v", evPath, err)
		}
		for off := 0; off+evSize <= n; off += evSize {
			ev := *(*inputEvent)(unsafe.Pointer(&buf[off]))
			switch {
			case ev.Type == evKey && ev.Code == wantKeyA && ev.Value == 1:
				sawKeyDown = true
			case ev.Type == evKey && ev.Code == wantKeyA && ev.Value == 0:
				sawKeyUp = true
			case ev.Type == evKey && ev.Code == evdev.BtnLeft && ev.Value == 1:
				sawBtnDown = true
			case ev.Type == evAbs && ev.Code == absX && ev.Value == 10:
				sawAbsX = true
			case ev.Type == evAbs && ev.Code == absY && ev.Value == 20:
				sawAbsY = true
			}
		}
	}
	if !sawKeyDown || !sawKeyUp || !sawBtnDown || !sawAbsX || !sawAbsY {
		t.Fatalf("missing uinput events from %s: keyDown=%v keyUp=%v btnDown=%v absX=%v absY=%v",
			evPath, sawKeyDown, sawKeyUp, sawBtnDown, sawAbsX, sawAbsY)
	}
}

func waitForUinputEventDevice(t *testing.T, wantName string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		matches, _ := filepath.Glob("/sys/class/input/event*/device/name")
		for _, m := range matches {
			b, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			if strings.TrimSpace(string(b)) == wantName {
				evName := filepath.Base(filepath.Dir(filepath.Dir(m)))
				devPath := filepath.Join("/dev/input", evName)
				if _, err := os.Stat(devPath); err == nil {
					return devPath
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return ""
}
