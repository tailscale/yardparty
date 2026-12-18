// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

// Package notify displays a local desktop warning when one or more remote
// users are observing or controlling the screen.
package notify

import (
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultTitle is used when Notice.Title is empty.
	DefaultTitle = "Your screen is being observed"

	// DefaultTimeout is used on platforms that show transient system
	// notifications rather than a persistent overlay.
	DefaultTimeout = 5 * time.Second
)

// Notice describes a local desktop observation warning.
type Notice struct {
	// Title is the primary heading. If empty, DefaultTitle is used.
	Title string

	// Message is the secondary line, such as the remote peer's IP address
	// or login name.
	Message string

	// Timeout is the auto-dismiss duration on platforms that display
	// transient notifications (such as macOS and Linux). On Windows, the
	// overlay is persistent and remains visible until the Banner is closed.
	Timeout time.Duration
}

func (n Notice) withDefaults() Notice {
	if n.Title == "" {
		n.Title = DefaultTitle
	}
	if n.Timeout <= 0 {
		n.Timeout = DefaultTimeout
	}
	return n
}

// Banner represents an active observation warning on the local desktop.
// Calling Close removes this observer; the warning stays visible until all
// active Banners have been closed.
type Banner struct {
	id     uint64
	notice Notice
	closed bool
	lost   chan struct{} // closed when the on-screen warning is lost
}

var (
	regMu   sync.Mutex
	nextID  uint64
	banners []*Banner
)

// Observe displays an observation warning on the local interactive desktop
// for n and returns a Banner that must be closed when the remote session
// ends.
//
// On Windows, the warning is a persistent, topmost, click-through overlay
// excluded from screen capture (WDA_EXCLUDEFROMCAPTURE) so the remote
// observer neither sees nor can dismiss it.
//
// Multiple concurrent Observe calls are supported; the warning remains
// visible until every returned Banner has been closed.
func Observe(n Notice) (*Banner, error) {
	n = n.withDefaults()
	regMu.Lock()
	defer regMu.Unlock()

	nextID++
	b := &Banner{id: nextID, notice: n, lost: make(chan struct{})}
	banners = append(banners, b)
	if err := syncActiveLocked(); err != nil {
		banners = banners[:len(banners)-1]
		return nil, err
	}
	return b, nil
}

// Lost returns a channel that is closed if the on-screen warning goes away
// while b is still open, such as when its window is destroyed.
// The remote session that b stands for should then end.
// Only Windows detects this.
func (b *Banner) Lost() <-chan struct{} {
	return b.lost
}

// Update changes the notice displayed for b while keeping it active.
func (b *Banner) Update(n Notice) error {
	if b == nil {
		return nil
	}
	n = n.withDefaults()
	regMu.Lock()
	defer regMu.Unlock()
	if b.closed {
		return nil
	}
	b.notice = n
	return syncActiveLocked()
}

// Close removes b's observation registration. When the last active Banner
// is closed, the on-screen warning is dismissed. Close is idempotent.
func (b *Banner) Close() error {
	if b == nil {
		return nil
	}
	regMu.Lock()
	defer regMu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for i, cur := range banners {
		if cur == b {
			banners = append(banners[:i], banners[i+1:]...)
			break
		}
	}
	return syncActiveLocked()
}

func syncActiveLocked() error {
	if len(banners) == 0 {
		return applyNotice(nil)
	}
	combined := combineNotices(banners)
	return applyNotice(&combined)
}

func combineNotices(bs []*Banner) Notice {
	first := bs[len(bs)-1].notice
	if len(bs) == 1 {
		return first
	}
	extra := len(bs) - 1
	if first.Message != "" {
		first.Message = fmt.Sprintf("%s (+%d more)", first.Message, extra)
	} else {
		first.Message = fmt.Sprintf("%d observers", len(bs))
	}
	return first
}
