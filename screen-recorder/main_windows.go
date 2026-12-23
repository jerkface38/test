//go:build windows

package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	ole32   = windows.NewLazySystemDLL("ole32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")
	dwmapi  = windows.NewLazySystemDLL("dwmapi.dll")

	pShowWindow           = user32.NewProc("ShowWindow")
	pIsIconic             = user32.NewProc("IsIconic")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pRegisterHotKey       = user32.NewProc("RegisterHotKey")
	pGetMessageW          = user32.NewProc("GetMessageW")
	pMessageBoxW          = user32.NewProc("MessageBoxW")
	pSetDpiCtx            = user32.NewProc("SetProcessDpiAwarenessContext")
	pGetDpiForSystem      = user32.NewProc("GetDpiForSystem")
	pFlashWindow          = user32.NewProc("FlashWindow")
	pCoCreateInstance     = ole32.NewProc("CoCreateInstance")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	pSHCreateItemFromPath = shell32.NewProc("SHCreateItemFromParsingName")
	pILCreateFromPathW    = shell32.NewProc("ILCreateFromPathW")
	pILFree               = shell32.NewProc("ILFree")
	pSHOpenFolderAndSel   = shell32.NewProc("SHOpenFolderAndSelectItems")
	pDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
)

type winPlatform struct {
	w          webview2.WebView
	hwnd       uintptr
	forceClose bool
	mu         sync.Mutex
}

func (p *winPlatform) VideosDir() string {
	if d, err := windows.KnownFolderPath(windows.FOLDERID_Videos, 0); err == nil && d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Videos")
}

// onUI runs f on the window's thread and waits for it.
func (p *winPlatform) onUI(f func()) {
	done := make(chan struct{})
	p.w.Dispatch(func() { f(); close(done) })
	<-done
}

func (p *winPlatform) Window(action string) {
	p.w.Dispatch(func() {
		switch action {
		case "minimize":
			pShowWindow.Call(p.hwnd, 6) // SW_MINIMIZE
		case "hidebar":
			p.hideShareBar()
		case "restore":
			if r, _, _ := pIsIconic.Call(p.hwnd); r != 0 {
				pShowWindow.Call(p.hwnd, 9) // SW_RESTORE
			} else {
				pShowWindow.Call(p.hwnd, 5) // SW_SHOW
			}
			if r, _, _ := pSetForegroundWindow.Call(p.hwnd); r == 0 {
				pFlashWindow.Call(p.hwnd, 1)
			}
		}
	})
}

func (p *winPlatform) SetTitle(t string) { p.w.Dispatch(func() { p.w.SetTitle(t) }) }

func (p *winPlatform) Quit() {
	p.w.Dispatch(func() {
		p.mu.Lock()
		p.forceClose = true
		p.mu.Unlock()
		p.w.Destroy()
	})
}

func (p *winPlatform) Open(path string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(path)
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// Reveal opens the folder in File Explorer with the file selected.
func (p *winPlatform) Reveal(path string) error {
	var err error
	p.onUI(func() {
		ptr, _ := windows.UTF16PtrFromString(path)
		pidl, _, _ := pILCreateFromPathW.Call(uintptr(unsafe.Pointer(ptr)))
		if pidl == 0 {
			err = fmt.Errorf("can't find %s", path)
			return
		}
		defer pILFree.Call(pidl)
		if hr, _, _ := pSHOpenFolderAndSel.Call(pidl, 0, 0, 0); hr != 0 {
			err = fmt.Errorf("File Explorer didn't open (0x%x)", hr)
		}
	})
	return err
}

// ---------- the folder picker (IFileOpenDialog in folder mode) ----------

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog  = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidIShellItem       = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

//
//go:uintptrescapes
func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func comRelease(obj uintptr) { comCall(obj, 2) }

func (p *winPlatform) PickFolder(start string) (path string, ok bool, err error) {
	p.onUI(func() {
		var dlg uintptr
		hr, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1,
			uintptr(unsafe.Pointer(&iidIFileOpenDialog)), uintptr(unsafe.Pointer(&dlg)))
		if hr != 0 || dlg == 0 {
			err = fmt.Errorf("the folder picker didn't open (0x%x)", hr)
			return
		}
		defer comRelease(dlg)
		var opts uint32
		comCall(dlg, 10, uintptr(unsafe.Pointer(&opts))) // GetOptions
		comCall(dlg, 9, uintptr(opts|0x20|0x40|0x800))   // SetOptions: PICKFOLDERS, FORCEFILESYSTEM, PATHMUSTEXIST
		title, _ := windows.UTF16PtrFromString("Choose where recordings are saved")
		comCall(dlg, 17, uintptr(unsafe.Pointer(title))) // SetTitle
		if st, e := os.Stat(start); e == nil && st.IsDir() {
			sp, _ := windows.UTF16PtrFromString(start)
			var item uintptr
			if hr, _, _ := pSHCreateItemFromPath.Call(uintptr(unsafe.Pointer(sp)), 0,
				uintptr(unsafe.Pointer(&iidIShellItem)), uintptr(unsafe.Pointer(&item))); hr == 0 && item != 0 {
				comCall(dlg, 12, item) // SetFolder
				comRelease(item)
			}
		}
		hr = comCall(dlg, 3, p.hwnd) // Show
		if hr == 0x800704C7 {        // the person pressed Cancel
			return
		}
		if hr != 0 {
			err = fmt.Errorf("the folder picker failed (0x%x)", hr)
			return
		}
		var res uintptr
		if comCall(dlg, 20, uintptr(unsafe.Pointer(&res))) != 0 || res == 0 { // GetResult
			err = fmt.Errorf("no folder was returned")
			return
		}
		defer comRelease(res)
		var psz *uint16
		if comCall(res, 5, 0x80058000, uintptr(unsafe.Pointer(&psz))) != 0 || psz == nil { // GetDisplayName(SIGDN_FILESYSPATH)
			err = fmt.Errorf("that folder isn't on a drive (pick a normal folder)")
			return
		}
		path = windows.UTF16PtrToString(psz)
		pCoTaskMemFree.Call(uintptr(unsafe.Pointer(psz)))
		ok = true
	})
	return
}

// ---------- the hotkey ----------

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	priv    uint32
}

// otherKeys are tried in turn when another program already has a shortcut.
var otherKeys = map[rune]string{'R': "EQ", 'X': "ZU", 'S': "LK", 'M': "NB"}

// startHotkeys registers Ctrl+Alt+<letter> shortcuts on their own thread and says which letter
// each one got (none if they were all taken).
func startHotkeys(keys map[rune]func()) map[rune]string {
	res := make(chan map[rune]string)
	go func() {
		runtime.LockOSThread()
		const modAlt, modCtrl, modNoRepeat = 0x1, 0x2, 0x4000
		got := map[rune]string{}
		for k := range keys {
			for _, try := range string(k) + otherKeys[k] {
				r, _, _ := pRegisterHotKey.Call(0, uintptr(k), modAlt|modCtrl|modNoRepeat, uintptr(try))
				if r != 0 {
					got[k] = string(try)
					break
				}
				log.Printf("Ctrl+Alt+%c is taken by another program", try)
			}
		}
		res <- got
		var m winMsg
		for {
			got, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(got) <= 0 {
				return
			}
			if f := keys[rune(m.wParam)]; m.message == 0x0312 && f != nil { // WM_HOTKEY
				f()
			}
		}
	}()
	return <-res
}

func messageBox(text string) {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(AppName)
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10)
}

func main() {
	if handleCLI() {
		return
	}
	runtime.LockOSThread()
	pSetDpiCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)

	base, _ := os.UserCacheDir() // %LOCALAPPDATA%
	dataDir := filepath.Join(base, dataName)
	_ = os.MkdirAll(dataDir, 0o755)
	if lf, err := os.OpenFile(filepath.Join(dataDir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(lf)
	}
	log.Printf("%s %s starting", AppName, AppVersion)

	ln, port, ok := listen()
	if !ok {
		log.Printf("another copy is running; asked it to show")
		return
	}

	cleanupOld()
	plat := &winPlatform{}
	app := newApp(dataDir, plat)
	app.port = port
	app.startPhone()
	scale := 1.0
	if dpi, _, _ := pGetDpiForSystem.Call(); dpi > 0 {
		scale = float64(dpi) / 96
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(dataDir, "webview"),
		WindowOptions: webview2.WindowOptions{
			Title:  AppName,
			Width:  uint(map[bool]float64{true: 940, false: 500}[appMode == "phone"] * scale),
			Height: uint(720 * scale),
			IconId: 1,
			Center: true,
		},
	})
	if w == nil {
		messageBox(AppName + " needs the Microsoft Edge WebView2 Runtime, which comes with Windows 11.\n\n" +
			"Install it from https://developer.microsoft.com/microsoft-edge/webview2/ and try again.")
		return
	}
	plat.w = w
	plat.hwnd = uintptr(w.Window())
	w.SetSize(int(420*scale), int(560*scale), webview2.HintMin)

	plat.startPill(scale,
		func() { w.Dispatch(func() { w.Eval("window.onPill && window.onPill('stop')") }) },
		func() { w.Dispatch(func() { w.Eval("window.onPill && window.onPill('pause')") }) },
		func() { w.Dispatch(func() { w.Eval("window.onPill && window.onPill('mess')") }) })

	dark := uint32(1)
	pDwmSetWindowAttr.Call(plat.hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // dark title bar
	// Windows 11: give the title bar the app's own colour so window and title bar read as one
	// piece (ignored on Windows 10). COLORREF is 0x00BBGGRR.
	caption, text, border := uint32(0x0014100E), uint32(0x00E0DCD8), uint32(0x0029201C) // #0e1014, #d8dce0, #1c2029
	pDwmSetWindowAttr.Call(plat.hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)         // DWMWA_CAPTION_COLOR
	pDwmSetWindowAttr.Call(plat.hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)            // DWMWA_TEXT_COLOR
	pDwmSetWindowAttr.Call(plat.hwnd, 34, uintptr(unsafe.Pointer(&border)), 4)          // DWMWA_BORDER_COLOR

	eval := func(js string) func() { return func() { w.Dispatch(func() { w.Eval(js) }) } }
	keys := startHotkeys(map[rune]func(){
		'R': eval("window.onHotkey && window.onHotkey()"),
		'X': eval("window.onPill && window.onPill('mess')"),
		'S': eval("window.onPill && window.onPill('last')"),
		'M': eval("window.onPill && window.onPill('mark')"),
	})
	app.hotkeys = map[string]string{"stop": keys['R'], "mess": keys['X'], "last": keys['S'], "mark": keys['M']}

	// Closing during a recording first stops and saves it.
	webview2.OnClose = func() bool {
		plat.mu.Lock()
		force := plat.forceClose
		plat.mu.Unlock()
		app.mu.Lock()
		busy := app.busy
		app.mu.Unlock()
		if force || !busy {
			return true
		}
		w.Eval("window.app && window.app.closeRequested()")
		go func() {
			time.Sleep(20 * time.Second) // in case the page can't answer
			plat.Quit()
		}()
		return false
	}

	go func() { log.Println(http.Serve(ln, app.handler())) }()
	w.Navigate(fmt.Sprintf("http://127.0.0.1:%d/?t=%s", port, app.token))
	w.Run()
	app.closeAll()
	log.Printf("closed")
}

func (p *winPlatform) DiskFree(dir string) int64 {
	d, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return -1
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(d, &free, nil, nil) != nil {
		return -1
	}
	return int64(free)
}
