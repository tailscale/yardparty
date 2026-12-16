// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package winsvc

import "testing"

func TestSupervisorJobObject(t *testing.T) {
	sup, err := NewSupervisor(SupervisorConfig{Logf: t.Logf})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	sup.Close()
}
