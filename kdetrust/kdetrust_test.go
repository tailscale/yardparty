// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package kdetrust

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopFile(t *testing.T) {
	got := string(DesktopFile(DefaultAppID, "/usr/local/bin/yardparty"))
	for _, want := range []string{
		"[Desktop Entry]\n",
		"Exec=/usr/local/bin/yardparty\n",
		"X-KDE-Wayland-Interfaces=zkde_screencast_unstable_v1,org_kde_kwin_fake_input\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("DesktopFile missing %q in:\n%s", want, got)
		}
	}
}

func TestInstallDesktopFile(t *testing.T) {
	dir := t.TempDir()
	realExe := filepath.Join(dir, "yardparty-real")
	if err := os.WriteFile(realExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkExe := filepath.Join(dir, "yardparty-link")
	if err := os.Symlink(realExe, linkExe); err != nil {
		t.Fatal(err)
	}

	appDir := filepath.Join(dir, "applications")
	path, err := InstallDesktopFile(appDir, DefaultAppID, linkExe)
	if err != nil {
		t.Fatalf("InstallDesktopFile: %v", err)
	}
	wantPath := DesktopFilePath(appDir, DefaultAppID)
	if path != wantPath {
		t.Fatalf("path = %q, want %q", path, wantPath)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(realExe)
	if !strings.Contains(string(data), "Exec="+resolved+"\n") {
		t.Errorf("desktop file did not resolve symlink to %q:\n%s", resolved, data)
	}

	// Reject invalid app IDs and relative executable paths.
	for _, badID := range []string{"", "yardparty", "io.github.has-dash.yardparty", "123.bad.id"} {
		if _, err := InstallDesktopFile(appDir, badID, realExe); err == nil {
			t.Errorf("InstallDesktopFile(%q) succeeded, want error", badID)
		}
	}
	if _, err := InstallDesktopFile(appDir, DefaultAppID, "relative/yardparty"); err == nil {
		t.Error("InstallDesktopFile with relative exe succeeded, want error")
	}
}
