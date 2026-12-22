//go:build windows

package main

// One window through Windows.Graphics.Capture: the graphics card hands over the window's own
// picture, also when other windows cover it. PrintWindow (gdiWindow) makes the program draw
// itself again for every picture, which took about 38 ms at 4K: too slow for 30 a second.
// Method numbers and IDs are from the mingw-w64 headers (windows.graphics.capture*.h).

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combasedll               = windows.NewLazySystemDLL("combase.dll")
	nRoGetActivationFactory  = combasedll.NewProc("RoGetActivationFactory")
	nWindowsCreateString     = combasedll.NewProc("WindowsCreateString")
	nWindowsDeleteString     = combasedll.NewProc("WindowsDeleteString")
	nCreateD3DDeviceFromDXGI = d3d11dll.NewProc("CreateDirect3D11DeviceFromDXGIDevice")

	gIID_IDXGIDevice        = mustGUID("54ec77fa-1377-44e6-8c32-88fd5f44c84c")
	gIID_ID3D10Multithread  = mustGUID("9b7e4e00-342c-4106-a19f-4f2704f689f0")
	gIID_CaptureItem        = mustGUID("79c3f95b-31f7-4ec2-a464-632ef5d30760")
	gIID_CaptureItemInterop = mustGUID("3628e81b-3cac-4c60-b7f4-23ce0e0c3356")
	gIID_FramePoolStatics2  = mustGUID("589b103f-6bbc-5df5-a991-02e28b3b66d5")
	gIID_CaptureSession3    = mustGUID("f2cdd966-22ae-5ea1-9596-3a289344c3be")
	gIID_DxgiAccess         = mustGUID("a9b3d012-3df2-4ee3-b8d1-8695f457d3c1")
	gIID_IClosable          = mustGUID("30d5a829-7fa4-4026-83bb-d75bae4ea99e")
)

const (
	interopCreateForWindow = 3
	itemGetSize            = 7
	poolCreateFreeThreaded = 6
	poolRecreate           = 6
	poolTryGetNextFrame    = 7
	poolCreateSession      = 10
	sessionStart           = 6
	session3PutBorder      = 7
	frameGetSurface        = 6
	frameGetContentSize    = 8
	accessGetInterface     = 3
	closableClose          = 6
	textureGetDesc         = 10
	mtSetProtected         = 5

	formatBGRA = 87
	wgcBuffers = 2
)

type sizeInt32 struct{ w, h int32 }

// A SizeInt32 is 8 bytes, so Windows' x64 calls take it by value in one register or slot.
func (s sizeInt32) arg() uintptr { return uintptr(uint32(s.w)) | uintptr(uint32(s.h))<<32 }

type wgcWindow struct {
	hwnd                uintptr
	device, ctx, winrt  uintptr
	item, pool, session uintptr
	size                sizeInt32 // what the pool's pictures are made for
	staging             uintptr
	stagingW, stagingH  uint32
	mapped              bool
	last                frameSrc
	small               bool // minimized: Windows has no new pictures of it
}

func comQuery(obj uintptr, iid *windows.GUID) (uintptr, error) {
	var out uintptr
	if hr := comCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); failed(hr) {
		return 0, hrError{"QueryInterface", hr}
	}
	return out, nil
}

func roFactory(class string, iid *windows.GUID) (uintptr, error) {
	u, err := windows.UTF16FromString(class)
	if err != nil {
		return 0, err
	}
	var hs, out uintptr
	if hr, _, _ := nWindowsCreateString.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&hs))); failed(hr) {
		return 0, hrError{"WindowsCreateString", hr}
	}
	defer nWindowsDeleteString.Call(hs)
	if hr, _, _ := nRoGetActivationFactory.Call(hs, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); failed(hr) {
		return 0, hrError{class, hr}
	}
	return out, nil
}

func roClose(obj uintptr) {
	if obj == 0 {
		return
	}
	if c, err := comQuery(obj, gIID_IClosable); err == nil {
		comCall(c, closableClose)
		comRelease(c)
	}
	comRelease(obj)
}

func newWGCWindow(hwnd uintptr) (w *wgcWindow, err error) {
	for _, p := range []*windows.LazyProc{nRoGetActivationFactory, nWindowsCreateString, nWindowsDeleteString, nCreateD3DDeviceFromDXGI} {
		if e := p.Find(); e != nil { // an older Windows
			return nil, e
		}
	}
	w = &wgcWindow{hwnd: hwnd}
	defer func() {
		if err != nil {
			w.close()
			w = nil
		}
	}()
	var level uint32
	hr, _, _ := nD3D11CreateDevice.Call(0, 1, 0, 0x20, 0, 0, 7, // the default graphics card, BGRA support, SDK 7
		uintptr(unsafe.Pointer(&w.device)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&w.ctx)))
	if failed(hr) {
		return w, hrError{"D3D11CreateDevice", hr}
	}
	if mt, e := comQuery(w.device, gIID_ID3D10Multithread); e == nil { // Windows' own threads use the device too
		comCall(mt, mtSetProtected, 1)
		comRelease(mt)
	}
	dx, err := comQuery(w.device, gIID_IDXGIDevice)
	if err != nil {
		return w, err
	}
	hr, _, _ = nCreateD3DDeviceFromDXGI.Call(dx, uintptr(unsafe.Pointer(&w.winrt)))
	comRelease(dx)
	if failed(hr) {
		return w, hrError{"CreateDirect3D11DeviceFromDXGIDevice", hr}
	}
	interop, err := roFactory("Windows.Graphics.Capture.GraphicsCaptureItem", gIID_CaptureItemInterop)
	if err != nil {
		return w, err
	}
	hr = comCall(interop, interopCreateForWindow, hwnd, uintptr(unsafe.Pointer(gIID_CaptureItem)), uintptr(unsafe.Pointer(&w.item)))
	comRelease(interop)
	if failed(hr) {
		return w, hrError{"CreateForWindow", hr}
	}
	if hr = comCall(w.item, itemGetSize, uintptr(unsafe.Pointer(&w.size))); failed(hr) {
		return w, hrError{"window size", hr}
	}
	if w.size.w <= 0 || w.size.h <= 0 {
		return w, errors.New("the window has no size")
	}
	statics, err := roFactory("Windows.Graphics.Capture.Direct3D11CaptureFramePool", gIID_FramePoolStatics2)
	if err != nil {
		return w, err
	}
	hr = comCall(statics, poolCreateFreeThreaded, w.winrt, formatBGRA, wgcBuffers, w.size.arg(), uintptr(unsafe.Pointer(&w.pool)))
	comRelease(statics)
	if failed(hr) {
		return w, hrError{"CreateFreeThreaded", hr}
	}
	if hr = comCall(w.pool, poolCreateSession, w.item, uintptr(unsafe.Pointer(&w.session))); failed(hr) {
		return w, hrError{"CreateCaptureSession", hr}
	}
	if s3, e := comQuery(w.session, gIID_CaptureSession3); e == nil { // no yellow frame around the window (Windows 11)
		comCall(s3, session3PutBorder, 0)
		comRelease(s3)
	}
	if hr = comCall(w.session, sessionStart); failed(hr) {
		return w, hrError{"StartCapture", hr}
	}
	for end := time.Now().Add(time.Second); ; time.Sleep(5 * time.Millisecond) { // the first picture
		if _, err = w.next(); err != nil {
			return w, err
		}
		if w.last.rows != nil {
			return w, nil
		}
		if time.Now().After(end) {
			return w, errors.New("no picture from the window")
		}
	}
}

func (w *wgcWindow) kind() string { return "graphics card window" }
func (w *wgcWindow) frozen() bool { return w.small }

func (w *wgcWindow) grab() (frameSrc, error) {
	f, err := w.next()
	if err != nil && err != errWindowGone {
		log.Printf("graphics card window capture: %v", err)
		return f, errDDALost // rec.go then switches to the slower way
	}
	return f, err
}

func (w *wgcWindow) next() (frameSrc, error) {
	if r, _, _ := nIsWindow.Call(w.hwnd); r == 0 {
		return w.last, errWindowGone
	}
	m, _, _ := pIsIconic.Call(w.hwnd)
	w.small = m != 0
	var frame uintptr
	for { // only the newest one matters
		var f uintptr
		if hr := comCall(w.pool, poolTryGetNextFrame, uintptr(unsafe.Pointer(&f))); failed(hr) {
			roClose(frame)
			return w.last, hrError{"TryGetNextFrame", hr}
		}
		if f == 0 {
			break
		}
		roClose(frame)
		frame = f
	}
	if frame != 0 {
		size, err := w.take(frame)
		roClose(frame)
		if err != nil {
			return w.last, err
		}
		if size != w.size && size.w > 0 && size.h > 0 { // resized: ask for pictures of the new size
			if hr := comCall(w.pool, poolRecreate, w.winrt, formatBGRA, wgcBuffers, size.arg()); failed(hr) {
				return w.last, hrError{"Recreate", hr}
			}
			w.size = size
		}
	}
	if !w.small {
		_, fr := visibleRect(w.hwnd)
		w.last.ox, w.last.oy = fr.left, fr.top
	}
	return w.last, nil
}

// take copies a picture to where the processor can read it.
func (w *wgcWindow) take(frame uintptr) (size sizeInt32, err error) {
	if hr := comCall(frame, frameGetContentSize, uintptr(unsafe.Pointer(&size))); failed(hr) {
		return size, hrError{"ContentSize", hr}
	}
	var surface, tex uintptr
	if hr := comCall(frame, frameGetSurface, uintptr(unsafe.Pointer(&surface))); failed(hr) {
		return size, hrError{"Surface", hr}
	}
	defer comRelease(surface)
	access, err := comQuery(surface, gIID_DxgiAccess)
	if err != nil {
		return size, err
	}
	hr := comCall(access, accessGetInterface, uintptr(unsafe.Pointer(gIID_ID3D11Texture2D)), uintptr(unsafe.Pointer(&tex)))
	comRelease(access)
	if failed(hr) {
		return size, hrError{"frame texture", hr}
	}
	defer comRelease(tex)
	var td texture2DDesc
	comCall(tex, textureGetDesc, uintptr(unsafe.Pointer(&td)))
	cw, ch := min(int(size.w), int(td.width)), min(int(size.h), int(td.height))
	if cw <= 0 || ch <= 0 {
		return size, nil
	}
	if w.mapped {
		comCall(w.ctx, ctxUnmap, w.staging, 0)
		w.mapped = false
		w.last.rows = nil
	}
	if w.staging == 0 || w.stagingW != td.width || w.stagingH != td.height {
		if w.staging != 0 {
			comRelease(w.staging)
			w.staging = 0
		}
		sd := texture2DDesc{width: td.width, height: td.height, mips: 1, arraySize: 1, format: formatBGRA,
			sampleCount: 1, usage: 3, cpuAccess: 0x20000} // STAGING, CPU read
		if hr := comCall(w.device, devCreateTexture2D, uintptr(unsafe.Pointer(&sd)), 0, uintptr(unsafe.Pointer(&w.staging))); failed(hr) {
			return size, hrError{"CreateTexture2D", hr}
		}
		w.stagingW, w.stagingH = td.width, td.height
	}
	comCall(w.ctx, ctxCopyResource, w.staging, tex)
	var m mappedSubresource
	if hr := comCall(w.ctx, ctxMap, w.staging, 0, 1, 0, uintptr(unsafe.Pointer(&m))); failed(hr) { // MAP_READ
		return size, hrError{"Map", hr}
	}
	w.mapped = true
	rows := make([][]byte, ch)
	for y := range rows {
		rows[y] = unsafe.Slice((*byte)(unsafe.Add(m.data, y*int(m.rowPitch))), cw*4)
	}
	w.last = frameSrc{rows: rows, w: cw, h: ch, ox: w.last.ox, oy: w.last.oy}
	return size, nil
}

func (w *wgcWindow) close() {
	roClose(w.session)
	roClose(w.pool)
	if w.mapped {
		comCall(w.ctx, ctxUnmap, w.staging, 0)
	}
	for _, p := range []uintptr{w.staging, w.item, w.winrt, w.ctx, w.device} {
		if p != 0 {
			comRelease(p)
		}
	}
	*w = wgcWindow{hwnd: w.hwnd}
}

// newWindowCapturer prefers the graphics card and falls back to PrintWindow. A note is left on
// disk during the first try: if the app dies there, the next start uses the old way.
func newWindowCapturer(hwnd uintptr) capturer {
	base, _ := os.UserCacheDir()
	note := filepath.Join(base, "ScreenRecorder", "window-capture-try.txt")
	if b, err := os.ReadFile(note); err == nil && string(b) == AppVersion {
		log.Printf("the graphics card window capture crashed last time; using the slower way")
		return newGDIWindow(hwnd, true)
	}
	_ = os.WriteFile(note, []byte(AppVersion), 0o644)
	w, err := newWGCWindow(hwnd)
	os.Remove(note)
	if err == nil {
		return w
	}
	log.Printf("graphics card window capture not available (%v); using the slower way", err)
	return newGDIWindow(hwnd, true)
}
