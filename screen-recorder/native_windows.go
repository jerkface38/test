//go:build windows

package main

// Native recording on Windows, with no browser in the way:
//   picture: GDI (BitBlt for a screen, PrintWindow for one window, even when it's covered)
//   sound:   WASAPI (loopback of the speakers = "computer sound", plus a microphone)
//   file:    Media Foundation's Sink Writer → H.264 + AAC in a fragmented MP4
//            (written as it goes, so a crash keeps what was recorded)
// Interface method numbers and IDs were checked against the Windows SDK headers
// (mingw-w64: mfobjects.h, mfreadwrite.h, mfapi.h, audioclient.h, mmdeviceapi.h).

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	mfplat      = windows.NewLazySystemDLL("mfplat.dll")
	mfreadwrite = windows.NewLazySystemDLL("mfreadwrite.dll")

	nMFStartup                 = mfplat.NewProc("MFStartup")
	nMFCreateAttributes        = mfplat.NewProc("MFCreateAttributes")
	nMFCreateMediaType         = mfplat.NewProc("MFCreateMediaType")
	nMFCreateSample            = mfplat.NewProc("MFCreateSample")
	nMFCreateMemoryBuffer      = mfplat.NewProc("MFCreateMemoryBuffer")
	nMFCreateSinkWriterFromURL = mfreadwrite.NewProc("MFCreateSinkWriterFromURL")

	nCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	nPropVariantClear = ole32.NewProc("PropVariantClear")

	nGetDC                 = user32.NewProc("GetDC")
	nReleaseDC             = user32.NewProc("ReleaseDC")
	nPrintWindow           = user32.NewProc("PrintWindow")
	nIsWindow              = user32.NewProc("IsWindow")
	nEnumDisplayMonitors   = user32.NewProc("EnumDisplayMonitors")
	nGetMonitorInfoW       = user32.NewProc("GetMonitorInfoW")
	nGetCursorInfo         = user32.NewProc("GetCursorInfo")
	nGetIconInfo           = user32.NewProc("GetIconInfo")
	nDrawIconEx            = user32.NewProc("DrawIconEx")
	nGetWindowTextLengthW  = user32.NewProc("GetWindowTextLengthW")
	nGetWindow             = user32.NewProc("GetWindow")
	nGetWindowLongPtrW     = user32.NewProc("GetWindowLongPtrW")
	nSendMessageTimeoutW   = user32.NewProc("SendMessageTimeoutW")
	nGetClassLongPtrW      = user32.NewProc("GetClassLongPtrW")
	nCreateCompatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	nDeleteDC              = gdi32.NewProc("DeleteDC")
	nCreateDIBSection      = gdi32.NewProc("CreateDIBSection")
	nBitBlt                = gdi32.NewProc("BitBlt")
	nStretchBlt            = gdi32.NewProc("StretchBlt")
	nSetStretchBltMode     = gdi32.NewProc("SetStretchBltMode")
	nSetBrushOrgEx         = gdi32.NewProc("SetBrushOrgEx")
	nPatBlt                = gdi32.NewProc("PatBlt")
	nGdiFlush              = gdi32.NewProc("GdiFlush")
	nDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
)

func mustGUID(s string) *windows.GUID {
	g, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic(s)
	}
	return &g
}

var (
	// Media Foundation (mfapi.h, mfreadwrite.h, mfidl.h)
	gMF_MT_MAJOR_TYPE                 = mustGUID("48eba18e-f8c9-4687-bf11-0a74c9f96a8f")
	gMF_MT_SUBTYPE                    = mustGUID("f7e34c9a-42e8-4714-b74b-cb29d72c35e5")
	gMF_MT_AVG_BITRATE                = mustGUID("20332624-fb0d-4d9e-bd0d-cbf6786c102e")
	gMF_MT_INTERLACE_MODE             = mustGUID("e2724bb8-e676-4806-b4b2-a8d6efb44ccd")
	gMF_MT_FRAME_SIZE                 = mustGUID("1652c33d-d6b2-4012-b834-72030849a37d")
	gMF_MT_FRAME_RATE                 = mustGUID("c459a2e8-3d2c-4e44-b132-fee5156c7bb0")
	gMF_MT_PIXEL_ASPECT_RATIO         = mustGUID("c6376a1e-8d0a-4027-be45-6d9a0ad39bb6")
	gMF_MT_DEFAULT_STRIDE             = mustGUID("644b4e48-1e02-4516-b0eb-c01ca9d49ac6")
	gMF_MT_MPEG2_PROFILE              = mustGUID("ad76a80b-2d5c-4e0b-b375-64e520137036")
	gMF_MT_ALL_SAMPLES_INDEPENDENT    = mustGUID("c9173739-5e56-461c-b713-46fb995cb95f")
	gMF_MT_AUDIO_BITS_PER_SAMPLE      = mustGUID("f2deb57f-40fa-4764-aa33-ed4f2d1ff669")
	gMF_MT_AUDIO_SAMPLES_PER_SECOND   = mustGUID("5faeeae7-0290-4c31-9e8a-c534f68d9dba")
	gMF_MT_AUDIO_NUM_CHANNELS         = mustGUID("37e48bf5-645e-4c5b-89de-ada9e29b696a")
	gMF_MT_AUDIO_AVG_BYTES_PER_SECOND = mustGUID("1aab75c8-cfef-451c-ab95-ac034b8e1731")
	gMF_MT_AUDIO_BLOCK_ALIGNMENT      = mustGUID("322de230-9eeb-43bd-ab7a-ff412251541d")
	gMFMediaType_Video                = mustGUID("73646976-0000-0010-8000-00aa00389b71")
	gMFMediaType_Audio                = mustGUID("73647561-0000-0010-8000-00aa00389b71")
	gMFVideoFormat_H264               = mustGUID("34363248-0000-0010-8000-00aa00389b71") // FCC('H264')
	gMFVideoFormat_NV12               = mustGUID("3231564e-0000-0010-8000-00aa00389b71") // FCC('NV12')
	gMF_MT_YUV_MATRIX                 = mustGUID("3e23d450-2c75-4d25-a00e-b91670d12327")
	gMF_MT_VIDEO_NOMINAL_RANGE        = mustGUID("c21b8ee5-b956-4071-8daf-325edf5cab11")
	gMFAudioFormat_AAC                = mustGUID("00001610-0000-0010-8000-00aa00389b71") // WAVE_FORMAT_MPEG_HEAAC
	gMFAudioFormat_PCM                = mustGUID("00000001-0000-0010-8000-00aa00389b71")
	gMF_READWRITE_ENABLE_HW           = mustGUID("a634a91c-822b-41b9-a494-4de4643612b0")
	gMF_TRANSCODE_CONTAINERTYPE       = mustGUID("150ff23f-4abc-478b-ac4f-e1916fba1cca")
	gMFTranscodeContainerType_FMPEG4  = mustGUID("9ba876f1-419f-4b77-a1e0-35959d9d4004")
	gMFTranscodeContainerType_MPEG4   = mustGUID("dc6cd05d-b9d0-40ef-bd35-fa622c1ab28a")
	gMF_SINK_WRITER_DISABLE_THROTTLE  = mustGUID("08b845d8-2b74-4afe-9d53-be16d2d5ae4f")

	// WASAPI (mmdeviceapi.h, audioclient.h)
	gCLSID_MMDeviceEnumerator = mustGUID("bcde0395-e52f-467c-8e3d-c4579291692e")
	gIID_IMMDeviceEnumerator  = mustGUID("a95664d2-9614-4f35-a746-de8db63617e6")
	gIID_IAudioClient         = mustGUID("1cb9ad4c-dbfa-4c32-b178-c2f568a703b2")
	gIID_IAudioCaptureClient  = mustGUID("c8adbd64-e71e-48a0-a4de-185c395cd317")
	gKSDATAFORMAT_FLOAT       = mustGUID("00000003-0000-0010-8000-00aa00389b71")
	gPKEY_FriendlyName        = mustGUID("a45c254e-df1c-4efd-8020-67d146a850e0") // pid 14
)

// Interface method numbers (from the headers; 0-2 are IUnknown).
const (
	attrSetUINT32 = 21
	attrSetUINT64 = 22
	attrSetGUID   = 24

	sampleSetSampleTime     = 36
	sampleSetSampleDuration = 38
	sampleAddBuffer         = 42

	bufLock             = 3
	bufUnlock           = 4
	bufSetCurrentLength = 6

	swAddStream         = 3
	swSetInputMediaType = 4
	swBeginWriting      = 5
	swWriteSample       = 6
	swFinalize          = 11

	enumEnumAudioEndpoints = 3
	enumGetDefaultEndpoint = 4
	enumGetDevice          = 5
	collGetCount           = 3
	collItem               = 4
	devActivate            = 3
	devOpenPropertyStore   = 4
	devGetId               = 5
	propGetValue           = 5

	acInitialize   = 3
	acGetMixFormat = 8
	acStart        = 10
	acStop         = 11
	acGetService   = 14

	accGetBuffer         = 3
	accReleaseBuffer     = 4
	accGetNextPacketSize = 5
)

func failed(hr uintptr) bool { return int32(hr) < 0 }

type hrError struct {
	what string
	hr   uintptr
}

func (e hrError) Error() string { return fmt.Sprintf("%s failed (0x%08X)", e.what, uint32(e.hr)) }

func check(what string, hr uintptr) error {
	if failed(hr) {
		return hrError{what, hr}
	}
	return nil
}

func comInit() {
	runtime.LockOSThread()
	nCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
}

var mfOnce sync.Once
var mfErr error

func mfStartup() error {
	mfOnce.Do(func() {
		hr, _, _ := nMFStartup.Call(0x00020070, 0) // MF_VERSION, MFSTARTUP_FULL
		mfErr = check("MFStartup", hr)
	})
	return mfErr
}

// ---------- GDI capture ----------

type dib struct {
	dc, bmp, old uintptr
	bits         unsafe.Pointer
	w, h         int
}

type bitmapInfoHeader struct {
	size          uint32
	width, height int32
	planes, bits  uint16
	compression   uint32
	sizeImage     uint32
	xppm, yppm    int32
	clrUsed       uint32
	clrImportant  uint32
}

func newDIB(ref uintptr, w, h int) (*dib, error) {
	dc, _, _ := nCreateCompatibleDC.Call(ref)
	if dc == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	bi := bitmapInfoHeader{size: 40, width: int32(w), height: -int32(h), planes: 1, bits: 32} // top-down
	var bits unsafe.Pointer
	bmp, _, _ := nCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		nDeleteDC.Call(dc)
		return nil, fmt.Errorf("CreateDIBSection %dx%d failed", w, h)
	}
	old, _, _ := pSelectObject.Call(dc, bmp)
	return &dib{dc: dc, bmp: bmp, old: old, bits: bits, w: w, h: h}, nil
}

func (d *dib) free() {
	if d == nil {
		return
	}
	pSelectObject.Call(d.dc, d.old)
	pDeleteObject.Call(d.bmp)
	nDeleteDC.Call(d.dc)
}

func (d *dib) pixels() []byte { return unsafe.Slice((*byte)(d.bits), d.w*d.h*4) }

func (d *dib) black() { nPatBlt.Call(d.dc, 0, 0, uintptr(d.w), uintptr(d.h), 0x00000042) } // BLACKNESS

func stretch(dst *dib, dx, dy, dw, dh int, src uintptr, sx, sy, sw, sh int) {
	if dw == sw && dh == sh {
		nBitBlt.Call(dst.dc, uintptr(dx), uintptr(dy), uintptr(dw), uintptr(dh), src, uintptr(sx), uintptr(sy), 0x00CC0020)
		return
	}
	nSetStretchBltMode.Call(dst.dc, 4) // HALFTONE: smooth scaling
	nSetBrushOrgEx.Call(dst.dc, 0, 0, 0)
	nStretchBlt.Call(dst.dc, uintptr(dx), uintptr(dy), uintptr(dw), uintptr(dh), src, uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh), 0x00CC0020)
}

type cursorInfo struct {
	size    uint32
	flags   uint32
	hCursor uintptr
	pt      point
}

type iconInfo struct {
	fIcon              int32
	xHotspot, yHotspot uint32
	hbmMask, hbmColor  uintptr
}

var hotspots sync.Map // cursor handle → [2]int32

// drawCursor draws the mouse pointer into dc, whose top-left is at (ox, oy) on the screen.
func drawCursor(dc uintptr, ox, oy int32) {
	ci := cursorInfo{size: uint32(unsafe.Sizeof(cursorInfo{}))}
	if r, _, _ := nGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags&1 == 0 || ci.hCursor == 0 {
		return
	}
	hs, ok := hotspots.Load(ci.hCursor)
	if !ok {
		var ii iconInfo
		if r, _, _ := nGetIconInfo.Call(ci.hCursor, uintptr(unsafe.Pointer(&ii))); r != 0 {
			if ii.hbmMask != 0 {
				pDeleteObject.Call(ii.hbmMask)
			}
			if ii.hbmColor != 0 {
				pDeleteObject.Call(ii.hbmColor)
			}
		}
		hs = [2]int32{int32(ii.xHotspot), int32(ii.yHotspot)}
		hotspots.Store(ci.hCursor, hs)
	}
	h := hs.([2]int32)
	x, y := ci.pt.x-ox-h[0], ci.pt.y-oy-h[1]
	nDrawIconEx.Call(dc, uintptr(x), uintptr(y), ci.hCursor, 0, 0, 0, 0, 3) // DI_NORMAL
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// visibleRect is a window's rectangle without the invisible resize border Windows 10/11 adds.
func visibleRect(hwnd uintptr) (rect, rect) {
	var wr, fr rect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	if hr, _, _ := nDwmGetWindowAttribute.Call(hwnd, 9, uintptr(unsafe.Pointer(&fr)), 16); hr != 0 || fr.right <= fr.left { // DWMWA_EXTENDED_FRAME_BOUNDS
		fr = wr
	}
	return wr, fr
}

// ---------- sources ----------

type monitorInfoEx struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
	device  [32]uint16
}

type monitor struct {
	r       rect
	primary bool
}

var (
	enumMu   sync.Mutex
	enumMons []monitor
	enumWins []uintptr
)

var monitorEnumProc = windows.NewCallback(func(hmon, hdc, lprc, data uintptr) uintptr {
	mi := monitorInfoEx{size: uint32(unsafe.Sizeof(monitorInfoEx{}))}
	if r, _, _ := nGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi))); r != 0 {
		enumMons = append(enumMons, monitor{mi.monitor, mi.flags&1 != 0})
	}
	return 1
})

var windowEnumProc = windows.NewCallback(func(hwnd, data uintptr) uintptr {
	enumWins = append(enumWins, hwnd)
	return 1
})

// monitors lists the screens: the main one first, then left to right.
func monitors() []monitor {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumMons = nil
	nEnumDisplayMonitors.Call(0, 0, monitorEnumProc, 0)
	ms := append([]monitor(nil), enumMons...)
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].primary != ms[j].primary {
			return ms[i].primary
		}
		if ms[i].r.left != ms[j].r.left {
			return ms[i].r.left < ms[j].r.left
		}
		return ms[i].r.top < ms[j].r.top
	})
	return ms
}

func windowText(hwnd uintptr) string {
	n, _, _ := nGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return windows.UTF16ToString(buf)
}

func className(hwnd uintptr) string {
	buf := make([]uint16, 128)
	pGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 128)
	return windows.UTF16ToString(buf)
}

func processExeName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}

// appWindows lists the windows a person would think of as "open apps", like Alt+Tab does,
// minimized ones included.
func appWindows() []Source {
	enumMu.Lock()
	enumWins = nil
	pEnumWindows.Call(windowEnumProc, 0)
	hs := append([]uintptr(nil), enumWins...)
	enumMu.Unlock()

	own := uint32(os.Getpid())
	engine := webviewPIDs()
	var out []Source
	for _, hwnd := range hs {
		if v, _, _ := pIsWindowVisible.Call(hwnd); v == 0 {
			continue
		}
		if o, _, _ := nGetWindow.Call(hwnd, 4); o != 0 { // GW_OWNER: dialogs and pop-ups
			continue
		}
		ex, _, _ := nGetWindowLongPtrW.Call(hwnd, ^uintptr(19)) // GWL_EXSTYLE (-20)
		if ex&0x00000080 != 0 && ex&0x00040000 == 0 {           // TOOLWINDOW without APPWINDOW
			continue
		}
		if ex&0x08000000 != 0 || ex&0x00000020 != 0 { // NOACTIVATE or TRANSPARENT: overlays (e.g. Razer's)
			continue
		}
		var cloaked uint32
		nDwmGetWindowAttribute.Call(hwnd, 14, uintptr(unsafe.Pointer(&cloaked)), 4) // DWMWA_CLOAKED
		if cloaked != 0 {
			continue
		}
		title := strings.TrimSpace(windowText(hwnd))
		if title == "" {
			continue
		}
		cls := className(hwnd)
		if cls == "Progman" || cls == "WorkerW" || cls == "Shell_TrayWnd" || cls == "Windows.UI.Core.CoreWindow" {
			continue
		}
		var pid uint32
		pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if engine[pid] {
			continue
		}
		min, _, _ := pIsIconic.Call(hwnd)
		_, fr := visibleRect(hwnd)
		w, h := int(fr.right-fr.left), int(fr.bottom-fr.top)
		if min == 0 && (w < 80 || h < 50) {
			continue
		}
		sub := processExeName(pid)
		if pid == own {
			sub = strings.TrimSpace(sub + " · this app")
		}
		if min != 0 {
			sub = strings.TrimSpace(sub + " · minimized")
		}
		out = append(out, Source{ID: "window:" + strconv.FormatUint(uint64(hwnd), 10), Kind: "window",
			Title: title, Sub: sub, W: w, H: h, Minimized: min != 0})
	}
	return out
}

type winEngine struct{ plat *winPlatform }

func (e *winEngine) Sources() ([]Source, error) {
	var out []Source
	for i, m := range monitors() {
		w, h := int(m.r.right-m.r.left), int(m.r.bottom-m.r.top)
		sub := fmt.Sprintf("%d×%d", w, h)
		if m.primary {
			sub += " · main"
		}
		out = append(out, Source{ID: fmt.Sprintf("screen:%d", i+1), Kind: "screen",
			Title: fmt.Sprintf("Screen %d", i+1), Sub: sub, W: w, H: h, Primary: m.primary})
	}
	return append(out, appWindows()...), nil
}

// resolve turns a source ID into a window handle or a screen rectangle.
func resolve(id string) (Source, uintptr, rect, error) {
	kind, val, _ := strings.Cut(id, ":")
	switch kind {
	case "screen":
		n, _ := strconv.Atoi(val)
		ms := monitors()
		if len(ms) == 0 {
			return Source{}, 0, rect{}, errors.New("no screens found")
		}
		if n < 1 || n > len(ms) {
			n = 1
		}
		return Source{ID: fmt.Sprintf("screen:%d", n), Kind: "screen"}, 0, ms[n-1].r, nil
	case "window":
		h, _ := strconv.ParseUint(val, 10, 64)
		if r, _, _ := nIsWindow.Call(uintptr(h)); h == 0 || r == 0 {
			return Source{}, 0, rect{}, errors.New("that window isn't open any more")
		}
		return Source{ID: id, Kind: "window", Title: windowText(uintptr(h))}, uintptr(h), rect{}, nil
	}
	return Source{}, 0, rect{}, errors.New("unknown source " + id)
}

func dibToPNG(d *dib, iconAlpha bool) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, d.w, d.h))
	px := d.pixels()
	anyAlpha := false
	for i := 3; i < len(px); i += 4 {
		if px[i] != 0 {
			anyAlpha = true
			break
		}
	}
	for i := 0; i+3 < len(px); i += 4 {
		a := byte(255)
		if iconAlpha {
			a = px[i+3]
			if !anyAlpha && (px[i]|px[i+1]|px[i+2]) != 0 {
				a = 255
			}
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = px[i+2], px[i+1], px[i], a
	}
	var b bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes(), err
}

var thumbSem = make(chan struct{}, 3)

func (e *winEngine) Thumb(id string, maxW int) ([]byte, error) {
	thumbSem <- struct{}{}
	defer func() { <-thumbSem }()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	_, hwnd, mon, err := resolve(id)
	if err != nil {
		return nil, err
	}
	var c capturer
	if hwnd != 0 {
		if r, _, _ := pIsIconic.Call(hwnd); r != 0 {
			return windowIcon(hwnd)
		}
		c = newGDIWindow(hwnd, false)
	} else {
		g, err := newGDIScreen(mon, false)
		if err != nil {
			return nil, err
		}
		c = g
	}
	defer c.close()
	src, err := c.grab()
	if err != nil {
		return nil, err
	}
	return thumbPNG(src, maxW)
}

// thumbPNG shrinks a picture to maxW wide (box average) and makes a PNG.
func thumbPNG(src frameSrc, maxW int) ([]byte, error) {
	if src.w <= 0 || src.h <= 0 {
		return nil, errors.New("empty picture")
	}
	tw := maxW
	if tw > src.w {
		tw = src.w
	}
	th := src.h * tw / src.w
	if th < 1 {
		th = 1
	}
	xs, xn := boxMap(src.w, tw)
	ys, yn := boxMap(src.h, th)
	img := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			var r, g, b, n int
			for yy := int(ys[y]); yy < int(ys[y]+yn[y]); yy++ {
				row := src.rows[yy]
				for xx := int(xs[x]); xx < int(xs[x]+xn[x]); xx++ {
					b += int(row[xx*4])
					g += int(row[xx*4+1])
					r += int(row[xx*4+2])
					n++
				}
			}
			o := (y*tw + x) * 4
			img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = byte(r/n), byte(g/n), byte(b/n), 255
		}
	}
	var buf bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img)
	return buf.Bytes(), err
}

func windowIcon(hwnd uintptr) ([]byte, error) {
	var icon uintptr
	nSendMessageTimeoutW.Call(hwnd, 0x007F, 1, 0, 2, 150, uintptr(unsafe.Pointer(&icon))) // WM_GETICON, ICON_BIG
	if icon == 0 {
		icon, _, _ = nGetClassLongPtrW.Call(hwnd, ^uintptr(13)) // GCLP_HICON (-14)
	}
	if icon == 0 {
		return nil, errors.New("no icon")
	}
	screen, _, _ := nGetDC.Call(0)
	defer nReleaseDC.Call(0, screen)
	d, err := newDIB(screen, 48, 48)
	if err != nil {
		return nil, err
	}
	defer d.free()
	nDrawIconEx.Call(d.dc, 0, 0, icon, 48, 48, 0, 0, 3)
	nGdiFlush.Call()
	return dibToPNG(d, true)
}

// ---------- microphones ----------

type propVariant struct {
	vt         uint16
	r1, r2, r3 uint16
	val        uintptr
	pad        uintptr
}

func deviceEnumerator() (uintptr, error) {
	var en uintptr
	hr, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(gCLSID_MMDeviceEnumerator)), 0, 0x17, // CLSCTX_ALL
		uintptr(unsafe.Pointer(gIID_IMMDeviceEnumerator)), uintptr(unsafe.Pointer(&en)))
	return en, check("MMDeviceEnumerator", hr)
}

func deviceID(dev uintptr) string {
	var p *uint16
	if failed(comCall(dev, devGetId, uintptr(unsafe.Pointer(&p)))) || p == nil {
		return ""
	}
	defer pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return windows.UTF16PtrToString(p)
}

func deviceName(dev uintptr) string {
	var store uintptr
	if failed(comCall(dev, devOpenPropertyStore, 0, uintptr(unsafe.Pointer(&store)))) || store == 0 { // STGM_READ
		return ""
	}
	defer comRelease(store)
	key := struct {
		fmtid windows.GUID
		pid   uint32
	}{*gPKEY_FriendlyName, 14}
	var pv propVariant
	if failed(comCall(store, propGetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&pv)))) {
		return ""
	}
	defer nPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
	if pv.vt != 31 || pv.val == 0 { // VT_LPWSTR
		return ""
	}
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(pv.val)))
}

func (e *winEngine) Mics() ([]Mic, error) {
	var out []Mic
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		comInit()
		en, e2 := deviceEnumerator()
		if e2 != nil {
			err = e2
			return
		}
		defer comRelease(en)
		def := ""
		var d uintptr
		if !failed(comCall(en, enumGetDefaultEndpoint, 1, 0, uintptr(unsafe.Pointer(&d)))) && d != 0 { // eCapture, eConsole
			def = deviceID(d)
			comRelease(d)
		}
		var coll uintptr
		if e2 = check("EnumAudioEndpoints", comCall(en, enumEnumAudioEndpoints, 1, 1, uintptr(unsafe.Pointer(&coll)))); e2 != nil { // eCapture, ACTIVE
			err = e2
			return
		}
		defer comRelease(coll)
		var n uint32
		comCall(coll, collGetCount, uintptr(unsafe.Pointer(&n)))
		for i := uint32(0); i < n; i++ {
			var dev uintptr
			if failed(comCall(coll, collItem, uintptr(i), uintptr(unsafe.Pointer(&dev)))) || dev == 0 {
				continue
			}
			id := deviceID(dev)
			name := deviceName(dev)
			comRelease(dev)
			if name == "" {
				name = "Microphone " + strconv.Itoa(int(i)+1)
			}
			out = append(out, Mic{ID: id, Name: name, Default: id == def})
		}
	}()
	<-done
	return out, err
}

// ---------- WASAPI capture ----------

type waveFormatEx struct {
	tag        uint16
	channels   uint16
	rate       uint32
	avgBytes   uint32
	blockAlign uint16
	bits       uint16
	cbSize     uint16
}

type wasapiIn struct {
	name   string
	client uintptr
	cap    uintptr
	block  int
	in     *audioIn
	stop   chan struct{}
	done   chan struct{}
	note   atomic.Value // string

	mic       bool
	want, dev string // the device that was asked for ("" = Windows' default) and the open one
	lastErr   string
}

// openAudio starts capturing from a device. loopback=true records what plays on it.
func openAudio(dev uintptr, loopback bool, name string) (*wasapiIn, error) {
	var client uintptr
	if err := check("activate audio device", comCall(dev, devActivate, uintptr(unsafe.Pointer(gIID_IAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client)))); err != nil {
		return nil, err
	}
	flags := uintptr(0)
	if loopback {
		flags |= 0x00020000 // AUDCLNT_STREAMFLAGS_LOOPBACK
	}
	// Ask Windows to hand us 48 kHz stereo float whatever the device runs at.
	want := waveFormatEx{tag: 3, channels: 2, rate: mixRate, avgBytes: mixRate * 8, blockAlign: 8, bits: 32}
	a := &wasapiIn{name: name, client: client, block: 8, in: newAudioIn(mixRate, 2, 32, true)}
	hr := comCall(client, acInitialize, 0, flags|0x80000000|0x08000000, 10_000_000, 0, uintptr(unsafe.Pointer(&want)), 0)
	if failed(hr) {
		log.Printf("%s: 48 kHz float not accepted (0x%08X), using the device's own format", name, uint32(hr))
		comRelease(client)
		if err := check("activate audio device", comCall(dev, devActivate, uintptr(unsafe.Pointer(gIID_IAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client)))); err != nil {
			return nil, err
		}
		a.client = client
		var pwfx *waveFormatEx
		if err := check("GetMixFormat", comCall(client, acGetMixFormat, uintptr(unsafe.Pointer(&pwfx)))); err != nil || pwfx == nil {
			comRelease(client)
			return nil, errors.New("the sound device didn't give its format")
		}
		f := *pwfx
		isFloat := f.tag == 3
		if f.tag == 0xFFFE && f.cbSize >= 22 {
			sub := (*windows.GUID)(unsafe.Pointer(uintptr(unsafe.Pointer(pwfx)) + 24))
			isFloat = *sub == *gKSDATAFORMAT_FLOAT
		}
		hr = comCall(client, acInitialize, 0, flags, 10_000_000, 0, uintptr(unsafe.Pointer(pwfx)), 0)
		pCoTaskMemFree.Call(uintptr(unsafe.Pointer(pwfx)))
		if err := check("start "+name, hr); err != nil {
			comRelease(client)
			return nil, err
		}
		a.block = int(f.blockAlign)
		a.in = newAudioIn(int(f.rate), int(f.channels), int(f.bits), isFloat)
		log.Printf("%s: device format %d Hz, %d channels, %d-bit, float=%v", name, f.rate, f.channels, f.bits, isFloat)
	}
	if err := check("audio capture service", comCall(client, acGetService, uintptr(unsafe.Pointer(gIID_IAudioCaptureClient)), uintptr(unsafe.Pointer(&a.cap)))); err != nil {
		comRelease(client)
		return nil, err
	}
	if err := check("start "+name, comCall(client, acStart)); err != nil {
		comRelease(a.cap)
		comRelease(client)
		return nil, err
	}
	a.note.Store("")
	return a, nil
}

// run reads packets until stop. When the device goes away (headphones unplugged, a changed
// default, a changed format) it opens the right one again and carries on into the same track.
func (a *wasapiIn) run() {
	a.stop, a.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(a.done)
		comInit()
		t := time.NewTicker(5 * time.Millisecond)
		defer t.Stop()
		look := time.Now().Add(time.Second)
		for {
			select {
			case <-a.stop:
				return
			case <-t.C:
			}
			if a.cap != 0 {
				if hr := a.read(); failed(hr) {
					log.Printf("%s: the device went away (0x%08X); looking for it again", a.name, uint32(hr))
					a.drop()
					a.note.Store(a.name + " was unplugged or changed: looking for it again")
					look = time.Now()
				}
			}
			if time.Now().After(look) {
				look = time.Now().Add(time.Second)
				a.follow()
			}
		}
	}()
}

// read passes on what has been captured since the last call.
func (a *wasapiIn) read() uintptr {
	for {
		var n uint32
		if hr := comCall(a.cap, accGetNextPacketSize, uintptr(unsafe.Pointer(&n))); failed(hr) || n == 0 {
			return hr
		}
		var data unsafe.Pointer
		var frames, flags uint32
		if hr := comCall(a.cap, accGetBuffer, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0); failed(hr) {
			return hr
		}
		if frames > 0 {
			var b []byte
			if data != nil {
				b = unsafe.Slice((*byte)(data), int(frames)*a.block)
			}
			a.in.Push(b, int(frames), flags&2 != 0 || data == nil)
		}
		comCall(a.cap, accReleaseBuffer, uintptr(frames))
	}
}

// follow opens the device again if it was lost, or moves to the one that should be recorded now.
func (a *wasapiIn) follow() {
	en, err := deviceEnumerator()
	if err != nil {
		return
	}
	defer comRelease(en)
	dev := soundDevice(en, a.mic, a.want)
	if dev == 0 {
		return
	}
	defer comRelease(dev)
	id := deviceID(dev)
	if a.cap != 0 && (id == a.dev || id == "") {
		return
	}
	n, err := openAudio(dev, !a.mic, a.name)
	if err != nil {
		if a.cap == 0 && err.Error() != a.lastErr {
			a.lastErr = err.Error()
			log.Printf("%s: not back yet: %v", a.name, err)
		}
		return
	}
	a.drop()
	a.client, a.cap, a.block, a.dev, a.lastErr = n.client, n.cap, n.block, id, ""
	a.in.setFormat(n.in)
	a.note.Store("")
	log.Printf("%s: now recording another device, or the same one again", a.name)
}

func (a *wasapiIn) drop() {
	if a.cap == 0 {
		return
	}
	comCall(a.client, acStop)
	comRelease(a.cap)
	comRelease(a.client)
	a.cap, a.client = 0, 0
}

func (a *wasapiIn) close() {
	if a.stop != nil {
		close(a.stop)
		<-a.done
	}
	a.drop()
}

// ---------- the Sink Writer ----------

type sinkWriter struct {
	w       uintptr
	vStream uint32
	aStream uint32
	hasAud  bool
	mu      sync.Mutex
	frameSz int
}

func newAttrs(n int) (uintptr, error) {
	var a uintptr
	hr, _, _ := nMFCreateAttributes.Call(uintptr(unsafe.Pointer(&a)), uintptr(n))
	return a, check("MFCreateAttributes", hr)
}

func newMediaType() (uintptr, error) {
	var t uintptr
	hr, _, _ := nMFCreateMediaType.Call(uintptr(unsafe.Pointer(&t)))
	return t, check("MFCreateMediaType", hr)
}

func setU32(o uintptr, k *windows.GUID, v uint32) uintptr {
	return comCall(o, attrSetUINT32, uintptr(unsafe.Pointer(k)), uintptr(v))
}
func setU64(o uintptr, k *windows.GUID, v uint64) uintptr {
	return comCall(o, attrSetUINT64, uintptr(unsafe.Pointer(k)), uintptr(v))
}
func setGUID(o uintptr, k, v *windows.GUID) uintptr {
	return comCall(o, attrSetGUID, uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(v)))
}

type writerTry struct {
	hw        bool
	profile   uint32
	fragments bool
}

func (t writerTry) String() string {
	s := "software encoder"
	if t.hw {
		s = "graphics card encoder allowed"
	}
	if t.profile == 100 {
		s += ", High profile"
	} else if t.profile == 77 {
		s += ", Main profile"
	}
	if !t.fragments {
		s += ", plain MP4"
	}
	return s
}

func openWriter(path string, w, h, fps, bitrate int, withAudio bool, t writerTry) (*sinkWriter, error) {
	attrs, err := newAttrs(3)
	if err != nil {
		return nil, err
	}
	defer comRelease(attrs)
	if t.hw {
		setU32(attrs, gMF_READWRITE_ENABLE_HW, 1)
	}
	container := gMFTranscodeContainerType_MPEG4
	if t.fragments {
		container = gMFTranscodeContainerType_FMPEG4
	}
	setGUID(attrs, gMF_TRANSCODE_CONTAINERTYPE, container)
	setU32(attrs, gMF_SINK_WRITER_DISABLE_THROTTLE, 1)
	url, _ := windows.UTF16PtrFromString(path)
	sw := &sinkWriter{frameSz: nv12Size(w, h), hasAud: withAudio}
	hr, _, _ := nMFCreateSinkWriterFromURL.Call(uintptr(unsafe.Pointer(url)), 0, attrs, uintptr(unsafe.Pointer(&sw.w)))
	if err := check("create the MP4 writer", hr); err != nil {
		return nil, err
	}
	fail := func(e error) (*sinkWriter, error) { comRelease(sw.w); return nil, e }

	if w > 0 {
		size := uint64(w)<<32 | uint64(h)
		rate := uint64(fps)<<32 | 1
		out, err := newMediaType()
		if err != nil {
			return fail(err)
		}
		setGUID(out, gMF_MT_MAJOR_TYPE, gMFMediaType_Video)
		setGUID(out, gMF_MT_SUBTYPE, gMFVideoFormat_H264)
		setU32(out, gMF_MT_AVG_BITRATE, uint32(bitrate))
		setU32(out, gMF_MT_INTERLACE_MODE, 2) // progressive
		setU64(out, gMF_MT_FRAME_SIZE, size)
		setU64(out, gMF_MT_FRAME_RATE, rate)
		setU64(out, gMF_MT_PIXEL_ASPECT_RATIO, 1<<32|1)
		setU32(out, gMF_MT_YUV_MATRIX, 1)          // BT.709
		setU32(out, gMF_MT_VIDEO_NOMINAL_RANGE, 2) // 16-235
		if t.profile != 0 {
			setU32(out, gMF_MT_MPEG2_PROFILE, t.profile)
		}
		hr = comCall(sw.w, swAddStream, out, uintptr(unsafe.Pointer(&sw.vStream)))
		comRelease(out)
		if err := check("add the video stream", hr); err != nil {
			return fail(err)
		}
		in, err := newMediaType()
		if err != nil {
			return fail(err)
		}
		setGUID(in, gMF_MT_MAJOR_TYPE, gMFMediaType_Video)
		setGUID(in, gMF_MT_SUBTYPE, gMFVideoFormat_NV12)
		setU32(in, gMF_MT_INTERLACE_MODE, 2)
		setU64(in, gMF_MT_FRAME_SIZE, size)
		setU64(in, gMF_MT_FRAME_RATE, rate)
		setU64(in, gMF_MT_PIXEL_ASPECT_RATIO, 1<<32|1)
		setU32(in, gMF_MT_DEFAULT_STRIDE, uint32(w)) // NV12: one byte per pixel in the Y plane
		setU32(in, gMF_MT_YUV_MATRIX, 1)
		setU32(in, gMF_MT_VIDEO_NOMINAL_RANGE, 2)
		setU32(in, gMF_MT_ALL_SAMPLES_INDEPENDENT, 1)
		hr = comCall(sw.w, swSetInputMediaType, uintptr(sw.vStream), in, 0)
		comRelease(in)
		if err := check("set up the video encoder", hr); err != nil {
			return fail(err)
		}
	}
	if withAudio {
		ao, err := newMediaType()
		if err != nil {
			return fail(err)
		}
		setGUID(ao, gMF_MT_MAJOR_TYPE, gMFMediaType_Audio)
		setGUID(ao, gMF_MT_SUBTYPE, gMFAudioFormat_AAC)
		setU32(ao, gMF_MT_AUDIO_BITS_PER_SAMPLE, 16)
		setU32(ao, gMF_MT_AUDIO_SAMPLES_PER_SECOND, mixRate)
		setU32(ao, gMF_MT_AUDIO_NUM_CHANNELS, 2)
		setU32(ao, gMF_MT_AUDIO_AVG_BYTES_PER_SECOND, 20000) // 160 kbit/s
		hr = comCall(sw.w, swAddStream, ao, uintptr(unsafe.Pointer(&sw.aStream)))
		comRelease(ao)
		if err := check("add the sound stream", hr); err != nil {
			return fail(err)
		}
		ai, err := newMediaType()
		if err != nil {
			return fail(err)
		}
		setGUID(ai, gMF_MT_MAJOR_TYPE, gMFMediaType_Audio)
		setGUID(ai, gMF_MT_SUBTYPE, gMFAudioFormat_PCM)
		setU32(ai, gMF_MT_AUDIO_BITS_PER_SAMPLE, 16)
		setU32(ai, gMF_MT_AUDIO_SAMPLES_PER_SECOND, mixRate)
		setU32(ai, gMF_MT_AUDIO_NUM_CHANNELS, 2)
		setU32(ai, gMF_MT_AUDIO_BLOCK_ALIGNMENT, 4)
		setU32(ai, gMF_MT_AUDIO_AVG_BYTES_PER_SECOND, mixRate*4)
		hr = comCall(sw.w, swSetInputMediaType, uintptr(sw.aStream), ai, 0)
		comRelease(ai)
		if err := check("set up the sound encoder", hr); err != nil {
			return fail(err)
		}
	}
	if err := check("start writing", comCall(sw.w, swBeginWriting)); err != nil {
		return fail(err)
	}
	return sw, nil
}

// write sends one sample: data copied from src (n bytes), at time t, lasting d (100 ns units).
func (sw *sinkWriter) write(stream uint32, src unsafe.Pointer, n int, t, d int64) error {
	var buf, sample uintptr
	if hr, _, _ := nMFCreateMemoryBuffer.Call(uintptr(n), uintptr(unsafe.Pointer(&buf))); failed(hr) {
		return hrError{"MFCreateMemoryBuffer", hr}
	}
	defer comRelease(buf)
	var p unsafe.Pointer
	if err := check("lock buffer", comCall(buf, bufLock, uintptr(unsafe.Pointer(&p)), 0, 0)); err != nil {
		return err
	}
	copy(unsafe.Slice((*byte)(p), n), unsafe.Slice((*byte)(src), n))
	comCall(buf, bufUnlock)
	comCall(buf, bufSetCurrentLength, uintptr(n))
	if hr, _, _ := nMFCreateSample.Call(uintptr(unsafe.Pointer(&sample))); failed(hr) {
		return hrError{"MFCreateSample", hr}
	}
	defer comRelease(sample)
	comCall(sample, sampleAddBuffer, buf)
	comCall(sample, sampleSetSampleTime, uintptr(t))
	comCall(sample, sampleSetSampleDuration, uintptr(d))
	sw.mu.Lock()
	hr := comCall(sw.w, swWriteSample, uintptr(stream), sample)
	sw.mu.Unlock()
	return check("write", hr)
}

func (sw *sinkWriter) finish() error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	err := check("finish the file", comCall(sw.w, swFinalize))
	comRelease(sw.w)
	return err
}

// ---------- what rec.go needs from Windows ----------

func (e *winEngine) Start(o NativeOpts) (NativeRec, error) {
	if err := mfStartup(); err != nil {
		return nil, err
	}
	return startRec(&winBackend{}, o)
}

type winBackend struct {
	wasDown  bool
	lastTick uint32
	lastPt   point
	names    map[uint32]string // program names by process
}

func (*winBackend) threadInit() { comInit() }

func (*winBackend) openCapture(id string) (capturer, string, error) {
	if strings.HasPrefix(id, "region:") {
		screen, x, y, w, h, err := parseRegion(id)
		if err != nil {
			return nil, "", err
		}
		c, _, err := capturerFor(screen)
		if err != nil {
			return nil, "", err
		}
		return &cropCap{c, x, y, w, h}, id, nil
	}
	return capturerFor(id)
}

func (*winBackend) fallback(id string) (capturer, error) {
	var crop *cropCap
	if strings.HasPrefix(id, "region:") {
		screen, x, y, w, h, err := parseRegion(id)
		if err != nil {
			return nil, err
		}
		id, crop = screen, &cropCap{nil, x, y, w, h}
	}
	_, hwnd, mon, err := resolve(id)
	if err != nil {
		return nil, err
	}
	if hwnd != 0 {
		return newGDIWindow(hwnd, true), nil
	}
	g, err := newGDIScreen(mon, true)
	if err != nil {
		return nil, err
	}
	if crop != nil {
		crop.capturer = g
		return crop, nil
	}
	return g, nil
}

// capturerFor makes the picture source for a screen or window (on the owner thread).
func capturerFor(id string) (capturer, string, error) {
	src, hwnd, mon, err := resolve(id)
	if err != nil {
		return nil, "", err
	}
	if hwnd != 0 {
		if m, _, _ := pIsIconic.Call(hwnd); m != 0 { // a minimized window has nothing to show
			pShowWindow.Call(hwnd, 9) // SW_RESTORE
			pSetForegroundWindow.Call(hwnd)
			time.Sleep(600 * time.Millisecond)
		}
		return newWindowCapturer(hwnd), src.ID, nil
	}
	c := newScreenCapturer(mon)
	if c == nil {
		return nil, "", errors.New("couldn't capture that screen")
	}
	return c, src.ID, nil
}

// soundDevice finds the device to record: the chosen one, or Windows' default.
func soundDevice(en uintptr, mic bool, id string) (dev uintptr) {
	flow := uintptr(0) // eRender
	if mic {
		flow = 1 // eCapture
	}
	if id != "" {
		p, _ := windows.UTF16PtrFromString(id)
		if !failed(comCall(en, enumGetDevice, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&dev)))) && dev != 0 {
			return dev
		}
	}
	dev = 0
	if failed(comCall(en, enumGetDefaultEndpoint, flow, 0, uintptr(unsafe.Pointer(&dev)))) {
		return 0
	}
	return dev
}

func (*winBackend) openSound(mic bool, id string) (*soundDev, string) {
	what, none := "computer sound", "no speakers or headphones found"
	if mic {
		what, none = "microphone", "no microphone found"
	}
	en, err := deviceEnumerator()
	if err != nil {
		return nil, "no sound devices: " + err.Error()
	}
	defer comRelease(en)
	dev := soundDevice(en, mic, id)
	if dev == 0 {
		return nil, none
	}
	defer comRelease(dev)
	in, err := openAudio(dev, !mic, what)
	if err != nil {
		return nil, what + ": " + err.Error()
	}
	in.mic, in.want, in.dev = mic, id, deviceID(dev)
	in.run()
	return &soundDev{in: in.in, close: in.close, note: func() string { n, _ := in.note.Load().(string); return n }}, ""
}

func (*winBackend) openWriter(path string, w, h, fps, bitrate int, audio bool, first []byte) (mediaWriter, string, error) {
	tries := []writerTry{{true, 100, true}, {false, 100, true}, {false, 77, true}, {false, 0, true}, {false, 0, false}}
	if w == 0 {
		tries = []writerTry{{false, 0, true}, {false, 0, false}}
	}
	var lastErr error
	for _, t := range tries {
		sw, err := openWriter(path, w, h, fps, bitrate, audio, t)
		if err == nil && first != nil {
			// the first picture doubles as a test that the encoder really works
			if err = sw.video(first, 0, int64(10_000_000/fps)); err != nil {
				sw.finish()
			}
		}
		if err == nil {
			return sw, t.String(), nil
		}
		log.Printf("writer (%s, %dx%d): %v", t, w, h, err)
		lastErr = err
		os.Remove(path)
	}
	return nil, "", fmt.Errorf("Windows' video encoder didn't start: %v", lastErr)
}

func (sw *sinkWriter) video(b []byte, t, d int64) error {
	return sw.write(sw.vStream, unsafe.Pointer(&b[0]), len(b), t, d)
}

func (sw *sinkWriter) audio(b []byte, t, d int64) error {
	return sw.write(sw.aStream, unsafe.Pointer(&b[0]), len(b), t, d)
}

var (
	nGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	nGetCursorPos     = user32.NewProc("GetCursorPos")
	nGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	nWindowFromPoint  = user32.NewProc("WindowFromPoint")
)

// pointer: where the mouse is, whether it clicked, and whether keys are being pressed. The
// last is known only from "something was pressed while the mouse stood still".
func (b *winBackend) pointer() pointerState {
	var pt point
	nGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	k, _, _ := nGetAsyncKeyState.Call(1) // VK_LBUTTON
	down := k&0x8000 != 0
	st := pointerState{x: pt.x, y: pt.y, click: (down || k&1 != 0) && !b.wasDown}
	b.wasDown = down
	li := struct{ size, tick uint32 }{size: 8}
	if r, _, _ := nGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r != 0 {
		st.typing = li.tick != b.lastTick && pt == b.lastPt && !down && !st.click
		b.lastTick = li.tick
	}
	b.lastPt = pt
	if st.click { // the floating control isn't in the video
		at, _, _ := nWindowFromPoint.Call(uintptr(uint32(pt.x)) | uintptr(uint32(pt.y))<<32)
		pill.mu.Lock()
		st.click = at == 0 || at != pill.hwnd
		pill.mu.Unlock()
	}
	return st
}

// privateRects: the visible parts of windows that belong to private programs.
func (b *winBackend) privateRects(apps []string, area rect) []rect {
	enumMu.Lock()
	enumWins = enumWins[:0]
	pEnumWindows.Call(windowEnumProc, 0) // front to back
	hs := append([]uintptr(nil), enumWins...)
	enumMu.Unlock()
	if b.names == nil || len(b.names) > 500 {
		b.names = map[uint32]string{}
	}
	var wins []deskWindow
	for _, h := range hs {
		if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
			continue
		}
		if m, _, _ := pIsIconic.Call(h); m != 0 {
			continue
		}
		var cloaked uint32
		nDwmGetWindowAttribute.Call(h, 14, uintptr(unsafe.Pointer(&cloaked)), 4)
		if cloaked != 0 {
			continue
		}
		_, r := visibleRect(h)
		if r.and(area).empty() {
			continue
		}
		var pid uint32
		pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
		name, ok := b.names[pid]
		if !ok {
			name = strings.ToLower(processExeName(pid))
			b.names[pid] = name
		}
		w := deskWindow{r: r}
		for _, a := range apps {
			w.private = w.private || strings.EqualFold(a, name)
		}
		if w.private { // a window being dragged is a frame ahead of the picture
			w.r = rect{r.left - 12, r.top - 12, r.right + 12, r.bottom + 12}
		}
		ex, _, _ := nGetWindowLongPtrW.Call(h, ^uintptr(19))
		w.solid = ex&(0x20|0x80000) == 0 // see-through windows hide nothing
		wins = append(wins, w)
	}
	return visiblePrivate(wins, area)
}

func (p *winPlatform) Native() NativeEngine { return &winEngine{plat: p} }
