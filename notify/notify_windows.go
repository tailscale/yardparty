// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package notify

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wsPopup = 0x80000000

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	lwaAlpha           = 0x00000002
	wdaExcludeFromCap  = 0x00000011
	swShowNoActivate   = 4
	swpNoZOrder        = 0x0004
	swpNoActivate      = 0x0010
	htTransparent      = ^uintptr(0) // (LRESULT)-1
	maNoActivateAndEat = 4

	wmDestroy       = 0x0002
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmMouseActivate = 0x0021
	wmDisplayChange = 0x007E
	wmNCHitTest     = 0x0084
	wmTimer         = 0x0113
	wmBannerUpdate  = 0x8001 // WM_APP + 1
	wmBannerDestroy = 0x8002 // WM_APP + 2

	smCXScreen   = 0
	logPixelsX   = 88
	genericAll   = 0x10000000
	uoiName      = 2
	psSolid      = 0
	transparent  = 1
	fwNormal     = 400
	fwSemibold   = 600
	cleartypeQ   = 5
	dtLeft       = 0x00000000
	dtVCenter    = 0x00000004
	dtSingleLine = 0x00000020
	dtNoPrefix   = 0x00000800
	dtEndEllip   = 0x00008000
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

type msgT struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type paintStruct struct {
	HDC       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type logFontW struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [32]uint16
}

type bannerState struct {
	title   []uint16 // UTF-16 without trailing NUL
	message []uint16 // UTF-16 without trailing NUL
	dpi     int32
}

var (
	bannerClassName = mustUTF16Ptr("YardpartyObserveBanner")
	bannerWndProcCB = syscall.NewCallback(bannerWndProc)

	// excludeFromCapture controls whether SetWindowDisplayAffinity with
	// WDA_EXCLUDEFROMCAPTURE is applied. It is always true in production
	// and only disabled by opt-in screenshot tests.
	excludeFromCapture = true

	bannerMu      sync.Mutex
	bannerWindows = map[uintptr]*bannerState{}
	activeBanner  uintptr
	activeDone    chan struct{}
	bannerClosing bool // whether applyNotice asked activeBanner to close
)

func mustUTF16Ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}

// applyNotice updates the persistent Windows banner to show n, or closes
// it when n is nil. It is called with regMu held.
func applyNotice(n *Notice) error {
	if n == nil {
		bannerMu.Lock()
		hwnd := activeBanner
		done := activeDone
		bannerClosing = hwnd != 0
		bannerMu.Unlock()
		if hwnd != 0 {
			postMessage(hwnd, wmBannerDestroy, 0, 0)
			if done != nil {
				<-done
			}
		}
		return nil
	}

	titleU16 := utf16.Encode([]rune(n.Title))
	msgU16 := utf16.Encode([]rune(n.Message))

	bannerMu.Lock()
	hwnd := activeBanner
	if hwnd != 0 {
		if st := bannerWindows[hwnd]; st != nil {
			st.title = titleU16
			st.message = msgU16
		}
		bannerMu.Unlock()
		postMessage(hwnd, wmBannerUpdate, 0, 0)
		return nil
	}
	bannerMu.Unlock()

	ready := make(chan error, 1)
	done := make(chan struct{})
	go runBanner(titleU16, msgU16, ready, done)
	return <-ready
}

func runBanner(titleU16, msgU16 []uint16, ready chan<- error, done chan struct{}) {
	defer close(done)

	// Never unlock this OS thread so Windows cleans up any thread desktop
	// association when the goroutine exits.
	runtime.LockOSThread()

	// Switch to the active input desktop on a best-effort basis so
	// notifications shown from a SYSTEM console-session helper appear on
	// the desktop the user is looking at, such as the lock screen.
	var hDesk uintptr
	origDesk := getThreadDesktop(windows.GetCurrentThreadId())
	if h := openInputDesktop(0, false, genericAll); h != 0 {
		if setThreadDesktop(h) {
			hDesk = h
		} else {
			closeDesktop(h)
		}
	}
	if hDesk != 0 {
		// A desktop handle cannot be closed while a thread is using it,
		// so switch back first. That works once the window is gone.
		defer func() {
			setThreadDesktop(origDesk)
			closeDesktop(hDesk)
		}()
	}

	hInst := getModuleHandle(nil)
	wc := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   bannerWndProcCB,
		Instance:  hInst,
		ClassName: bannerClassName,
	}
	if _, err := registerClassEx(&wc); err != nil {
		const errClassAlreadyExists = syscall.Errno(1410)
		if err != errClassAlreadyExists {
			ready <- fmt.Errorf("RegisterClassEx: %w", err)
			return
		}
	}

	dpi := screenDPI()
	if getSystemMetrics(smCXScreen) <= 0 {
		ready <- fmt.Errorf("no screen available")
		return
	}

	// WS_EX_LAYERED | WS_EX_TRANSPARENT makes the window click-through so
	// neither local nor remote mouse clicks can interact with or dismiss it.
	hwnd, err := createWindowEx(
		wsExTopmost|wsExToolWindow|wsExNoActivate|wsExLayered|wsExTransparent,
		bannerClassName,
		nil,
		wsPopup,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if err != nil {
		ready <- fmt.Errorf("CreateWindowEx: %w", err)
		return
	}

	// Configure layered alpha (opaque so underlying text does not bleed
	// through while preserving WS_EX_TRANSPARENT click-through behavior).
	setLayeredWindowAttributes(hwnd, 0, 255, lwaAlpha)

	// Exclude the window from DXGI Desktop Duplication and GDI BitBlt capture
	// (Windows 10 2004+ and Windows 11) so the remote RDP observer does not
	// see it while the local user always does.
	if excludeFromCapture {
		_ = setWindowDisplayAffinity(hwnd, wdaExcludeFromCap)
	}

	placeBanner(hwnd, dpi)

	state := &bannerState{
		title:   titleU16,
		message: msgU16,
		dpi:     dpi,
	}
	bannerMu.Lock()
	bannerWindows[hwnd] = state
	activeBanner = hwnd
	activeDone = done
	bannerMu.Unlock()

	showWindow(hwnd, swShowNoActivate)
	updateWindow(hwnd)
	ready <- nil

	// A window cannot move to another desktop,
	// so check periodically whether the input desktop has changed.
	deskName := desktopName(getThreadDesktop(windows.GetCurrentThreadId()))
	setTimer(hwnd, 1, 500, 0)

	var m msgT
	for getMessage(&m, 0, 0, 0) > 0 {
		if m.message == wmTimer && m.hwnd == hwnd {
			followInputDesktop(hwnd, deskName)
			continue
		}
		translateMessage(&m)
		dispatchMessage(&m)
	}
}

// placeBanner sizes the banner window hwnd for dpi
// and centers it at the top of the primary screen.
func placeBanner(hwnd uintptr, dpi int32) {
	scale := func(px int32) int32 { return (px*dpi + 48) / 96 }

	screenW := getSystemMetrics(smCXScreen)
	winW := scale(330)
	winH := scale(62)
	if winW > screenW-scale(32) {
		winW = max(scale(200), screenW-scale(32))
	}
	setWindowPos(hwnd, 0, (screenW-winW)/2, scale(10), winW, winH, swpNoZOrder|swpNoActivate)

	rad := scale(16)
	if rgn := createRoundRectRgn(0, 0, winW+1, winH+1, rad, rad); rgn != 0 {
		// On success Windows owns rgn; only delete it if SetWindowRgn fails.
		if setWindowRgn(hwnd, rgn, true) == 0 {
			deleteObject(rgn)
		}
	}
}

// followInputDesktop replaces the banner window hwnd,
// which is on the desktop named deskName,
// with a new one on the input desktop if that is a different desktop,
// as happens when the session is locked or unlocked or a UAC prompt appears.
// It must be called on the thread that owns hwnd.
func followInputDesktop(hwnd uintptr, deskName string) {
	h := openInputDesktop(0, false, genericAll)
	if h == 0 {
		// Typically access denied: the input desktop is Winlogon
		// and the process is not running as SYSTEM.
		return
	}
	inputName := desktopName(h)
	closeDesktop(h)
	if inputName == deskName {
		return
	}

	// applyNotice runs with regMu held and may be waiting for this thread
	// to destroy hwnd. If so, leave the window alone.
	if !regMu.TryLock() {
		return
	}
	defer regMu.Unlock()

	bannerMu.Lock()
	st := bannerWindows[hwnd]
	isActive := activeBanner == hwnd
	bannerMu.Unlock()
	if !isActive || st == nil {
		return
	}

	// The new banner's thread attaches to the input desktop
	// and takes over as the active banner.
	ready := make(chan error, 1)
	go runBanner(st.title, st.message, ready, make(chan struct{}))
	if <-ready == nil {
		destroyWindow(hwnd)
	}
}

func desktopName(h uintptr) string {
	var buf [256]uint16
	var needed uint32
	if !getUserObjectInformation(h, uoiName, &buf[0], uint32(unsafe.Sizeof(buf)), &needed) {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func screenDPI() int32 {
	hdc := getDC(0)
	if hdc == 0 {
		return 96
	}
	defer releaseDC(0, hdc)
	if dpi := getDeviceCaps(hdc, logPixelsX); dpi >= 96 {
		return dpi
	}
	return 96
}

func bannerWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmNCHitTest:
		return htTransparent
	case wmMouseActivate:
		return maNoActivateAndEat
	case wmClose:
		// Ignore external close requests so the warning cannot be dismissed
		// until the observation session actually ends.
		return 0
	case wmDisplayChange:
		// The screen resolution changed, as it does when a remote client
		// resizes the desktop.
		bannerMu.Lock()
		st := bannerWindows[hwnd]
		bannerMu.Unlock()
		if st != nil {
			placeBanner(hwnd, st.dpi)
		}
		return 0
	case wmBannerUpdate:
		invalidateRect(hwnd, nil, false)
		updateWindow(hwnd)
		return 0
	case wmBannerDestroy:
		// Like WM_CLOSE, ignore requests that did not come from applyNotice.
		bannerMu.Lock()
		closing := bannerClosing && activeBanner == hwnd
		bannerMu.Unlock()
		if closing {
			destroyWindow(hwnd)
		}
		return 0
	case wmPaint:
		var ps paintStruct
		hdc := beginPaint(hwnd, &ps)
		if hdc != 0 {
			bannerMu.Lock()
			var st bannerState
			have := false
			if cur := bannerWindows[hwnd]; cur != nil {
				st = *cur
				have = true
			}
			bannerMu.Unlock()
			if have {
				paintBanner(hwnd, hdc, &st)
			}
			endPaint(hwnd, &ps)
		}
		return 0
	case wmDestroy:
		bannerMu.Lock()
		delete(bannerWindows, hwnd)
		if activeBanner == hwnd {
			activeBanner = 0
			activeDone = nil
			if !bannerClosing {
				go bannerLost()
			}
			bannerClosing = false
		}
		bannerMu.Unlock()
		postQuitMessage(0)
		return 0
	default:
		return defWindowProc(hwnd, msg, wParam, lParam)
	}
}

// bannerLost marks every open Banner as lost.
// It is called when the banner window is destroyed
// while observers are still registered.
func bannerLost() {
	regMu.Lock()
	defer regMu.Unlock()
	for _, b := range banners {
		select {
		case <-b.lost:
		default:
			close(b.lost)
		}
	}
}

func rgb(r, g, b byte) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

func paintBanner(hwnd, hdc uintptr, st *bannerState) {
	var rc rect
	getClientRect(hwnd, &rc)
	scale := func(px int32) int32 { return (px*st.dpi + 48) / 96 }

	// Fill the rounded card background and border using a neutral
	// Windows-style surface.
	bgBrush := createSolidBrush(rgb(252, 252, 253))
	borderPen := createPen(psSolid, max(1, scale(1)), rgb(203, 213, 225))
	oldBrush := selectObject(hdc, bgBrush)
	oldPen := selectObject(hdc, borderPen)
	rad := scale(16)
	roundRect(hdc, rc.Left, rc.Top, rc.Right, rc.Bottom, rad, rad)
	selectObject(hdc, oldBrush)
	selectObject(hdc, oldPen)
	deleteObject(bgBrush)
	deleteObject(borderPen)

	// Draw a circular badge with a single monitor on a stand and a live
	// observation indicator dot.
	badgeSize := scale(38)
	badgeX := scale(12)
	badgeY := (rc.Bottom - badgeSize) / 2
	badgeColor := rgb(239, 246, 255)
	badgeBrush := createSolidBrush(badgeColor)
	badgePen := createPen(psSolid, 1, rgb(219, 234, 254))
	oldBrush = selectObject(hdc, badgeBrush)
	oldPen = selectObject(hdc, badgePen)
	ellipse(hdc, badgeX, badgeY, badgeX+badgeSize, badgeY+badgeSize)
	selectObject(hdc, oldBrush)
	selectObject(hdc, oldPen)
	deleteObject(badgeBrush)
	deleteObject(badgePen)

	stroke := max(1, scale(2))
	inkColor := rgb(30, 41, 59)
	iconPen := createPen(psSolid, stroke, inkColor)
	screenFill := createSolidBrush(rgb(255, 255, 255))
	oldBrush = selectObject(hdc, screenFill)
	oldPen = selectObject(hdc, iconPen)
	// Draw the monitor bezel, neck, and base.
	roundRect(hdc, badgeX+scale(8), badgeY+scale(9), badgeX+scale(30), badgeY+scale(24), scale(3), scale(3))
	inkBrush := createSolidBrush(inkColor)
	selectObject(hdc, inkBrush)
	rectangle(hdc, badgeX+scale(17), badgeY+scale(24), badgeX+scale(21), badgeY+scale(27))
	rectangle(hdc, badgeX+scale(13), badgeY+scale(27), badgeX+scale(25), badgeY+scale(29))
	selectObject(hdc, oldBrush)
	selectObject(hdc, oldPen)
	deleteObject(iconPen)
	deleteObject(screenFill)
	deleteObject(inkBrush)

	// Draw the live observation dot inside the monitor screen.
	dotColor := rgb(37, 99, 235)
	dotBrush := createSolidBrush(dotColor)
	dotPen := createPen(psSolid, 1, dotColor)
	oldBrush = selectObject(hdc, dotBrush)
	oldPen = selectObject(hdc, dotPen)
	ellipse(hdc, badgeX+scale(16), badgeY+scale(14), badgeX+scale(22), badgeY+scale(20))
	selectObject(hdc, oldBrush)
	selectObject(hdc, oldPen)
	deleteObject(dotBrush)
	deleteObject(dotPen)

	setBkMode(hdc, transparent)

	textLeft := badgeX + badgeSize + scale(12)
	textRight := rc.Right - scale(14)
	flags := uint32(dtLeft | dtVCenter | dtSingleLine | dtNoPrefix | dtEndEllip)

	titleFont := makeUIFont(-scale(15), fwSemibold)
	oldFont := selectObject(hdc, titleFont)
	setTextColor(hdc, rgb(24, 24, 27))
	if len(st.title) > 0 {
		titleRC := rect{Left: textLeft, Top: scale(10), Right: textRight, Bottom: scale(32)}
		if len(st.message) == 0 {
			titleRC.Top = 0
			titleRC.Bottom = rc.Bottom
		}
		drawText(hdc, &st.title[0], int32(len(st.title)), &titleRC, flags)
	}
	selectObject(hdc, oldFont)
	deleteObject(titleFont)

	if len(st.message) > 0 {
		msgFont := makeUIFont(-scale(13), fwNormal)
		oldFont = selectObject(hdc, msgFont)
		setTextColor(hdc, rgb(82, 82, 91))
		msgRC := rect{Left: textLeft, Top: scale(31), Right: textRight, Bottom: scale(51)}
		drawText(hdc, &st.message[0], int32(len(st.message)), &msgRC, flags)
		selectObject(hdc, oldFont)
		deleteObject(msgFont)
	}
}

func makeUIFont(height, weight int32) uintptr {
	lf := logFontW{
		Height:  height,
		Weight:  weight,
		Quality: cleartypeQ,
	}
	copy(lf.FaceName[:], utf16.Encode([]rune("Segoe UI")))
	return createFontIndirect(&lf)
}
