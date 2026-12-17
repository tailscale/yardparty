// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build !windows && !darwin && !linux

package notify

import "errors"

func applyNotice(n *Notice) error {
	if n == nil {
		return nil
	}
	return errors.ErrUnsupported
}
