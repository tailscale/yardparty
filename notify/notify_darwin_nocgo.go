// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin && !cgo

package notify

import "os/exec"

func applyNotice(n *Notice) error {
	if n == nil {
		return nil
	}
	const script = `on run argv
	display notification (item 2 of argv) with title (item 1 of argv)
end run`
	cmd := exec.Command("osascript", "-e", script, n.Title, n.Message)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
