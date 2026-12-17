// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package notify_test

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/tailscale/yardparty/notify"
	"github.com/tailscale/yardparty/windesk"
)

func TestBannerScreenshot(t *testing.T) {
	out := os.Getenv("YARDPARTY_BANNER_SCREENSHOT")
	if out == "" {
		t.Skip("YARDPARTY_BANNER_SCREENSHOT not set")
	}
	prev := windesk.UseGDI
	windesk.UseGDI = true
	t.Cleanup(func() { windesk.UseGDI = prev })

	// Temporarily allow capture so windesk.Capture can render the banner's
	// pixels into the screenshot file for visual inspection.
	notify.SetExcludeFromCaptureForTest(t, false)

	b, err := notify.Observe(notify.Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("notify.Observe: %v", err)
	}
	defer b.Close()
	time.Sleep(300 * time.Millisecond)

	d, err := windesk.New()
	if err != nil {
		t.Fatalf("windesk.New: %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	// Crop a 520x130 region centered at the top of the screen so the
	// banner and surrounding desktop context are easy to inspect.
	cw := min(520, f.Width)
	ch := min(130, f.Height)
	x0 := (f.Width - cw) / 2
	img := image.NewRGBA(image.Rect(0, 0, cw, ch))
	for y := range ch {
		for x := range cw {
			off := y*f.Stride + (x0+x)*4
			b, g, r := f.Pix[off], f.Pix[off+1], f.Pix[off+2]
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}

	fp, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer fp.Close()
	if err := png.Encode(fp, img); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %dx%d screenshot to %s (full desktop %dx%d)", cw, ch, out, f.Width, f.Height)
}
