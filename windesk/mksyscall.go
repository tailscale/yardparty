// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package windesk

//go:generate go run golang.org/x/sys/windows/mkwinsyscall -output zsyscall_windows.go mksyscall.go

//sys logonUser(user *uint16, domain *uint16, password *uint16, logonType uint32, logonProvider uint32, token *windows.Token) (err error) = advapi32.LogonUserW

//sys d3d11CreateDevice(adapter uintptr, driverType uint32, software uintptr, flags uint32, featureLevels uintptr, numLevels uint32, sdkVersion uint32, device *com, featureLevel *uint32, context *com) (hr uint32) = d3d11.D3D11CreateDevice

//sys bitBlt(dst uintptr, x int32, y int32, cx int32, cy int32, src uintptr, x1 int32, y1 int32, rop uint32) (err error) = gdi32.BitBlt
//sys createCompatibleDC(hdc uintptr) (memDC uintptr) = gdi32.CreateCompatibleDC
//sys createDIBSection(hdc uintptr, bi *bitmapInfo, usage uint32, bits *unsafe.Pointer, section uintptr, offset uint32) (bmp uintptr) = gdi32.CreateDIBSection
//sys deleteDC(hdc uintptr) (ok bool) = gdi32.DeleteDC
//sys deleteObject(obj uintptr) (ok bool) = gdi32.DeleteObject
//sys gdiFlush() (ok bool) = gdi32.GdiFlush
//sys getDIBits(hdc uintptr, hbm uintptr, start uint32, cLines uint32, bits *byte, bi *bitmapInfo, usage uint32) (n int32) = gdi32.GetDIBits
//sys getObjectBitmap(h uintptr, size int32, out *bitmapT) (n int32) = gdi32.GetObjectW
//sys selectObject(hdc uintptr, obj uintptr) (prev uintptr) = gdi32.SelectObject

//sys globalAlloc(flags uint32, size uintptr) (h uintptr, err error) = kernel32.GlobalAlloc
//sys globalFree(h uintptr) (ret uintptr) = kernel32.GlobalFree
//sys globalLock(h uintptr) (ptr uintptr) = kernel32.GlobalLock
//sys globalSize(h uintptr) (size uintptr) = kernel32.GlobalSize
//sys globalUnlock(h uintptr) (ok bool) = kernel32.GlobalUnlock

//sys coCreateInstance(clsid *windows.GUID, unkOuter uintptr, clsCtx uint32, riid *windows.GUID, out *com) (hr uint32) = ole32.CoCreateInstance
//sys coInitializeEx(reserved uintptr, coInit uint32) (hr uint32) = ole32.CoInitializeEx
//sys coTaskMemFree(pv uintptr) = ole32.CoTaskMemFree
//sys coUninitialize() = ole32.CoUninitialize

//sys acceptSecurityContext(cred *secHandle, ctxIn *secHandle, inDesc *secBufferDesc, ctxReq uint32, targetDataRep uint32, ctxOut *secHandle, outDesc *secBufferDesc, ctxAttr *uint32, expiry *int64) (status uint32) = secur32.AcceptSecurityContext
//sys acquireCredentialsHandle(principal *uint16, pkg *uint16, credUse uint32, logonID uintptr, authData uintptr, getKeyFn uintptr, getKeyArg uintptr, cred *secHandle, expiry *int64) (status uint32) = secur32.AcquireCredentialsHandleW
//sys decryptMessage(ctx *secHandle, msg *secBufferDesc, seqNo uint32, qop *uint32) (status uint32) = secur32.DecryptMessage
//sys deleteSecurityContext(ctx *secHandle) (status uint32) = secur32.DeleteSecurityContext
//sys encryptMessage(ctx *secHandle, qop uint32, msg *secBufferDesc, seqNo uint32) (status uint32) = secur32.EncryptMessage
//sys freeContextBuffer(buf *byte) (status uint32) = secur32.FreeContextBuffer
//sys freeCredentialsHandle(cred *secHandle) (status uint32) = secur32.FreeCredentialsHandle
//sys queryContextAttributesSizes(ctx *secHandle, attr uint32, out *secPkgContextSizes) (status uint32) = secur32.QueryContextAttributesW
//sys querySecurityContextToken(ctx *secHandle, token *windows.Token) (status uint32) = secur32.QuerySecurityContextToken

//sys changeDisplaySettings(dm *devMode, flags uint32) (ret int32) = user32.ChangeDisplaySettingsW
//sys closeClipboard() (ok bool) = user32.CloseClipboard
//sys closeDesktop(h uintptr) (ok bool) = user32.CloseDesktop
//sys createWindowEx(exStyle uint32, className *uint16, windowName *uint16, style uint32, x int32, y int32, w int32, h int32, parent uintptr, menu uintptr, instance uintptr, param uintptr) (hwnd uintptr, err error) = user32.CreateWindowExW
//sys dispatchMessage(msg *msgT) (ret uintptr) = user32.DispatchMessageW
//sys drawIconEx(hdc uintptr, x int32, y int32, icon uintptr, cx int32, cy int32, step uint32, brush uintptr, flags uint32) (ok bool) = user32.DrawIconEx
//sys emptyClipboard() (ok bool) = user32.EmptyClipboard
//sys enumDisplaySettings(deviceName *uint16, modeNum uint32, dm *devMode) (ok bool) = user32.EnumDisplaySettingsW
//sys getClipboardData(format uint32) (h uintptr) = user32.GetClipboardData
//sys getClipboardSequenceNumber() (seq uint32) = user32.GetClipboardSequenceNumber
//sys getCursorInfo(ci *cursorInfo) (err error) = user32.GetCursorInfo
//sys getDC(hwnd uintptr) (hdc uintptr) = user32.GetDC
//sys getIconInfo(icon uintptr, ii *iconInfo) (ok bool) = user32.GetIconInfo
//sys getKeyState(vk int32) (state int16) = user32.GetKeyState
//sys getSystemMetrics(index int32) (n int32) = user32.GetSystemMetrics
//sys getThreadDesktop(tid uint32) (h uintptr) = user32.GetThreadDesktop
//sys getUserObjectInformation(h uintptr, index int32, info *uint16, size uint32, needed *uint32) (ok bool) = user32.GetUserObjectInformationW
//sys isClipboardFormatAvailable(format uint32) (ok bool) = user32.IsClipboardFormatAvailable
//sys msgWaitForMultipleObjects(count uint32, handles *windows.Handle, waitAll bool, ms uint32, wakeMask uint32) (ret uint32) = user32.MsgWaitForMultipleObjects
//sys openClipboard(hwnd uintptr) (err error) = user32.OpenClipboard
//sys openInputDesktop(flags uint32, inherit bool, access uint32) (h uintptr) = user32.OpenInputDesktop
//sys peekMessage(msg *msgT, hwnd uintptr, filterMin uint32, filterMax uint32, removeMsg uint32) (ok bool) = user32.PeekMessageW
//sys releaseDC(hwnd uintptr, hdc uintptr) (ret int32) = user32.ReleaseDC
//sys sendInput(n uint32, inputs *input, size int32) (sent uint32, err error) = user32.SendInput
//sys setClipboardData(format uint32, mem uintptr) (h uintptr, err error) = user32.SetClipboardData
//sys setProcessDpiAwarenessContext(ctx uintptr) (ok bool) = user32.SetProcessDpiAwarenessContext
//sys setThreadDesktop(h uintptr) (ok bool) = user32.SetThreadDesktop
//sys translateMessage(msg *msgT) (ok bool) = user32.TranslateMessage
