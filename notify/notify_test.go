// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package notify

import (
	"testing"
	"time"
)

func TestNoticeDefaults(t *testing.T) {
	got := (Notice{Message: "192.168.1.206"}).withDefaults()
	if got.Title != DefaultTitle {
		t.Errorf("Title = %q, want %q", got.Title, DefaultTitle)
	}
	if got.Message != "192.168.1.206" {
		t.Errorf("Message = %q, want %q", got.Message, "192.168.1.206")
	}
	if got.Timeout != DefaultTimeout {
		t.Errorf("Timeout = %v, want %v", got.Timeout, DefaultTimeout)
	}

	custom := (Notice{Title: "Custom", Message: "peer", Timeout: 3 * time.Second}).withDefaults()
	if custom.Title != "Custom" || custom.Message != "peer" || custom.Timeout != 3*time.Second {
		t.Errorf("custom = %+v", custom)
	}
}

func TestCombineNotices(t *testing.T) {
	b1 := &Banner{id: 1, notice: (Notice{Message: "192.168.1.206"}).withDefaults()}
	b2 := &Banner{id: 2, notice: (Notice{Message: "alice@example.com"}).withDefaults()}

	single := combineNotices([]*Banner{b1})
	if single.Message != "192.168.1.206" {
		t.Errorf("single.Message = %q, want %q", single.Message, "192.168.1.206")
	}

	multi := combineNotices([]*Banner{b1, b2})
	if multi.Message != "alice@example.com (+1 more)" {
		t.Errorf("multi.Message = %q, want %q", multi.Message, "alice@example.com (+1 more)")
	}
}
