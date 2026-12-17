// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin && cgo

package notify

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework CoreFoundation -framework QuartzCore
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include "banner_darwin.h"

static CFUserNotificationRef createNotice(const char *title, const char *message, double timeoutSec, SInt32 *errOut) {
	CFStringRef cfTitle = CFStringCreateWithCString(kCFAllocatorDefault, title, kCFStringEncodingUTF8);
	CFStringRef cfMsg = CFStringCreateWithCString(kCFAllocatorDefault, message, kCFStringEncodingUTF8);
	if (!cfTitle || !cfMsg) {
		if (cfTitle) CFRelease(cfTitle);
		if (cfMsg) CFRelease(cfMsg);
		*errOut = -1;
		return NULL;
	}

	const void *keys[3] = {
		kCFUserNotificationAlertHeaderKey,
		kCFUserNotificationAlertMessageKey,
		kCFUserNotificationDefaultButtonTitleKey,
	};
	const void *vals[3] = {
		cfTitle,
		cfMsg,
		CFSTR("OK"),
	};
	CFDictionaryRef dict = CFDictionaryCreate(
		kCFAllocatorDefault,
		keys, vals, 3,
		&kCFTypeDictionaryKeyCallBacks,
		&kCFTypeDictionaryValueCallBacks
	);
	CFRelease(cfTitle);
	CFRelease(cfMsg);
	if (!dict) {
		*errOut = -1;
		return NULL;
	}

	SInt32 err = 0;
	CFUserNotificationRef ref = CFUserNotificationCreate(
		kCFAllocatorDefault,
		timeoutSec,
		kCFUserNotificationNoteAlertLevel,
		&err,
		dict
	);
	CFRelease(dict);
	*errOut = err;
	if (ref != NULL) {
		// Retain a second reference for the caller so finishNotice releasing
		// its own reference cannot invalidate a later cancelNotice call.
		CFRetain(ref);
	}
	return ref;
}

static void cancelNotice(CFUserNotificationRef ref) {
	CFUserNotificationCancel(ref);
	CFRelease(ref);
}

static void finishNotice(CFUserNotificationRef ref, double timeoutSec) {
	CFOptionFlags flags = 0;
	CFUserNotificationReceiveResponse(ref, timeoutSec + 1.0, &flags);
	CFRelease(ref);
}
*/
import "C"

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

var (
	// excludeFromCapture controls whether the macOS NSPanel sets
	// NSWindowSharingNone. It is always true in production and only disabled
	// by opt-in screenshot tests.
	excludeFromCapture = true

	activeCFRef C.CFUserNotificationRef
)

func applyNotice(n *Notice) error {
	// Prefer a persistent, click-through, capture-excluded AppKit NSPanel
	// whenever the host process is running an NSApplication event loop (for
	// example inside Tailscale.app or an Aqua GUI helper).
	if C.darwinHasAppLoop() != 0 {
		if activeCFRef != 0 {
			C.cancelNotice(activeCFRef)
			activeCFRef = 0
		}
		if n == nil {
			C.darwinClosePanel()
			return nil
		}
		ctitle := C.CString(n.Title)
		defer C.free(unsafe.Pointer(ctitle))
		cmsg := C.CString(n.Message)
		defer C.free(unsafe.Pointer(cmsg))
		excl := C.int(0)
		if excludeFromCapture {
			excl = 1
		}
		C.darwinSetPanel(ctitle, cmsg, excl)
		return nil
	}

	// Fall back to CoreFoundation CFUserNotification when no AppKit main loop
	// is running (for example in a standalone CLI or background daemon).
	if activeCFRef != 0 {
		C.cancelNotice(activeCFRef)
		activeCFRef = 0
	}
	if n == nil {
		return nil
	}
	ctitle := C.CString(n.Title)
	defer C.free(unsafe.Pointer(ctitle))
	cmsg := C.CString(n.Message)
	defer C.free(unsafe.Pointer(cmsg))

	timeoutSec := n.Timeout.Seconds()
	var cerr C.SInt32
	ref := C.createNotice(ctitle, cmsg, C.double(timeoutSec), &cerr)
	if ref == 0 {
		return fmt.Errorf("CFUserNotificationCreate failed: %d", int32(cerr))
	}
	activeCFRef = ref
	go C.finishNotice(ref, C.double(timeoutSec))
	return nil
}

// RunMain runs AppKit's NSApplication event loop on the calling OS thread
// (which must be the program's main thread) while running fn in a separate
// goroutine. It returns after fn returns and the AppKit loop stops.
//
// Calling RunMain from main lets macOS CLI binaries and helper processes
// display Observe's persistent, click-through, capture-excluded NSPanel
// instead of falling back to CFUserNotification. Processes that already run
// NSApplication (such as GUI .app bundles) should not call RunMain.
func RunMain(fn func()) {
	runtime.LockOSThread()
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(5 * time.Second)
		for !darwinHasAppLoop() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		defer darwinStopAppLoop()
		fn()
	}()
	darwinRunAppLoop()
	<-done
}

func darwinHasAppLoop() bool   { return C.darwinHasAppLoop() != 0 }
func darwinPanelVisible() bool { return C.darwinPanelVisible() != 0 }
func darwinRunAppLoop()        { C.darwinRunAppLoop() }
func darwinStopAppLoop()       { C.darwinStopAppLoop() }
