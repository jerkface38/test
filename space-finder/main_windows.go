//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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
	pFlashWindow          = user32.NewProc("FlashWindow")
	pMessageBoxW          = user32.NewProc("MessageBoxW")
	pSetDpiCtx            = user32.NewProc("SetProcessDpiAwarenessContext")
	pGetDpiForSystem      = user32.NewProc("GetDpiForSystem")
	pCoCreateInstance     = ole32.NewProc("CoCreateInstance")
	pCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	pSHCreateItemFromPath = shell32.NewProc("SHCreateItemFromParsingName")
	pILCreateFromPathW    = shell32.NewProc("ILCreateFromPathW")
	pILFree               = shell32.NewProc("ILFree")
	pSHOpenFolderAndSel   = shell32.NewProc("SHOpenFolderAndSelectItems")
	pSHFileOperationW     = shell32.NewProc("SHFileOperationW")
	pDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
)

type winPlatform struct {
	w    webview2.WebView
	hwnd uintptr
}

// arrived is when the file was put on this drive.
func arrived(fi fs.FileInfo) time.Time {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, d.CreationTime.Nanoseconds())
	}
	return fi.ModTime()
}

func (p *winPlatform) onUI(f func()) {
	done := make(chan struct{})
	p.w.Dispatch(func() { f(); close(done) })
	<-done
}

func (p *winPlatform) Drives() (out []drive) {
	mask, _ := windows.GetLogicalDrives()
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		path := string(rune('A'+i)) + ":\\"
		u, _ := windows.UTF16PtrFromString(path)
		if t := windows.GetDriveType(u); t != 2 && t != 3 { // removable and fixed drives
			continue
		}
		var free, total uint64
		if windows.GetDiskFreeSpaceEx(u, &free, &total, nil) == nil && total > 0 {
			out = append(out, drive{path, int64(free), int64(total)})
		}
	}
	return out
}

func (p *winPlatform) Desktop() string {
	if d, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0); err == nil {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Desktop")
}

func (p *winPlatform) PickFolder(start string) (string, bool, error) {
	return p.pick(start, "Choose a folder with movies, shows or games", true)
}

func (p *winPlatform) PickList(start string) (string, bool, error) {
	return p.pick(filepath.Dir(start), "Choose your Watch List spreadsheet", false)
}

func (p *winPlatform) OpenBin() error {
	return p.Open("shell:RecycleBinFolder")
}

func (p *winPlatform) Show() {
	if p.w == nil {
		return
	}
	p.w.Dispatch(func() {
		if r, _, _ := pIsIconic.Call(p.hwnd); r != 0 {
			pShowWindow.Call(p.hwnd, 9) // SW_RESTORE
		}
		if r, _, _ := pSetForegroundWindow.Call(p.hwnd); r == 0 {
			pFlashWindow.Call(p.hwnd, 1)
		}
	})
}

func (p *winPlatform) Quit() { p.w.Dispatch(func() { p.w.Destroy() }) }

// shFileOp is SHFILEOPSTRUCTW as 64-bit Windows lays it out.
type shFileOp struct {
	hwnd    uintptr
	fn      uint32
	from    *uint16
	to      *uint16
	flags   uint16
	aborted int32
	names   uintptr
	title   *uint16
}

// Trash moves files and folders to the Recycle Bin. If Windows can't keep something there
// (too big for the bin), it asks before deleting it for good.
func (p *winPlatform) Trash(paths []string) error {
	var from []uint16
	for _, x := range paths {
		if !filepath.IsAbs(x) || len(x) >= 259 {
			return errors.New("This name is too long for the Recycle Bin: " + x)
		}
		u, err := windows.UTF16FromString(x)
		if err != nil {
			return err
		}
		from = append(from, u...) // each one ends with a zero
	}
	if len(from) == 0 {
		return nil
	}
	from = append(from, 0) // and the list ends with another
	var err error
	p.onUI(func() {
		op := shFileOp{hwnd: p.hwnd, fn: 3, from: &from[0], flags: 0x40 | 0x10 | 0x4000} // FO_DELETE; ALLOWUNDO, NOCONFIRMATION, WANTNUKEWARNING
		r, _, _ := pSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
		if r != 0 {
			err = fmt.Errorf("Windows stopped (code 0x%X).", r)
		} else if op.aborted != 0 {
			err = errors.New("It was cancelled.")
		}
	})
	runtime.KeepAlive(from)
	return err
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

// ---------- the folder and file picker ----------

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

func (p *winPlatform) pick(start, name string, folder bool) (path string, ok bool, err error) {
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
		opts |= 0x40 | 0x800                             // FORCEFILESYSTEM, PATHMUSTEXIST
		if folder {
			opts |= 0x20 // PICKFOLDERS
		}
		comCall(dlg, 9, uintptr(opts)) // SetOptions
		title, _ := windows.UTF16PtrFromString(name)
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

func messageBox(text string) {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(AppName)
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10)
}

func main() {
	runtime.LockOSThread()
	pSetDpiCtx.Call(^uintptr(3)) // per-monitor DPI aware, version 2

	base, _ := os.UserCacheDir() // %LOCALAPPDATA%
	dir := filepath.Join(base, "SpaceFinder")
	_ = os.MkdirAll(dir, 0o755)
	if lf, err := os.OpenFile(filepath.Join(dir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(lf)
	}
	log.Printf("%s %s starting", AppName, AppVersion)
	ln, ok := listen()
	if !ok {
		return
	}
	plat := &winPlatform{}
	a := newApp(dir, plat)
	scale := 1.0
	if dpi, _, _ := pGetDpiForSystem.Call(); dpi > 0 {
		scale = float64(dpi) / 96
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{AutoFocus: true, DataPath: filepath.Join(dir, "webview"),
		WindowOptions: webview2.WindowOptions{Title: AppName, Width: uint(1120 * scale), Height: uint(800 * scale), IconId: 1, Center: true}})
	if w == nil {
		messageBox(AppName + " needs the Microsoft Edge WebView2 Runtime, which comes with Windows 11.\n\n" +
			"Install it from https://developer.microsoft.com/microsoft-edge/webview2/ and try again.")
		return
	}
	plat.w, plat.hwnd = w, uintptr(w.Window())
	w.SetSize(int(560*scale), int(480*scale), webview2.HintMin)
	dark, caption, text := uint32(1), uint32(0x0014100E), uint32(0x00E0DCD8)
	pDwmSetWindowAttr.Call(plat.hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)
	pDwmSetWindowAttr.Call(plat.hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	pDwmSetWindowAttr.Call(plat.hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)
	go func() { log.Println(http.Serve(ln, a.handler())) }()
	go a.scan()
	w.Navigate(fmt.Sprintf("http://127.0.0.1:%d/?t=%s", ln.Addr().(*net.TCPAddr).Port, a.token))
	w.Run()
	log.Printf("closed")
}
