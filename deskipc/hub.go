// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package deskipc

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tailscale/yardparty/notify"
	"github.com/tailscale/yardparty/rdp"
)

// A Hub holds the current Client (the connection to the current helper
// process) and hands out rdp.Desktops that keep working across helper
// changes. While no helper is connected, desktops keep returning their
// last frame for up to helperWait, so RDP connections survive the gap.
// The helper also displays the observation banner, so a desktop that has
// had no helper for longer than that fails, which ends its RDP connection.
type Hub struct {
	mu        sync.Mutex
	cur       *Client
	gen       uint64        // incremented on each Set
	wake      chan struct{} // closed and replaced on each Set
	observers []*hubObserver
	noticeGen uint64 // generation of the client that displays the observers' banner

	// noticeMu serializes SetNotice RPCs so a re-apply goroutine started by
	// Set cannot deliver a stale notice after a concurrent Close cleared it.
	noticeMu sync.Mutex

	nextView atomic.Uint32
}

type hubObserver struct {
	hub    *Hub
	notice notify.Notice
	closed bool
}

// helperWait is how long a desktop or banner waits for a helper to connect,
// and so the longest an RDP connection goes on without its banner.
const helperWait = 15 * time.Second

var errNoHelper = errors.New("no desktop helper available")

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{wake: make(chan struct{})}
}

// Set makes c (which may be nil) the current client. If any observation
// banners are active on h, the new client is immediately updated with the
// current banner.
func (h *Hub) Set(c *Client) {
	h.mu.Lock()
	h.cur = c
	h.gen++
	close(h.wake)
	h.wake = make(chan struct{})
	hasObs := len(h.observers) > 0
	h.mu.Unlock()
	if c != nil && hasObs {
		go func() {
			if err := h.syncNotice(c); err != nil {
				c.Close() // do not serve a desktop without its banner
			}
		}()
	}
}

func (h *Hub) syncNotice(target *Client) error {
	h.noticeMu.Lock()
	defer h.noticeMu.Unlock()
	h.mu.Lock()
	c := h.cur
	if target != nil && c != target {
		h.mu.Unlock()
		return nil
	}
	if c != nil && c.Broken() {
		c = nil
	}
	notice := h.combinedNoticeLocked()
	h.mu.Unlock()
	if c == nil {
		if notice != nil {
			return errNoHelper
		}
		return nil
	}
	if err := c.SetNotice(notice); err != nil {
		return err
	}
	h.mu.Lock()
	if h.cur == c && h.noticeGen != h.gen {
		h.noticeGen = h.gen
		close(h.wake) // c is usable now
		h.wake = make(chan struct{})
	}
	h.mu.Unlock()
	return nil
}

// current returns the current client and its generation.
// The client is nil if there is none, it is broken,
// or it does not display the observers' banner yet.
func (h *Hub) current() (*Client, uint64, chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.cur
	if c != nil && (c.Broken() || len(h.observers) > 0 && h.noticeGen != h.gen) {
		c = nil
	}
	return c, h.gen, h.wake
}

// waitClient waits up to d for a usable client.
func (h *Hub) waitClient(d time.Duration) (*Client, uint64) {
	deadline := time.After(d)
	for {
		c, gen, wake := h.current()
		if c != nil {
			return c, gen
		}
		select {
		case <-wake:
		case <-deadline:
			return nil, gen
		}
	}
}

// NewDesktop returns an rdp.Desktop backed by the hub's current client.
func (h *Hub) NewDesktop() (rdp.Desktop, error) {
	return &proxy{hub: h, view: h.nextView.Add(1)}, nil
}

// Observe displays a persistent observation banner on the helper's
// interactive desktop until the returned io.Closer is closed.
// It fails if the banner cannot be displayed,
// including when no helper connects in time.
func (h *Hub) Observe(n notify.Notice) (io.Closer, error) {
	if c, _ := h.waitClient(helperWait); c == nil {
		return nil, errNoHelper
	}
	obs := &hubObserver{hub: h, notice: n}
	h.mu.Lock()
	h.observers = append(h.observers, obs)
	h.mu.Unlock()
	if err := h.syncNotice(nil); err != nil {
		obs.Close()
		return nil, err
	}
	return obs, nil
}

func (o *hubObserver) Close() error {
	h := o.hub
	h.mu.Lock()
	if o.closed {
		h.mu.Unlock()
		return nil
	}
	o.closed = true
	for i, cur := range h.observers {
		if cur == o {
			h.observers = append(h.observers[:i], h.observers[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
	return h.syncNotice(nil)
}

func (h *Hub) combinedNoticeLocked() *notify.Notice {
	if len(h.observers) == 0 {
		return nil
	}
	n := h.observers[len(h.observers)-1].notice
	if len(h.observers) > 1 {
		extra := len(h.observers) - 1
		if n.Message != "" {
			n.Message = fmt.Sprintf("%s (+%d more)", n.Message, extra)
		} else {
			n.Message = fmt.Sprintf("%d observers", len(h.observers))
		}
	}
	return &n
}

// proxy is an rdp.Desktop, rdp.PointerSource and rdp.Clipboard that
// forwards to the hub's current client.
type proxy struct {
	hub  *Hub
	view uint32

	mu      sync.Mutex // guards the fields below
	gen     uint64     // generation of the client mirror came from
	lostAt  time.Time  // when captures started failing; zero if they work
	mirror  *rdp.Frame
	shape   *rdp.PointerShape
	clipSeq uint32
}

func (p *proxy) Capture() (*rdp.Frame, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	wait := time.Duration(0)
	if p.mirror == nil {
		wait = helperWait // nothing to show yet
	}
	var f *rdp.Frame
	err := errNoHelper
	if c, gen := p.hub.waitClient(wait); c != nil {
		if gen != p.gen {
			// A new helper has no state for our view, so its first capture
			// sends every tile, overwriting the mirror.
			p.gen = gen
			p.shape = nil
		}
		f, err = c.CaptureInto(p.view, p.mirror)
	}
	if err != nil {
		// Keep showing the last frame while a helper is being replaced,
		// such as on a console session change, but not for long:
		// nothing displays the banner meanwhile.
		if p.mirror == nil {
			return nil, err
		}
		if p.lostAt.IsZero() {
			p.lostAt = time.Now()
		} else if time.Since(p.lostAt) > helperWait {
			return nil, err
		}
		p.mirror.DirtyValid, p.mirror.Dirty, p.mirror.Moves = true, nil, nil // unchanged
		return p.mirror, nil
	}
	p.lostAt = time.Time{}
	p.mirror = f
	return f, nil
}

func (p *proxy) client() *Client {
	c, _, _ := p.hub.current()
	return c
}

func (p *proxy) Key(e rdp.KeyEvent) {
	if c := p.client(); c != nil {
		c.Key(e)
	}
}

func (p *proxy) Mouse(e rdp.MouseEvent) {
	if c := p.client(); c != nil {
		c.Mouse(e)
	}
}

func (p *proxy) SyncToggles(flags uint32) {
	if c := p.client(); c != nil {
		c.SyncToggles(flags)
	}
}

func (p *proxy) Pointer() (rdp.PointerState, error) {
	c := p.client()
	if c == nil {
		return rdp.PointerState{}, errors.New("no desktop helper available")
	}
	p.mu.Lock()
	have := p.shape
	p.mu.Unlock()
	st, err := c.Pointer(have)
	if err != nil {
		return st, err
	}
	p.mu.Lock()
	p.shape = st.Shape
	p.mu.Unlock()
	return st, nil
}

func (p *proxy) ClipboardSequence() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.client(); c != nil {
		if seq, err := c.ClipboardSequence(); err == nil {
			p.clipSeq = seq
		}
	}
	return p.clipSeq
}

func (p *proxy) ClipboardText() (string, bool) {
	c := p.client()
	if c == nil {
		return "", false
	}
	text, ok, err := c.ClipboardText()
	return text, ok && err == nil
}

func (p *proxy) SetClipboardText(text string) (uint32, error) {
	c := p.client()
	if c == nil {
		return 0, errors.New("no desktop helper available")
	}
	return c.SetClipboardText(text)
}

func (p *proxy) Close() error {
	if c := p.client(); c != nil {
		c.CloseView(p.view)
	}
	return nil
}

func (p *proxy) SetSize(w, h int) error {
	c := p.client()
	if c == nil {
		return errors.New("no desktop helper available")
	}
	return c.SetSize(w, h)
}

func (p *proxy) RestoreSize() error {
	c := p.client()
	if c == nil {
		return errors.New("no desktop helper available")
	}
	return c.RestoreSize()
}

func (p *proxy) ReadAudio() ([]byte, error) {
	c := p.client()
	if c == nil {
		return nil, nil // no helper right now; silence
	}
	pcm, err := c.ReadAudio()
	if err != nil {
		return nil, nil
	}
	return pcm, nil
}

func (p *proxy) Observe(n notify.Notice) (io.Closer, error) {
	return p.hub.Observe(n)
}
