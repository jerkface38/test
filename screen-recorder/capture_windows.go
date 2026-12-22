//go:build windows

package main

// Where pictures come from:
//   ddaScreen  – a whole screen through DXGI Desktop Duplication (the graphics card hands us
//                the finished desktop picture; fast even at 4K). Falls back to gdiScreen.
//   gdiScreen  – a whole screen with BitBlt (slower, works everywhere).
//   wgcWindow  – one window from the graphics card (capture_wgc_windows.go).
//   gdiWindow  – one window with PrintWindow: slower, used when wgcWindow can't be.
// Each returns a BGRA frameSrc with the mouse pointer in it; nv12.go turns that into video.
// Interface method numbers are from the mingw-w64 headers (d3d11.h, dxgi.h, dxgi1_2.h).

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	d3d11dll = windows.NewLazySystemDLL("d3d11.dll")
	dxgidll  = windows.NewLazySystemDLL("dxgi.dll")

	nD3D11CreateDevice  = d3d11dll.NewProc("D3D11CreateDevice")
	nCreateDXGIFactory1 = dxgidll.NewProc("CreateDXGIFactory1")

	gIID_IDXGIFactory1   = mustGUID("770aae78-f26f-4dba-a829-253c83d1b387")
	gIID_IDXGIOutput1    = mustGUID("00cddea8-939b-4b83-a340-a685226666cc")
	gIID_ID3D11Texture2D = mustGUID("6f15aaf2-d208-4e89-9ab4-489535d34f9c")
)

const (
	factoryEnumAdapters1 = 12
	adapterEnumOutputs   = 7
	outputGetDesc        = 7
	output1Duplicate     = 22
	duplAcquireNextFrame = 8
	duplReleaseFrame     = 14
	devCreateTexture2D   = 5
	ctxMap               = 14
	ctxUnmap             = 15
	ctxCopyResource      = 47

	dxgiErrNotFound    = 0x887A0002
	dxgiErrAccessLost  = 0x887A0026
	dxgiErrWaitTimeout = 0x887A0027
)

func dibRows(d *dib, x, y, w, h int) frameSrc {
	px := d.pixels()
	rows := make([][]byte, h)
	for i := range rows {
		o := ((y+i)*d.w + x) * 4
		rows[i] = px[o : o+w*4]
	}
	return frameSrc{rows: rows, w: w, h: h}
}

// ---------- GDI: a screen ----------

type gdiScreen struct {
	mon    rect
	screen uintptr
	d      *dib
	cursor bool
}

func newGDIScreen(mon rect, cursor bool) (*gdiScreen, error) {
	g := &gdiScreen{mon: mon, cursor: cursor}
	g.screen, _, _ = nGetDC.Call(0)
	var err error
	if g.d, err = newDIB(g.screen, int(mon.right-mon.left), int(mon.bottom-mon.top)); err != nil {
		g.close()
		return nil, err
	}
	return g, nil
}

func (g *gdiScreen) kind() string { return "GDI" }

func (g *gdiScreen) grab() (frameSrc, error) {
	m := g.mon
	nBitBlt.Call(g.d.dc, 0, 0, uintptr(g.d.w), uintptr(g.d.h), g.screen, uintptr(m.left), uintptr(m.top), 0x00CC0020|0x40000000)
	if g.cursor {
		drawCursor(g.d.dc, m.left, m.top)
	}
	nGdiFlush.Call()
	f := dibRows(g.d, 0, 0, g.d.w, g.d.h)
	f.ox, f.oy = m.left, m.top
	return f, nil
}

func (g *gdiScreen) close() {
	g.d.free()
	if g.screen != 0 {
		nReleaseDC.Call(0, g.screen)
	}
}

// ---------- GDI: one window ----------

type gdiWindow struct {
	hwnd   uintptr
	screen uintptr
	win    *dib
	last   frameSrc
	cursor bool
	small  bool
}

func (g *gdiWindow) frozen() bool { return g.small }

func newGDIWindow(hwnd uintptr, cursor bool) *gdiWindow {
	g := &gdiWindow{hwnd: hwnd, cursor: cursor}
	g.screen, _, _ = nGetDC.Call(0)
	return g
}

func (g *gdiWindow) kind() string { return "window" }

func (g *gdiWindow) grab() (frameSrc, error) {
	if r, _, _ := nIsWindow.Call(g.hwnd); r == 0 {
		return g.last, errWindowGone
	}
	r, _, _ := pIsIconic.Call(g.hwnd)
	g.small = r != 0
	if g.small && g.last.rows != nil { // minimized: keep the last picture
		return g.last, nil
	}
	wr, fr := visibleRect(g.hwnd)
	ww, wh := int(wr.right-wr.left), int(wr.bottom-wr.top)
	if ww <= 0 || wh <= 0 {
		if g.last.rows != nil {
			return g.last, nil
		}
		ww, wh = 64, 64
	}
	if g.win == nil || g.win.w != ww || g.win.h != wh {
		g.win.free()
		var err error
		if g.win, err = newDIB(g.screen, ww, wh); err != nil {
			return g.last, err
		}
	}
	if r, _, _ := nPrintWindow.Call(g.hwnd, g.win.dc, 2); r == 0 { // PW_RENDERFULLCONTENT
		nBitBlt.Call(g.win.dc, 0, 0, uintptr(ww), uintptr(wh), g.screen, uintptr(wr.left), uintptr(wr.top), 0x00CC0020|0x40000000)
	}
	if g.cursor {
		drawCursor(g.win.dc, wr.left, wr.top)
	}
	nGdiFlush.Call()
	cx, cy := int(fr.left-wr.left), int(fr.top-wr.top)
	cw, ch := int(fr.right-fr.left), int(fr.bottom-fr.top)
	if cx < 0 || cy < 0 || cw <= 0 || ch <= 0 || cx+cw > ww || cy+ch > wh {
		cx, cy, cw, ch = 0, 0, ww, wh
	}
	g.last = dibRows(g.win, cx, cy, cw, ch)
	g.last.ox, g.last.oy = wr.left+int32(cx), wr.top+int32(cy)
	return g.last, nil
}

func (g *gdiWindow) close() {
	g.win.free()
	if g.screen != 0 {
		nReleaseDC.Call(0, g.screen)
	}
}

// ---------- DXGI Desktop Duplication: a screen ----------

type dxgiOutputDesc struct {
	name     [32]uint16
	coords   rect
	attached int32
	rotation uint32
	monitor  uintptr
}

type duplFrameInfo struct {
	lastPresent, lastMouse   int64
	accumulated              uint32
	coalesced, protectedMask int32
	ptX, ptY, ptVisible      int32
	metaSize, shapeSize      uint32
}

type texture2DDesc struct {
	width, height, mips, arraySize uint32
	format                         uint32
	sampleCount, sampleQuality     uint32
	usage, bind, cpuAccess, misc   uint32
}

type mappedSubresource struct {
	data       unsafe.Pointer
	rowPitch   uint32
	depthPitch uint32
}

type ddaScreen struct {
	mon     rect
	device  uintptr
	ctx     uintptr
	output1 uintptr
	dupl    uintptr
	staging uintptr
	mapped  bool
	pitch   int
	data    unsafe.Pointer
	w, h    int
	have    bool
	cursor  *cursorCache
}

func newDDAScreen(mon rect) (*ddaScreen, error) {
	var factory uintptr
	if hr, _, _ := nCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(gIID_IDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); failed(hr) {
		return nil, hrError{"CreateDXGIFactory1", hr}
	}
	defer comRelease(factory)
	var adapter, output uintptr
	var desc dxgiOutputDesc
	for ai := 0; adapter == 0 || output == 0; ai++ {
		var a uintptr
		if hr := comCall(factory, factoryEnumAdapters1, uintptr(ai), uintptr(unsafe.Pointer(&a))); failed(hr) {
			break
		}
		for oi := 0; ; oi++ {
			var o uintptr
			if hr := comCall(a, adapterEnumOutputs, uintptr(oi), uintptr(unsafe.Pointer(&o))); failed(hr) {
				break
			}
			var d dxgiOutputDesc
			comCall(o, outputGetDesc, uintptr(unsafe.Pointer(&d)))
			if d.coords == mon && output == 0 {
				output, desc = o, d
				comCall(a, 1) // AddRef: keep this adapter
				adapter = a
			} else {
				comRelease(o)
			}
		}
		comRelease(a)
	}
	if output == 0 {
		return nil, errors.New("this screen isn't on a graphics card output DXGI can see")
	}
	defer comRelease(adapter)
	defer comRelease(output)
	if desc.rotation > 1 { // rotated screens: GDI handles those
		return nil, fmt.Errorf("screen is rotated (%d)", desc.rotation)
	}
	s := &ddaScreen{mon: mon, w: int(mon.right - mon.left), h: int(mon.bottom - mon.top), cursor: &cursorCache{}}
	var level uint32
	hr, _, _ := nD3D11CreateDevice.Call(adapter, 0, 0, 0x20, 0, 0, 7, // UNKNOWN driver (adapter given), BGRA support, SDK 7
		uintptr(unsafe.Pointer(&s.device)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&s.ctx)))
	if failed(hr) {
		return nil, hrError{"D3D11CreateDevice", hr}
	}
	if hr := comCall(output, 0, uintptr(unsafe.Pointer(gIID_IDXGIOutput1)), uintptr(unsafe.Pointer(&s.output1))); failed(hr) {
		s.close()
		return nil, hrError{"IDXGIOutput1", hr}
	}
	if err := s.duplicate(); err != nil {
		s.close()
		return nil, err
	}
	td := texture2DDesc{width: uint32(s.w), height: uint32(s.h), mips: 1, arraySize: 1, format: 87, // B8G8R8A8_UNORM
		sampleCount: 1, usage: 3, cpuAccess: 0x20000} // STAGING, CPU read
	if hr := comCall(s.device, devCreateTexture2D, uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&s.staging))); failed(hr) {
		s.close()
		return nil, hrError{"CreateTexture2D", hr}
	}
	return s, nil
}

func (s *ddaScreen) duplicate() error {
	if s.dupl != 0 {
		comRelease(s.dupl)
		s.dupl = 0
	}
	return check("DuplicateOutput", comCall(s.output1, output1Duplicate, s.device, uintptr(unsafe.Pointer(&s.dupl))))
}

func (s *ddaScreen) kind() string { return "DXGI" }

func (s *ddaScreen) grab() (frameSrc, error) {
	if s.dupl == 0 {
		return frameSrc{}, errDDALost
	}
	var info duplFrameInfo
	var res uintptr
	wait := uintptr(0)
	if !s.have {
		wait = 500 // the very first picture
	}
	hr := comCall(s.dupl, duplAcquireNextFrame, wait, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&res)))
	switch {
	case uint32(hr) == dxgiErrWaitTimeout:
		if !s.have {
			return frameSrc{}, errors.New("no picture from the screen yet")
		}
		// nothing new on screen: the last picture again (the pointer may still have moved)
	case uint32(hr) == dxgiErrAccessLost:
		// a full-screen game, a resolution change or the sign-in screen: start again
		log.Printf("desktop duplication: access lost, restarting it")
		if err := s.duplicate(); err != nil {
			return frameSrc{}, errDDALost
		}
		if !s.have {
			return frameSrc{}, errors.New("no picture from the screen yet")
		}
	case failed(hr):
		return frameSrc{}, hrError{"AcquireNextFrame", hr}
	default:
		var tex uintptr
		qhr := comCall(res, 0, uintptr(unsafe.Pointer(gIID_ID3D11Texture2D)), uintptr(unsafe.Pointer(&tex)))
		comRelease(res)
		if !failed(qhr) {
			if s.mapped {
				comCall(s.ctx, ctxUnmap, s.staging, 0)
				s.mapped = false
			}
			comCall(s.ctx, ctxCopyResource, s.staging, tex)
			comRelease(tex)
		}
		comCall(s.dupl, duplReleaseFrame)
		if failed(qhr) {
			return frameSrc{}, hrError{"frame texture", qhr}
		}
		var m mappedSubresource
		if hr := comCall(s.ctx, ctxMap, s.staging, 0, 1, 0, uintptr(unsafe.Pointer(&m))); failed(hr) { // MAP_READ
			return frameSrc{}, hrError{"Map", hr}
		}
		s.mapped, s.data, s.pitch, s.have = true, m.data, int(m.rowPitch), true
	}
	rows := make([][]byte, s.h)
	base := uintptr(s.data)
	for y := range rows {
		rows[y] = unsafe.Slice((*byte)(unsafe.Pointer(base+uintptr(y*s.pitch))), s.w*4)
	}
	src := frameSrc{rows: rows, w: s.w, h: s.h, ox: s.mon.left, oy: s.mon.top}
	if cur, x, y := s.cursor.current(); cur != nil {
		src = patchRows(src, cur, int(x-s.mon.left), int(y-s.mon.top))
	}
	return src, nil
}

func (s *ddaScreen) close() {
	if s.mapped {
		comCall(s.ctx, ctxUnmap, s.staging, 0)
	}
	for _, p := range []uintptr{s.staging, s.dupl, s.output1, s.ctx, s.device} {
		if p != 0 {
			comRelease(p)
		}
	}
}

// ---------- the mouse pointer as a picture (for Desktop Duplication) ----------

type cursorCache struct {
	mu     sync.Mutex
	handle uintptr
	img    *cursorImg
}

// current returns the pointer's picture and its screen position, or nil when it's hidden.
func (c *cursorCache) current() (*cursorImg, int32, int32) {
	ci := cursorInfo{size: uint32(unsafe.Sizeof(cursorInfo{}))}
	if r, _, _ := nGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r == 0 || ci.flags&1 == 0 || ci.hCursor == 0 {
		return nil, 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ci.hCursor != c.handle {
		c.handle = ci.hCursor
		c.img = cursorPicture(ci.hCursor)
	}
	return c.img, ci.pt.x, ci.pt.y
}

// cursorPicture draws the pointer on black and on white to get its colours and see-through
// parts, then trims it to the pixels it uses.
func cursorPicture(h uintptr) *cursorImg {
	const size = 128
	screen, _, _ := nGetDC.Call(0)
	defer nReleaseDC.Call(0, screen)
	b, err := newDIB(screen, size, size)
	if err != nil {
		return nil
	}
	defer b.free()
	w, err := newDIB(screen, size, size)
	if err != nil {
		return nil
	}
	defer w.free()
	b.black()
	nPatBlt.Call(w.dc, 0, 0, size, size, 0x00FF0062) // WHITENESS
	nDrawIconEx.Call(b.dc, 0, 0, h, 0, 0, 0, 0, 3)
	nDrawIconEx.Call(w.dc, 0, 0, h, 0, 0, 0, 0, 3)
	nGdiFlush.Call()
	var ii iconInfo
	if r, _, _ := nGetIconInfo.Call(h, uintptr(unsafe.Pointer(&ii))); r != 0 {
		if ii.hbmMask != 0 {
			pDeleteObject.Call(ii.hbmMask)
		}
		if ii.hbmColor != 0 {
			pDeleteObject.Call(ii.hbmColor)
		}
	}
	full := cursorFromTwo(b.pixels(), w.pixels(), size, size, int(ii.xHotspot), int(ii.yHotspot))
	if full == nil {
		return nil
	}
	// trim to the used area (keeps the hotspot at the top-left origin)
	mx, my := 0, 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if full.bgra[(y*size+x)*4+3] != 0 {
				if x+1 > mx {
					mx = x + 1
				}
				if y+1 > my {
					my = y + 1
				}
			}
		}
	}
	out := make([]byte, mx*my*4)
	for y := 0; y < my; y++ {
		copy(out[y*mx*4:(y+1)*mx*4], full.bgra[y*size*4:y*size*4+mx*4])
	}
	return &cursorImg{bgra: out, w: mx, h: my, hx: full.hx, hy: full.hy}
}

// newScreenCapturer prefers Desktop Duplication and falls back to GDI.
func newScreenCapturer(mon rect) capturer {
	if d, err := newDDAScreen(mon); err == nil {
		if _, err := d.grab(); err == nil {
			return d
		} else {
			log.Printf("desktop duplication gave no picture (%v); using GDI", err)
			d.close()
		}
	} else {
		log.Printf("desktop duplication not available (%v); using GDI", err)
	}
	g, err := newGDIScreen(mon, true)
	if err != nil {
		return nil
	}
	return g
}
