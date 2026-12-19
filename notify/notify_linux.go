// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package notify

import (
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

var activeLinuxID uint32

func applyNotice(n *Notice) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		if n == nil {
			activeLinuxID = 0
			return nil
		}
		// Typically a console or a system service with no desktop session.
		return fmt.Errorf("%w: %v", errors.ErrUnsupported, err)
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	if n == nil {
		if activeLinuxID != 0 {
			_ = obj.Call("org.freedesktop.Notifications.CloseNotification", 0, activeLinuxID).Err
			activeLinuxID = 0
		}
		return nil
	}
	timeoutMS := int32(min(max(n.Timeout.Milliseconds(), 1), 0x7FFFFFFF))
	var id uint32
	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		"yardparty",               // app_name
		activeLinuxID,             // replaces_id
		"video-display",           // app_icon
		n.Title,                   // summary
		n.Message,                 // body
		[]string(nil),             // actions
		map[string]dbus.Variant{}, // hints
		timeoutMS,                 // expire_timeout
	)
	if err := call.Store(&id); err != nil {
		return fmt.Errorf("org.freedesktop.Notifications.Notify: %w", err)
	}
	activeLinuxID = id
	return nil
}
