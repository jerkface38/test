package main

// Picture effects: zooming in where you click, part of a screen, covering private windows,
// and the webcam in a corner.

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- zoom ----------

// zoomer moves the view: in on a click, along with the pointer, and back out after a while.
type zoomer struct {
	max        float64 // 0 or 1 = off
	z, cx, cy  float64
	vz, vx, vy float64
	tx, ty     float64
	in         bool
	idle       float64 // seconds since the last click or typing
}

const zoomStay = 3.0 // seconds without clicks or typing before it goes back out

func (z *zoomer) reset() { *z = zoomer{max: z.max, z: 1} }

func (z *zoomer) step(f frameSrc, p pointerState, dt float64) {
	w, h := float64(f.w), float64(f.h)
	px, py := float64(p.x-f.ox), float64(p.y-f.oy)
	inside := px >= 0 && py >= 0 && px < w && py < h
	if z.z <= 1.0001 && !z.in {
		z.cx, z.cy, z.vx, z.vy = w/2, h/2, 0, 0
	}
	z.idle += dt
	if p.click && inside {
		z.in, z.idle, z.tx, z.ty = true, 0, px, py
	}
	if p.typing && z.in {
		z.idle = 0
	}
	if z.idle > zoomStay {
		z.in = false
	}
	goal := 1.0
	if z.in {
		goal = z.max
		if inside { // follow the pointer only when it nears the edge of the view
			bx, by := w/z.max*0.32, h/z.max*0.32
			z.tx = math.Max(math.Min(z.tx, px+bx), px-bx)
			z.ty = math.Max(math.Min(z.ty, py+by), py-by)
		}
	} else {
		z.tx, z.ty = w/2, h/2
	}
	// Springs that settle without overshooting.
	spring := func(x, v *float64, to, speed float64) {
		for n := 0; n < 4; n++ {
			d := dt / 4
			*v += (speed*speed*(to-*x) - 2*speed**v) * d
			*x += *v * d
		}
	}
	spring(&z.z, &z.vz, goal, 6)
	spring(&z.cx, &z.vx, z.tx, 7)
	spring(&z.cy, &z.vy, z.ty, 7)
	z.z = math.Max(1, math.Min(z.z, math.Max(1, z.max)))
	if !z.in && z.z < 1.002 {
		z.z, z.vz = 1, 0
	}
}

type viewRect struct{ x, y, w, h float64 }

func (z *zoomer) view(f frameSrc) viewRect {
	w, h := float64(f.w), float64(f.h)
	if z.max <= 1 || z.z <= 1.0001 {
		return viewRect{0, 0, w, h}
	}
	v := viewRect{w: w / z.z, h: h / z.z}
	v.x = math.Max(0, math.Min(z.cx-v.w/2, w-v.w))
	v.y = math.Max(0, math.Min(z.cy-v.h/2, h-v.h))
	return v
}

// ---------- part of a screen ----------

// cropCap shows just a part of another picture source.
type cropCap struct {
	capturer
	x, y, w, h int
}

func (c *cropCap) grab() (frameSrc, error) {
	f, err := c.capturer.grab()
	if err != nil {
		return f, err
	}
	x, y := min(c.x, f.w-16), min(c.y, f.h-16)
	w, h := min(c.w, f.w-x), min(c.h, f.h-y)
	rows := make([][]byte, h)
	for i := range rows {
		rows[i] = f.rows[y+i][x*4 : (x+w)*4]
	}
	return frameSrc{rows: rows, w: w, h: h, ox: f.ox + int32(x), oy: f.oy + int32(y)}, nil
}

// parseRegion reads "region:<screen>:<x>:<y>:<w>:<h>" (pixels on that screen).
func parseRegion(id string) (screen string, x, y, w, h int, err error) {
	p := strings.Split(id, ":")
	bad := errors.New("choose a part of the screen first")
	if len(p) != 6 || p[0] != "region" {
		return "", 0, 0, 0, 0, bad
	}
	var n [5]int
	for i := range n {
		if n[i], err = strconv.Atoi(p[i+1]); err != nil || n[i] < 0 {
			return "", 0, 0, 0, 0, bad
		}
	}
	if n[3] < 32 || n[4] < 32 {
		return "", 0, 0, 0, 0, errors.New("that part of the screen is too small")
	}
	return "screen:" + p[1], n[1], n[2], n[3], n[4], nil
}

// ---------- private windows ----------

// coverRects paints dark boxes over parts of the picture (screen coordinates). It works on a
// copy of the rows it touches.
func coverRects(f frameSrc, rs []rect) frameSrc {
	if len(rs) == 0 {
		return f
	}
	rows := append([][]byte(nil), f.rows...)
	copied := make([]bool, len(rows))
	for _, r := range rs {
		x0, x1 := max(0, int(r.left-f.ox)), min(f.w, int(r.right-f.ox))
		y0, y1 := max(0, int(r.top-f.oy)), min(f.h, int(r.bottom-f.oy))
		if x0 >= x1 {
			continue
		}
		for y := y0; y < y1; y++ {
			if !copied[y] {
				rows[y], copied[y] = append([]byte(nil), rows[y][:f.w*4]...), true
			}
			line := rows[y][x0*4 : x1*4]
			for i := 0; i < len(line); i += 4 {
				line[i], line[i+1], line[i+2] = 41, 32, 28
			}
		}
	}
	f.rows = rows
	return f
}

func (a rect) empty() bool { return a.left >= a.right || a.top >= a.bottom }

func (a rect) and(b rect) rect {
	return rect{max(a.left, b.left), max(a.top, b.top), min(a.right, b.right), min(a.bottom, b.bottom)}
}

// minus is what is left of a when b covers part of it.
func (a rect) minus(b rect) []rect {
	c := a.and(b)
	if c.empty() {
		return []rect{a}
	}
	var out []rect
	for _, r := range []rect{{a.left, a.top, a.right, c.top}, {a.left, c.bottom, a.right, a.bottom},
		{a.left, c.top, c.left, c.bottom}, {c.right, c.top, a.right, c.bottom}} {
		if !r.empty() {
			out = append(out, r)
		}
	}
	return out
}

type deskWindow struct {
	r       rect
	private bool
	solid   bool // hides what is behind it
}

// visiblePrivate works out which parts of private windows can be seen. wins is front to back.
func visiblePrivate(wins []deskWindow, area rect) []rect {
	var out, front []rect
	for _, w := range wins {
		r := w.r.and(area)
		if r.empty() {
			continue
		}
		if w.private {
			parts := []rect{r}
			for _, c := range front {
				var next []rect
				for _, p := range parts {
					next = append(next, p.minus(c)...)
				}
				parts = next
			}
			out = append(out, parts...)
		}
		if w.solid || w.private {
			front = append(front, r)
		}
	}
	return out
}

// ---------- webcam ----------

type camFrame struct {
	rgba []byte
	w, h int
	at   time.Time
}

type camOverlay struct {
	latest atomic.Pointer[camFrame]
	mu     sync.Mutex
	corner string  // tl tr bl br
	size   float64 // height as a share of the video's
	round  bool
}

func (c *camOverlay) set(corner, size, shape string) {
	c.mu.Lock()
	c.corner, c.round = corner, shape != "box"
	c.size = map[string]float64{"small": 0.17, "large": 0.36, "huge": 0.5}[size]
	if c.size == 0 {
		c.size = 0.25
	}
	c.mu.Unlock()
}

func (c *camOverlay) put(rgba []byte, w, h int) {
	c.latest.Store(&camFrame{rgba, w, h, time.Now()})
}

// draw puts the newest webcam picture onto an NV12 frame. Nothing when it has stopped.
func (c *camOverlay) draw(dst []byte, ow, oh int) {
	f := c.latest.Load()
	if f == nil || time.Since(f.at) > 2*time.Second {
		return
	}
	c.mu.Lock()
	corner, round, size := c.corner, c.round, c.size
	c.mu.Unlock()
	h := int(float64(oh)*size) &^ 1
	w, sx, sy, sw, sh := h, 0, 0, f.w, f.h
	if round { // the middle square of the camera picture
		s := min(f.w, f.h)
		sx, sy, sw, sh = (f.w-s)/2, (f.h-s)/2, s, s
	} else {
		w = h * f.w / f.h &^ 1
	}
	gap := (oh / 36) &^ 1
	x0, y0 := ow-w-gap, oh-h-gap
	if strings.HasSuffix(corner, "l") {
		x0 = gap
	}
	if strings.HasPrefix(corner, "t") {
		y0 = gap
	}
	x0, y0 = x0&^1, y0&^1
	if x0 < 0 || y0 < 0 {
		return
	}
	rad, corn := float64(h)/2, float64(h)*0.06
	alpha := func(x, y int) int32 {
		dx, dy := float64(x)+0.5, float64(y)+0.5
		var d float64 // distance inside the edge
		if round {
			d = rad - math.Hypot(dx-rad, dy-rad)
		} else {
			ex := math.Max(corn-math.Min(dx, float64(w)-dx), 0)
			ey := math.Max(corn-math.Min(dy, float64(h)-dy), 0)
			d = corn - math.Hypot(ex, ey)
		}
		return int32(math.Max(0, math.Min(1, d)) * 256)
	}
	px := func(x, y int) (int32, int32, int32) {
		fx, fy := (float64(x)+0.5)*float64(sw)/float64(w)-0.5, (float64(y)+0.5)*float64(sh)/float64(h)-0.5
		fx, fy = math.Max(0, math.Min(fx, float64(sw-1))), math.Max(0, math.Min(fy, float64(sh-1)))
		ix, iy := min(int(fx), sw-2), min(int(fy), sh-2)
		ax, ay := int32((fx-float64(ix))*256), int32((fy-float64(iy))*256)
		i := ((sy+iy)*f.w + sx + ix) * 4
		j := i + f.w*4
		var o [3]int32
		for k := range o {
			t := int32(f.rgba[i+k])*(256-ax) + int32(f.rgba[i+4+k])*ax
			b := int32(f.rgba[j+k])*(256-ax) + int32(f.rgba[j+4+k])*ax
			o[k] = (t*(256-ay) + b*ay) >> 16
		}
		return o[0], o[1], o[2]
	}
	mix := func(d *byte, v, a int32) { *d = clamp8((int32(*d)*(256-a) + v*a) >> 8) }
	uv := dst[ow*oh:]
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := alpha(x, y)
			if a == 0 {
				continue
			}
			r, g, b := px(x, y)
			mix(&dst[(y0+y)*ow+x0+x], 16+(47*r+157*g+16*b+128)>>8, a)
			if x&1 == 0 && y&1 == 0 {
				i := (y0+y)/2*ow + x0 + x
				mix(&uv[i], 128+(-26*r-87*g+113*b+128)>>8, a)
				mix(&uv[i+1], 128+(113*r-102*g-11*b+128)>>8, a)
			}
		}
	}
}
