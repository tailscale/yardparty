// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package notify

//go:generate go run golang.org/x/sys/windows/mkwinsyscall -output zsyscall_windows.go mksyscall.go

//sys createFontIndirect(lf *logFontW) (font uintptr) = gdi32.CreateFontIndirectW
//sys createPen(style int32, width int32, color uint32) (pen uintptr) = gdi32.CreatePen
//sys createRoundRectRgn(x1 int32, y1 int32, x2 int32, y2 int32, w int32, h int32) (rgn uintptr) = gdi32.CreateRoundRectRgn
//sys createSolidBrush(color uint32) (brush uintptr) = gdi32.CreateSolidBrush
//sys deleteObject(obj uintptr) (ok bool) = gdi32.DeleteObject
//sys ellipse(hdc uintptr, left int32, top int32, right int32, bottom int32) (ok bool) = gdi32.Ellipse
//sys getDeviceCaps(hdc uintptr, index int32) (n int32) = gdi32.GetDeviceCaps
//sys rectangle(hdc uintptr, left int32, top int32, right int32, bottom int32) (ok bool) = gdi32.Rectangle
//sys roundRect(hdc uintptr, left int32, top int32, right int32, bottom int32, width int32, height int32) (ok bool) = gdi32.RoundRect
//sys selectObject(hdc uintptr, obj uintptr) (prev uintptr) = gdi32.SelectObject
//sys setBkMode(hdc uintptr, mode int32) (prev int32) = gdi32.SetBkMode
//sys setTextColor(hdc uintptr, color uint32) (prev uint32) = gdi32.SetTextColor

//sys getModuleHandle(name *uint16) (h uintptr) = kernel32.GetModuleHandleW

//sys beginPaint(hwnd uintptr, ps *paintStruct) (hdc uintptr) = user32.BeginPaint
//sys closeDesktop(h uintptr) (ok bool) = user32.CloseDesktop
//sys createWindowEx(exStyle uint32, className *uint16, windowName *uint16, style uint32, x int32, y int32, w int32, h int32, parent uintptr, menu uintptr, instance uintptr, param uintptr) (hwnd uintptr, err error) = user32.CreateWindowExW
//sys defWindowProc(hwnd uintptr, msg uint32, wParam uintptr, lParam uintptr) (ret uintptr) = user32.DefWindowProcW
//sys destroyWindow(hwnd uintptr) (ok bool) = user32.DestroyWindow
//sys dispatchMessage(msg *msgT) (ret uintptr) = user32.DispatchMessageW
//sys drawText(hdc uintptr, text *uint16, count int32, rc *rect, format uint32) (height int32) = user32.DrawTextW
//sys endPaint(hwnd uintptr, ps *paintStruct) (ok bool) = user32.EndPaint
//sys getClientRect(hwnd uintptr, rc *rect) (ok bool) = user32.GetClientRect
//sys getDC(hwnd uintptr) (hdc uintptr) = user32.GetDC
//sys getMessage(msg *msgT, hwnd uintptr, filterMin uint32, filterMax uint32) (ret int32) = user32.GetMessageW
//sys getSystemMetrics(index int32) (n int32) = user32.GetSystemMetrics
//sys getThreadDesktop(tid uint32) (h uintptr) = user32.GetThreadDesktop
//sys getUserObjectInformation(h uintptr, index int32, info *uint16, size uint32, needed *uint32) (ok bool) = user32.GetUserObjectInformationW
//sys invalidateRect(hwnd uintptr, rc *rect, erase bool) (ok bool) = user32.InvalidateRect
//sys openInputDesktop(flags uint32, inherit bool, access uint32) (h uintptr) = user32.OpenInputDesktop
//sys postMessage(hwnd uintptr, msg uint32, wParam uintptr, lParam uintptr) (ok bool) = user32.PostMessageW
//sys postQuitMessage(exitCode int32) = user32.PostQuitMessage
//sys registerClassEx(wc *wndClassExW) (atom uint16, err error) = user32.RegisterClassExW
//sys releaseDC(hwnd uintptr, hdc uintptr) (ret int32) = user32.ReleaseDC
//sys setLayeredWindowAttributes(hwnd uintptr, key uint32, alpha byte, flags uint32) (ok bool) = user32.SetLayeredWindowAttributes
//sys setThreadDesktop(h uintptr) (ok bool) = user32.SetThreadDesktop
//sys setTimer(hwnd uintptr, id uintptr, elapseMS uint32, fn uintptr) (ret uintptr) = user32.SetTimer
//sys setWindowDisplayAffinity(hwnd uintptr, affinity uint32) (err error) = user32.SetWindowDisplayAffinity
//sys setWindowPos(hwnd uintptr, after uintptr, x int32, y int32, w int32, h int32, flags uint32) (ok bool) = user32.SetWindowPos
//sys setWindowRgn(hwnd uintptr, rgn uintptr, redraw bool) (ret int32) = user32.SetWindowRgn
//sys showWindow(hwnd uintptr, cmdShow int32) (wasVisible bool) = user32.ShowWindow
//sys translateMessage(msg *msgT) (ok bool) = user32.TranslateMessage
//sys updateWindow(hwnd uintptr) (ok bool) = user32.UpdateWindow
