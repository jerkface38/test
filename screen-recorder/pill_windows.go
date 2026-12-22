//go:build windows

package main

// The small floating control shown while recording (time, Pause, Stop), and the attempt to
// hide the "sharing your screen" bar of the browser engine. Both are best-effort: if
// anything here fails the recorder still records, and the Ctrl+Alt+R hotkey still works.

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32 = windows.NewLazySystemDLL("gdi32.dll")

	pRegisterClassExW           = user32.NewProc("RegisterClassExW")
	pCreateWindowExW            = user32.NewProc("CreateWindowExW")
	pDefWindowProcW             = user32.NewProc("DefWindowProcW")
	pDispatchMessageW           = user32.NewProc("DispatchMessageW")
	pTranslateMessage           = user32.NewProc("TranslateMessage")
	pPostMessageW               = user32.NewProc("PostMessageW")
	pLoadCursorW                = user32.NewProc("LoadCursorW")
	pSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	pSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	pSetWindowRgn               = user32.NewProc("SetWindowRgn")
	pBeginPaint                 = user32.NewProc("BeginPaint")
	pEndPaint                   = user32.NewProc("EndPaint")
	pFillRect                   = user32.NewProc("FillRect")
	pInvalidateRect             = user32.NewProc("InvalidateRect")
	pGetSystemMetrics           = user32.NewProc("GetSystemMetrics")
	pSetWindowPos               = user32.NewProc("SetWindowPos")
	pScreenToClient             = user32.NewProc("ScreenToClient")
	pGetClientRect              = user32.NewProc("GetClientRect")
	pDrawTextW                  = user32.NewProc("DrawTextW")
	pIsWindowVisible            = user32.NewProc("IsWindowVisible")
	pEnumWindows                = user32.NewProc("EnumWindows")
	pGetWindowThreadProcessId   = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowRect              = user32.NewProc("GetWindowRect")
	pGetWindowTextW             = user32.NewProc("GetWindowTextW")
	pGetClassNameW              = user32.NewProc("GetClassNameW")

	pCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pGetStockObject     = gdi32.NewProc("GetStockObject")
	pEllipse            = gdi32.NewProc("Ellipse")
	pPolygon            = gdi32.NewProc("Polygon")
	pSetBkMode          = gdi32.NewProc("SetBkMode")
	pSetTextColor       = gdi32.NewProc("SetTextColor")
	pCreateFontW        = gdi32.NewProc("CreateFontW")
	pCreateRoundRectRgn = gdi32.NewProc("CreateRoundRectRgn")
)

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct{ x, y int32 }
type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

const wmPillUpdate = 0x0400 + 1 // WM_USER+1

var pill struct {
	mu                      sync.Mutex
	hwnd                    uintptr
	ok                      bool // the window exists and can be kept out of recordings
	on                      bool
	text                    string
	paused                  bool
	waiting                 bool
	scale                   float64
	onStop, onPause, onMess func()
}

func rgb(r, g, b int) uintptr { return uintptr(r | g<<8 | b<<16) }

func (p *winPlatform) startPill(scale float64, onStop, onPause, onMess func()) {
	pill.scale, pill.onStop, pill.onPause, pill.onMess = scale, onStop, onPause, onMess
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("floating control stopped: %v", r)
			}
		}()
		var hinst windows.Handle
		_ = windows.GetModuleHandleEx(0, nil, &hinst)
		cls, _ := windows.UTF16PtrFromString("ScreenRecorderPill")
		cursor, _, _ := pLoadCursorW.Call(0, 32512) // IDC_ARROW
		wc := wndClassEx{lpfnWndProc: windows.NewCallback(pillProc), hInstance: hinst,
			hCursor: windows.Handle(cursor), lpszClassName: cls}
		wc.cbSize = uint32(unsafe.Sizeof(wc))
		pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		w, h := int(254*scale), int(40*scale)
		sw, _, _ := pGetSystemMetrics.Call(0) // SM_CXSCREEN
		x, y := (int(sw)-w)/2, int(14*scale)
		const exStyle = 0x08000000 | 0x00000008 | 0x00000080 | 0x00080000                         // NOACTIVATE | TOPMOST | TOOLWINDOW | LAYERED
		hwnd, _, _ := pCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(cls)), 0, 0x80000000, // WS_POPUP
			uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, uintptr(hinst), 0)
		if hwnd == 0 {
			log.Printf("floating control: window not created")
			close(ready)
			return
		}
		// Keep it out of the recording. Windows 10 2004 or newer; if that fails the control
		// would show up in the video, so it is never shown.
		okAff, _, _ := pSetWindowDisplayAffinity.Call(hwnd, 0x11) // WDA_EXCLUDEFROMCAPTURE
		pSetLayeredWindowAttributes.Call(hwnd, 0, 225, 2)         // a little see-through
		rgn, _, _ := pCreateRoundRectRgn.Call(0, 0, uintptr(w+1), uintptr(h+1), uintptr(h), uintptr(h))
		pSetWindowRgn.Call(hwnd, rgn, 1)
		pill.mu.Lock()
		pill.hwnd, pill.ok = hwnd, okAff != 0
		pill.mu.Unlock()
		if okAff == 0 {
			log.Printf("floating control: this Windows can't keep it out of recordings; not shown")
		}
		close(ready)
		var m winMsg
		for {
			got, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(got) <= 0 {
				return
			}
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-ready
}

// Pill shows, updates or hides the floating control.
func (p *winPlatform) Pill(on bool, text string, paused, waiting bool) {
	pill.mu.Lock()
	pill.on, pill.paused, pill.waiting = on, paused, waiting
	if text != "" {
		pill.text = text
	}
	hwnd := pill.hwnd
	pill.mu.Unlock()
	if hwnd != 0 {
		pPostMessageW.Call(hwnd, wmPillUpdate, 0, 0)
	}
}

// 1 = Pause/Resume, 2 = Stop, 3 = I messed up, 0 = neither (the rest of the control drags it).
func pillButton(x, y int32) int {
	s := pill.scale
	in := func(x0, x1 float64) bool { return float64(x) >= x0*s && float64(x) < x1*s }
	if float64(y) < 6*s || float64(y) >= 34*s {
		return 0
	}
	if in(112, 148) {
		return 3
	}
	if in(154, 190) {
		return 1
	}
	if in(196, 232) {
		return 2
	}
	return 0
}

func lparamXY(lp uintptr) (int32, int32) {
	return int32(int16(lp & 0xFFFF)), int32(int16((lp >> 16) & 0xFFFF))
}

func pillProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case 0x000F: // WM_PAINT
		paintPill(hwnd)
		return 0
	case 0x0014: // WM_ERASEBKGND
		return 1
	case 0x0021: // WM_MOUSEACTIVATE: clicking must not take focus from what you are recording
		return 3
	case 0x0084: // WM_NCHITTEST
		x, y := lparamXY(lp)
		pt := point{x, y}
		pScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if pillButton(pt.x, pt.y) != 0 {
			return 1 // HTCLIENT
		}
		return 2 // HTCAPTION: drag by anywhere else
	case 0x0202: // WM_LBUTTONUP
		x, y := lparamXY(lp)
		switch pillButton(x, y) {
		case 1:
			if pill.onPause != nil {
				go pill.onPause()
			}
		case 3:
			if pill.onMess != nil {
				go pill.onMess()
			}
		case 2:
			if pill.onStop != nil {
				go pill.onStop()
			}
		}
		return 0
	case wmPillUpdate:
		pill.mu.Lock()
		show := pill.on && pill.ok
		pill.mu.Unlock()
		vis, _, _ := pIsWindowVisible.Call(hwnd)
		if show && vis == 0 {
			top := ^uintptr(0)                                                     // HWND_TOPMOST
			pSetWindowPos.Call(hwnd, top, 0, 0, 0, 0, 0x0001|0x0002|0x0010|0x0040) // NOSIZE|NOMOVE|NOACTIVATE|SHOWWINDOW
		} else if !show && vis != 0 {
			pSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0001|0x0002|0x0010|0x0004|0x0080) // ...|NOZORDER|HIDEWINDOW
		}
		pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func paintPill(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	pill.mu.Lock()
	text, paused, waiting := pill.text, pill.paused, pill.waiting
	pill.mu.Unlock()
	s := pill.scale
	px := func(v float64) int32 { return int32(v * s) }
	var rc rect
	pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))

	fill := func(r rect, color uintptr) {
		b, _, _ := pCreateSolidBrush.Call(color)
		pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), b)
		pDeleteObject.Call(b)
	}
	fill(rc, rgb(24, 27, 34))
	fill(rect{px(112), px(6), px(148), px(34)}, rgb(44, 49, 62)) // I messed up
	fill(rect{px(196), px(6), px(232), px(34)}, rgb(44, 49, 62)) // Stop
	fill(rect{px(154), px(6), px(190), px(34)}, rgb(44, 49, 62)) // Pause / Resume

	// the red (or amber, when paused) dot
	dot := rgb(255, 71, 87)
	if paused {
		dot = rgb(245, 176, 65)
	} else if waiting { // blue: listening for a voice
		dot = rgb(110, 168, 255)
	}
	nb, _, _ := pCreateSolidBrush.Call(dot)
	oldB, _, _ := pSelectObject.Call(hdc, nb)
	nullPen, _, _ := pGetStockObject.Call(8) // NULL_PEN
	oldP, _, _ := pSelectObject.Call(hdc, nullPen)
	pEllipse.Call(hdc, uintptr(px(14)), uintptr(px(14)), uintptr(px(26)+1), uintptr(px(26)+1))
	pSelectObject.Call(hdc, oldP)
	pSelectObject.Call(hdc, oldB)
	pDeleteObject.Call(nb)

	// the time
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	font, _, _ := pCreateFontW.Call(uintptr(-int(17*s)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(face)))
	oldF, _, _ := pSelectObject.Call(hdc, font)
	pSetBkMode.Call(hdc, 1) // TRANSPARENT
	pSetTextColor.Call(hdc, rgb(240, 242, 247))
	t, _ := windows.UTF16PtrFromString(text)
	tr := rect{px(34), 0, px(108), rc.bottom}
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(t)), ^uintptr(0), uintptr(unsafe.Pointer(&tr)), 0x0|0x4|0x20) // LEFT|VCENTER|SINGLELINE
	pSelectObject.Call(hdc, oldF)
	pDeleteObject.Call(font)

	// a curved arrow back: throw away the last take
	sym, _ := windows.UTF16PtrFromString("Segoe UI Symbol")
	font, _, _ = pCreateFontW.Call(uintptr(-int(19*s)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(sym)))
	oldF, _, _ = pSelectObject.Call(hdc, font)
	back, _ := windows.UTF16PtrFromString("\u21B6")
	br := rect{px(112), px(4), px(148), px(34)}
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(back)), ^uintptr(0), uintptr(unsafe.Pointer(&br)), 0x1|0x4|0x20) // CENTER|VCENTER|SINGLELINE
	pSelectObject.Call(hdc, oldF)
	pDeleteObject.Call(font)

	// icons: Pause is two bars (a triangle when paused: Resume), Stop is a square
	white := rgb(240, 242, 247)
	if paused {
		b, _, _ := pCreateSolidBrush.Call(white)
		ob, _, _ := pSelectObject.Call(hdc, b)
		pts := [3]point{{px(167), px(12)}, {px(167), px(28)}, {px(179), px(20)}}
		pPolygon.Call(hdc, uintptr(unsafe.Pointer(&pts[0])), 3)
		pSelectObject.Call(hdc, ob)
		pDeleteObject.Call(b)
	} else {
		fill(rect{px(166), px(12), px(170), px(28)}, white)
		fill(rect{px(174), px(12), px(178), px(28)}, white)
	}
	fill(rect{px(206), px(13), px(222), px(27)}, white)
}

// ---------- hiding the browser engine's "sharing your screen" bar ----------

type procRow struct{ pid, parent uint32 }

var hideState struct {
	mu     sync.Mutex
	pids   map[uint32]bool
	ours   uintptr
	skip   map[uintptr]bool
	logged map[uintptr]bool
	hidden int
}

var enumProc = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
	hs := &hideState
	if hs.skip[hwnd] || hwnd == hs.ours {
		return 1
	}
	if vis, _, _ := pIsWindowVisible.Call(hwnd); vis == 0 {
		return 1
	}
	var pid uint32
	pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if !hs.pids[pid] {
		return 1
	}
	var rc rect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	title := make([]uint16, 200)
	pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), 200)
	class := make([]uint16, 100)
	pGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&class[0])), 100)
	if !hs.logged[hwnd] {
		hs.logged[hwnd] = true
		log.Printf("sharing bar candidate: hiding window class=%q title=%q rect=%v", windows.UTF16ToString(class), windows.UTF16ToString(title), rc)
	}
	pSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0001|0x0002|0x0010|0x0004|0x0080)
	hs.hidden++
	return 1
})

// webviewPIDs lists this program's browser-engine processes (children and their children).
func webviewPIDs() map[uint32]bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	kids := map[uint32][]uint32{}
	name := map[uint32]string{}
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		kids[pe.ParentProcessID] = append(kids[pe.ParentProcessID], pe.ProcessID)
		name[pe.ProcessID] = strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
	}
	out := map[uint32]bool{}
	queue := []uint32{uint32(os.Getpid())}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, k := range kids[cur] {
			if !out[k] {
				out[k] = true
				queue = append(queue, k)
			}
		}
	}
	for pid := range out {
		if !strings.Contains(name[pid], "webview2") { // only the engine's own processes
			delete(out, pid)
		}
	}
	return out
}

// hideShareBar looks for about 12 seconds after a recording starts for windows the browser
// engine opened (the "sharing your screen" bar) and hides them. What it finds is written to
// app.log, so if the bar is a different kind of window the log says what it was.
func (p *winPlatform) hideShareBar() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("sharing bar: %v", r)
			}
		}()
		runtime.LockOSThread()
		hs := &hideState
		hs.mu.Lock()
		defer hs.mu.Unlock()
		hs.ours = p.hwnd
		hs.skip = map[uintptr]bool{}
		hs.logged = map[uintptr]bool{}
		pill.mu.Lock()
		if pill.hwnd != 0 {
			hs.skip[pill.hwnd] = true
		}
		pill.mu.Unlock()
		for i := 0; i < 30; i++ {
			time.Sleep(400 * time.Millisecond)
			hs.pids = webviewPIDs()
			if len(hs.pids) > 0 {
				pEnumWindows.Call(enumProc, 0)
			}
		}
		log.Printf("sharing bar: done (%d hide calls)", hs.hidden)
	}()
}

// ---------- small helpers for main_windows.go ----------

func (p *winPlatform) Monitors() int {
	n, _, _ := pGetSystemMetrics.Call(80) // SM_CMONITORS
	if n < 1 {
		return 1
	}
	return int(n)
}

func (p *winPlatform) SearchDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Downloads, windows.FOLDERID_Desktop} {
		if d, err := windows.KnownFolderPath(id, 0); err == nil && d != "" {
			dirs = append(dirs, d)
			if id == windows.FOLDERID_Desktop { // where everything made with Claude is kept
				dirs = append(dirs, filepath.Join(d, "Claude Creations", "Claude coding projects", "Screen Recorder"))
			}
		}
	}
	return dirs
}
