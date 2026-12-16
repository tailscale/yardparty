// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"errors"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestStructSizes checks that Go struct definitions match the Win32 ABI
// on both 32-bit and 64-bit Windows.
func TestStructSizes(t *testing.T) {
	is32 := unsafe.Sizeof(uintptr(0)) == 4
	pickSize := func(want64, want32 uintptr) uintptr {
		if is32 {
			return want32
		}
		return want64
	}
	checkSize := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("%s is %d bytes, want %d", name, got, want)
		}
	}
	checkOffset := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("offsetof(%s) is %d, want %d", name, got, want)
		}
	}

	checkSize("BITMAPINFOHEADER", unsafe.Sizeof(bitmapInfoHeader{}), 40)
	checkSize("D3D11_TEXTURE2D_DESC", unsafe.Sizeof(texture2DDesc{}), 44)
	// WAVEFORMATEX is 18 bytes in C and padded to 20 bytes in Go.
	checkSize("waveFormatEx", unsafe.Sizeof(waveFormatEx{}), 20)
	checkSize("RECT", unsafe.Sizeof(rect{}), 16)
	checkSize("DXGI_OUTDUPL_MOVE_RECT", unsafe.Sizeof(moveRect{}), 24)
	checkSize("DXGI_OUTDUPL_FRAME_INFO", unsafe.Sizeof(frameInfo{}), 48)
	checkSize("D3D11_BOX", unsafe.Sizeof(box{}), 24)
	checkSize("DEVMODEW", unsafe.Sizeof(devMode{}), 220)
	checkSize("SecPkgContext_Sizes", unsafe.Sizeof(secPkgContextSizes{}), 16)

	checkSize("INPUT", unsafe.Sizeof(input{}), pickSize(40, 28))
	checkSize("MOUSEINPUT", unsafe.Sizeof(mouseInput{}), pickSize(32, 24))
	checkSize("KEYBDINPUT", unsafe.Sizeof(keybdInput{}), pickSize(24, 16))
	checkSize("CURSORINFO", unsafe.Sizeof(cursorInfo{}), pickSize(24, 20))
	checkSize("ICONINFO", unsafe.Sizeof(iconInfo{}), pickSize(32, 20))
	checkSize("BITMAP", unsafe.Sizeof(bitmapT{}), pickSize(32, 24))
	checkSize("MSG", unsafe.Sizeof(msgT{}), pickSize(48, 32))
	checkSize("D3D11_MAPPED_SUBRESOURCE", unsafe.Sizeof(mappedSubresource{}), pickSize(16, 12))
	checkSize("SecHandle", unsafe.Sizeof(secHandle{}), pickSize(16, 8))
	checkSize("SecBuffer", unsafe.Sizeof(secBuffer{}), pickSize(16, 12))
	checkSize("SecBufferDesc", unsafe.Sizeof(secBufferDesc{}), pickSize(16, 12))

	checkOffset("INPUT.mi", unsafe.Offsetof(input{}.mi), pickSize(8, 4))
	checkOffset("ICONINFO.Mask", unsafe.Offsetof(iconInfo{}.Mask), pickSize(16, 12))
	checkOffset("BITMAP.Bits", unsafe.Offsetof(bitmapT{}.Bits), pickSize(24, 20))
	checkOffset("MSG.wParam", unsafe.Offsetof(msgT{}.wParam), pickSize(16, 8))
	checkOffset("MSG.pt", unsafe.Offsetof(msgT{}.pt), pickSize(36, 20))
	checkOffset("DXGI_OUTDUPL_FRAME_INFO.TotalMetadataSize", unsafe.Offsetof(frameInfo{}.TotalMetadataSize), 40)
	checkOffset("DEVMODEW.Size", unsafe.Offsetof(devMode{}.Size), 68)
	checkOffset("DEVMODEW.PelsWidth", unsafe.Offsetof(devMode{}.PelsWidth), 172)
	checkOffset("SecBuffer.data", unsafe.Offsetof(secBuffer{}.data), 8)
}

// TestAudioClientInitializeABI verifies that audioClientInitialize lowers
// 64-bit REFERENCE_TIME parameters according to the platform COM ABI on
// both 32-bit x86 (stdcall split into low/high words) and 64-bit Windows.
func TestAudioClientInitializeABI(t *testing.T) {
	const (
		wantShareMode   = uint32(audclntSharemodeShared)
		wantStreamFlags = uint32(audclntStreamflagsLoopbk)
		wantDur         = int64(0x1122334455667788)
		wantPer         = int64(0x0102030405060708)
		wantFormat      = uintptr(0x12345678)
		wantSessionGUID = uintptr(0x23456789)
		wantHR          = uintptr(0x00000001)
	)
	var (
		called         bool
		gotThis        uintptr
		gotShareMode   uint32
		gotStreamFlags uint32
		gotDur         int64
		gotPer         int64
		gotFormat      uintptr
		gotSessionGUID uintptr
	)
	var cb uintptr
	if unsafe.Sizeof(uintptr(0)) == 4 {
		cb = syscall.NewCallback(func(this, shareMode, streamFlags, durLo, durHi, perLo, perHi, format, sessionGUID uintptr) uintptr {
			called = true
			gotThis = this
			gotShareMode = uint32(shareMode)
			gotStreamFlags = uint32(streamFlags)
			gotDur = int64(uint64(uint32(durLo)) | uint64(uint32(durHi))<<32)
			gotPer = int64(uint64(uint32(perLo)) | uint64(uint32(perHi))<<32)
			gotFormat = format
			gotSessionGUID = sessionGUID
			return wantHR
		})
	} else {
		cb = syscall.NewCallback(func(this, shareMode, streamFlags, dur, per, format, sessionGUID uintptr) uintptr {
			called = true
			gotThis = this
			gotShareMode = uint32(shareMode)
			gotStreamFlags = uint32(streamFlags)
			gotDur = int64(dur)
			gotPer = int64(per)
			gotFormat = format
			gotSessionGUID = sessionGUID
			return wantHR
		})
	}

	// Allocate the fake COM object and vtable in Win32 memory so sysPtr
	// passes -race checkptr verification just like real COM objects.
	const vtblLen = vtClientInitialize + 1
	const slots = 1 + vtblLen
	mem, err := globalAlloc(0, slots*unsafe.Sizeof(uintptr(0)))
	if err != nil {
		t.Fatalf("GlobalAlloc: %v", err)
	}
	defer globalFree(mem)

	words := unsafe.Slice((*uintptr)(globalPtr(mem)), slots)
	vtblAddr := mem + unsafe.Sizeof(uintptr(0))
	words[0] = vtblAddr
	words[1+vtClientInitialize] = cb

	gotHR := com(mem).audioClientInitialize(wantShareMode, wantStreamFlags, wantDur, wantPer, wantFormat, wantSessionGUID)
	if !called {
		t.Fatal("callback was not invoked")
	}
	if gotHR != uint32(wantHR) {
		t.Errorf("hr = %#x, want %#x", gotHR, wantHR)
	}
	if gotThis != mem {
		t.Errorf("this = %#x, want %#x", gotThis, mem)
	}
	if gotShareMode != wantShareMode {
		t.Errorf("shareMode = %#x, want %#x", gotShareMode, wantShareMode)
	}
	if gotStreamFlags != wantStreamFlags {
		t.Errorf("streamFlags = %#x, want %#x", gotStreamFlags, wantStreamFlags)
	}
	if gotDur != wantDur {
		t.Errorf("bufferDuration = %#x, want %#x", gotDur, wantDur)
	}
	if gotPer != wantPer {
		t.Errorf("periodicity = %#x, want %#x", gotPer, wantPer)
	}
	if gotFormat != wantFormat {
		t.Errorf("format = %#x, want %#x", gotFormat, wantFormat)
	}
	if gotSessionGUID != wantSessionGUID {
		t.Errorf("sessionGUID = %#x, want %#x", gotSessionGUID, wantSessionGUID)
	}
}

func TestSSPI(t *testing.T) {
	sc, err := (SSPI{}).NewContext()
	if err != nil {
		t.Fatalf("SSPI.NewContext: %v", err)
	}
	if err := sc.Close(); err != nil {
		t.Fatalf("SSPI.Close: %v", err)
	}
}

func TestEnumDisplaySettings(t *testing.T) {
	dm, ok := enumMode(enumCurrentSettings)
	if !ok {
		t.Fatal("enumMode(ENUM_CURRENT_SETTINGS) failed")
	}
	if dm.PelsWidth == 0 || dm.PelsHeight == 0 {
		t.Fatalf("unexpected current display mode: %dx%d", dm.PelsWidth, dm.PelsHeight)
	}
	t.Logf("current display mode: %dx%d %dbpp %dHz", dm.PelsWidth, dm.PelsHeight, dm.BitsPerPel, dm.DisplayFrequency)
}

func TestWASAPILoopbackInit(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	coInitializeEx(0, coinitMultithreaded)
	defer coUninitialize()

	var enum com
	if hr := coCreateInstance(&clsidMMDeviceEnumerator, 0, clsctxAll, &iidIMMDeviceEnumerator, &enum); hr != 0 {
		t.Fatalf("CoCreateInstance(MMDeviceEnumerator): %#x", hr)
	}
	defer enum.release()

	var dev com
	if hr := enum.call(vtEnumGetDefaultAudioEndpoint, eRender, eConsole, uintptr(unsafe.Pointer(&dev))); hr != 0 {
		const (
			eNotFound                 = 0x80070490
			audclntEServiceNotRunning = 0x8889001d
		)
		if hr == eNotFound || hr == audclntEServiceNotRunning {
			t.Skipf("no default audio render device available (%#x)", hr)
		}
		t.Fatalf("GetDefaultAudioEndpoint: %#x", hr)
	}
	defer dev.release()

	var client com
	if hr := dev.call(vtDeviceActivate, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&client))); hr != 0 {
		t.Fatalf("Activate(IAudioClient): %#x", hr)
	}
	defer client.release()

	var pwfx uintptr
	if hr := client.call(vtClientGetMixFormat, uintptr(unsafe.Pointer(&pwfx))); hr != 0 {
		t.Fatalf("GetMixFormat: %#x", hr)
	}
	defer coTaskMemFree(pwfx)

	const bufferDuration = 2000000 // 200ms in 100ns units
	if hr := client.audioClientInitialize(audclntSharemodeShared, audclntStreamflagsLoopbk, bufferDuration, 0, pwfx, 0); hr != 0 {
		t.Fatalf("IAudioClient.Initialize: %#x", hr)
	}
}

func TestGDICapture(t *testing.T) {
	prev := UseGDI
	UseGDI = true
	t.Cleanup(func() { UseGDI = prev })

	d, err := New()
	if err != nil {
		t.Fatalf("New (GDI): %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture (GDI): %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	for i := 3; i < len(f.Pix); i += 4 {
		if f.Pix[i] != 0xFF {
			t.Fatalf("pixel alpha at byte %d = %#x, want 0xFF", i, f.Pix[i])
		}
	}
	t.Logf("GDI captured %dx%d frame", f.Width, f.Height)

	if st, err := d.Pointer(); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Logf("Pointer returned access denied in non-interactive session: %v", err)
		} else {
			t.Fatalf("Pointer: %v", err)
		}
	} else if st.Shape != nil {
		t.Logf("cursor %dx%d hot=(%d,%d) at (%d,%d)",
			st.Shape.Width, st.Shape.Height, st.Shape.HotX, st.Shape.HotY, st.X, st.Y)
	}
}

func TestDefaultCapture(t *testing.T) {
	prev := UseGDI
	UseGDI = false
	t.Cleanup(func() { UseGDI = prev })

	d, err := New()
	if err != nil {
		t.Fatalf("New (default): %v", err)
	}
	defer d.Close()

	f, err := d.Capture()
	if err != nil {
		t.Fatalf("Capture (default): %v", err)
	}
	if f.Width <= 0 || f.Height <= 0 || f.Stride != f.Width*4 || len(f.Pix) != f.Width*f.Height*4 {
		t.Fatalf("unexpected frame geometry: %dx%d stride=%d pix=%d", f.Width, f.Height, f.Stride, len(f.Pix))
	}
	t.Logf("default capture returned %dx%d frame (dirtyValid=%v)", f.Width, f.Height, f.DirtyValid)
}

func TestClipboard(t *testing.T) {
	var d Desktop
	const want = "yardparty Windows clipboard 世界"
	seq, err := d.SetClipboardText(want)
	if err != nil {
		t.Fatalf("SetClipboardText: %v", err)
	}
	if got := d.ClipboardSequence(); got != seq {
		t.Errorf("ClipboardSequence = %d, want %d", got, seq)
	}
	got, ok := d.ClipboardText()
	if !ok || got != want {
		t.Fatalf("ClipboardText = (%q, %v), want (%q, true)", got, ok, want)
	}
}
