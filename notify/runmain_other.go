// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build !(darwin && cgo)

package notify

// RunMain runs fn on the main goroutine. On macOS with cgo, it runs AppKit's
// NSApplication event loop on the main OS thread while fn runs in a
// goroutine so Observe can render a persistent, capture-excluded NSPanel.
func RunMain(fn func()) {
	fn()
}
