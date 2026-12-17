// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin && cgo

package notify

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	var code int
	RunMain(func() {
		code = m.Run()
	})
	os.Exit(code)
}

func TestObserveDarwinPanel(t *testing.T) {
	if !darwinHasAppLoop() {
		t.Fatal("NSApplication loop is not running")
	}

	if out := os.Getenv("YARDPARTY_MAC_SCREENSHOT"); out != "" {
		// Temporarily disable NSWindowSharingNone so screencapture includes
		// the panel for visual inspection.
		prev := excludeFromCapture
		excludeFromCapture = false
		t.Cleanup(func() { excludeFromCapture = prev })
	}

	b1, err := Observe(Notice{Message: "192.168.1.206"})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	defer b1.Close()

	if !darwinPanelVisible() {
		t.Fatal("panel is not visible after Observe")
	}

	if out := os.Getenv("YARDPARTY_MAC_SCREENSHOT"); out != "" {
		time.Sleep(300 * time.Millisecond)
		if err := exec.Command("screencapture", "-x", out).Run(); err != nil {
			t.Fatalf("screencapture: %v", err)
		}
		t.Logf("wrote macOS NSPanel screenshot to %s", out)
	}

	b2, err := Observe(Notice{Message: "alice@example.com (100.64.1.2)"})
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	defer b2.Close()

	if err := b1.Close(); err != nil {
		t.Fatalf("b1.Close: %v", err)
	}
	if !darwinPanelVisible() {
		t.Fatal("panel closed while b2 is still active")
	}

	if err := b2.Close(); err != nil {
		t.Fatalf("b2.Close: %v", err)
	}
	if darwinPanelVisible() {
		t.Fatal("panel is still visible after closing all observers")
	}
}
