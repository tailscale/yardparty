// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package macdesk

import "testing"

func TestMacKeyCode(t *testing.T) {
	tests := []struct {
		sc       uint8
		extended bool
		want     uint16
		wantOK   bool
	}{
		{0x01, false, 0x35, true}, // Escape
		{0x1E, false, 0x00, true}, // A
		{0x1C, false, 0x24, true}, // Return
		{0x1C, true, 0x4C, true},  // Keypad Enter
		{0x5B, true, 0x37, true},  // Left Windows -> Command
		{0x5C, true, 0x36, true},  // Right Windows -> Right Command
		{0x48, true, 0x7E, true},  // Up arrow
		{0xFF, false, 0, false},   // Unmapped basic
		{0xFF, true, 0, false},    // Unmapped extended
	}
	for _, tc := range tests {
		got, ok := macKeyCode(tc.sc, tc.extended)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("macKeyCode(%#x, %v) = (%#x, %v), want (%#x, %v)",
				tc.sc, tc.extended, got, ok, tc.want, tc.wantOK)
		}
	}
}
