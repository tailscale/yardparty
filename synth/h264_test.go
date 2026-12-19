// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package synth

import (
	"bytes"
	"context"
	"os/exec"
	"testing"
)

// TestH264Decodes checks the stream with a real decoder: ffmpeg gets the
// pictures of the synthetic desktop back from it.
func TestH264Decodes(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	// The size is not a multiple of 16, so the stream has cropping.
	const w, h, frames = 330, 250, 3
	d := NewH264(w, h)
	d.Interval = 1
	var stream []byte
	for range frames {
		f, err := d.ReadH264(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !f.Key || f.Width != w || f.Height != h {
			t.Fatalf("frame = %dx%d key=%v, want a %dx%d key frame", f.Width, f.Height, f.Key, w, h)
		}
		stream = append(stream, f.Data...)
	}
	want, err := d.Capture()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(ffmpeg, "-v", "error", "-f", "h264", "-i", "-",
		"-vf", "scale=in_color_matrix=bt709:in_range=pc:flags=accurate_rnd+full_chroma_int",
		"-pix_fmt", "bgr0", "-f", "rawvideo", "-")
	cmd.Stdin = bytes.NewReader(stream)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, stderr.Bytes())
	}
	if len(got) != frames*w*h*4 {
		t.Fatalf("ffmpeg decoded %d bytes, want %d frames of %dx%d (%d bytes)\n%s", len(got), frames, w, h, frames*w*h*4, stderr.Bytes())
	}
	// The colors of 4:2:0 pictures are those of the desktop only where
	// neighbors have about the same color, so compare the averages.
	last := got[(frames-1)*w*h*4:]
	var diff, n int
	for i := range last {
		if i%4 == 3 {
			continue
		}
		diff += max(int(last[i])-int(want.Pix[i]), int(want.Pix[i])-int(last[i]))
		n++
	}
	if avg := float64(diff) / float64(n); avg > 4 {
		t.Fatalf("the decoded picture differs from the desktop by %.1f per color value on average, want at most 4", avg)
	}
}
