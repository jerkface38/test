package main

// Turning captured BGRA pictures into NV12 (the format video encoders take), on all CPU
// cores, with scaling and letterboxing. Doing this ourselves replaces Windows' own
// converter, which at 4K was too slow and made Windows repeat frames to keep up.
// Colours: BT.709, limited range (16–235), what players expect for HD and 4K video.

import (
	"math"
	"runtime"
	"sync"
)

// frameSrc is a BGRA picture given row by row (rows may come from a mapped GPU texture,
// a GDI bitmap, or a patched copy where the mouse pointer was drawn in).
type frameSrc struct {
	rows   [][]byte // each row: w*4 bytes, B G R A
	w, h   int
	ox, oy int32 // where its top-left is on the desktop
}

// fitRect places a w×h picture in an ow×oh frame, keeping its shape, centred, all even.
func fitRect(w, h, ow, oh int) (x, y, fw, fh int) {
	if w <= 0 || h <= 0 {
		return 0, 0, ow, oh
	}
	if w*oh > h*ow { // wider than the frame
		fw = ow
		fh = (h*ow/w + 1) &^ 1
	} else {
		fh = oh
		fw = (w*oh/h + 1) &^ 1
	}
	if fw > ow {
		fw = ow
	}
	if fh > oh {
		fh = oh
	}
	if fw < 2 {
		fw = 2
	}
	if fh < 2 {
		fh = 2
	}
	x = ((ow - fw) / 2) &^ 1
	y = ((oh - fh) / 2) &^ 1
	return
}

// outSize picks the video size for a w×h source: at most maxH tall (0 = full size), and
// within what encoders accept (4096×2304), all even.
func outSize(w, h, maxH int) (int, int) {
	if maxH > 0 && h > maxH {
		w, h = w*maxH/h, maxH
	}
	return evenFit(w, h)
}

const maxFrameW, maxFrameH = 4096, 2304

func evenFit(w, h int) (int, int) {
	if w > maxFrameW || h > maxFrameH {
		s := float64(maxFrameW) / float64(w)
		if t := float64(maxFrameH) / float64(h); t < s {
			s = t
		}
		w, h = int(float64(w)*s), int(float64(h)*s)
	}
	w, h = w&^1, h&^1
	if w < 64 {
		w = 64
	}
	if h < 64 {
		h = 64
	}
	return w, h
}

type nv12Conv struct {
	ow, oh  int
	workers int
	// cached column maps for the last source size / placement
	key [6]int
	xs  []int32 // for each output column: first source column
	xn  []int32 // number of source columns averaged (≥1)
	ys  []int32
	yn  []int32
}

func newNV12Conv(ow, oh int) *nv12Conv {
	n := runtime.NumCPU()
	if n > 16 {
		n = 16
	}
	if n < 1 {
		n = 1
	}
	return &nv12Conv{ow: ow, oh: oh, workers: n}
}

func nv12Size(w, h int) int { return w*h + w*h/2 }

// boxMap says, for each of n output pixels, which source pixels [start, start+count) it
// averages. Shrinking averages a box (2× → exact 2×2); growing repeats the nearest one.
func boxMap(src, n int) ([]int32, []int32) {
	s, c := make([]int32, n), make([]int32, n)
	for i := 0; i < n; i++ {
		a := i * src / n
		b := (i + 1) * src / n
		if b <= a {
			b = a + 1
		}
		if b > src {
			b = src
		}
		if a >= src {
			a = src - 1
		}
		s[i], c[i] = int32(a), int32(b-a)
	}
	return s, c
}

// convert writes src into dst (an ow×oh NV12 frame), fitted and centred.
func (c *nv12Conv) convert(src frameSrc, dst []byte) {
	fx, fy, fw, fh := fitRect(src.w, src.h, c.ow, c.oh)
	key := [6]int{src.w, src.h, fx, fy, fw, fh}
	if key != c.key {
		c.key = key
		c.xs, c.xn = boxMap(src.w, fw)
		c.ys, c.yn = boxMap(src.h, fh)
	}
	ow, oh := c.ow, c.oh
	yPlane, uv := dst[:ow*oh], dst[ow*oh:]
	if fw != ow || fh != oh {
		for i := range yPlane {
			yPlane[i] = 16
		}
		for i := range uv {
			uv[i] = 128
		}
	}
	// Each worker does a band of row pairs.
	pairs := fh / 2
	var wg sync.WaitGroup
	per := (pairs + c.workers - 1) / c.workers
	for w := 0; w < c.workers; w++ {
		p0, p1 := w*per, (w+1)*per
		if p1 > pairs {
			p1 = pairs
		}
		if p0 >= p1 {
			break
		}
		wg.Add(1)
		go func(p0, p1 int) {
			defer wg.Done()
			c.band(src, yPlane, uv, fx, fy, fw, p0, p1)
		}(p0, p1)
	}
	wg.Wait()
}

// convertView is convert for a part of the picture, enlarged to fill the same place.
func (c *nv12Conv) convertView(src frameSrc, v viewRect, dst []byte) {
	if v.w >= float64(src.w)-0.01 {
		c.convert(src, dst)
		return
	}
	fx, fy, fw, fh := fitRect(src.w, src.h, c.ow, c.oh)
	ow, oh := c.ow, c.oh
	yPlane, uv := dst[:ow*oh], dst[ow*oh:]
	if fw != ow || fh != oh {
		for i := range yPlane {
			yPlane[i] = 16
		}
		for i := range uv {
			uv[i] = 128
		}
	}
	// Smooth sampling between pixels, so slow movement glides. When the picture is still
	// being shrunk, two samples per direction keep thin lines from flickering.
	taps := 1
	if v.w/float64(fw) > 1.05 {
		taps = 2
	}
	n := fw * taps
	xi, xf := make([]int32, n), make([]int32, n)
	for i := range xi {
		p := v.x + (float64(i)+0.5)*v.w/float64(n) - 0.5
		p = math.Max(0, math.Min(p, float64(src.w)-1.001))
		xi[i], xf[i] = int32(p)*4, int32((p-math.Floor(p))*256)
	}
	pairs := fh / 2
	per := (pairs + c.workers - 1) / c.workers
	var wg sync.WaitGroup
	for w := 0; w*per < pairs; w++ {
		wg.Add(1)
		go func(p0, p1 int) {
			defer wg.Done()
			rgb := make([]int32, fw*6)
			for p := p0; p < p1; p++ {
				clear(rgb)
				for r := 0; r < 2; r++ {
					row := rgb[r*fw*3 : (r+1)*fw*3]
					for ty := 0; ty < taps; ty++ {
						sy := v.y + (float64((p*2+r)*taps+ty)+0.5)*v.h/float64(fh*taps) - 0.5
						sy = math.Max(0, math.Min(sy, float64(src.h)-1.001))
						iy := int(sy)
						ay := int32((sy - float64(iy)) * 256)
						a, b := src.rows[iy], src.rows[iy+1]
						for i := 0; i < n; i++ {
							q, ax := xi[i], xf[i]
							s, t := a[q:q+8:q+8], b[q:q+8:q+8]
							w00, w01, w10, w11 := (256-ax)*(256-ay), ax*(256-ay), (256-ax)*ay, ax*ay
							o := row[i/taps*3 : i/taps*3+3 : i/taps*3+3]
							o[0] += (int32(s[2])*w00 + int32(s[6])*w01 + int32(t[2])*w10 + int32(t[6])*w11) >> 16
							o[1] += (int32(s[1])*w00 + int32(s[5])*w01 + int32(t[1])*w10 + int32(t[5])*w11) >> 16
							o[2] += (int32(s[0])*w00 + int32(s[4])*w01 + int32(t[0])*w10 + int32(t[4])*w11) >> 16
						}
					}
				}
				if taps == 2 {
					for i := range rgb {
						rgb[i] = (rgb[i] + 2) >> 2
					}
				}
				putRows(rgb, yPlane, uv, ow, fx, fy, fw, p)
			}
		}(w*per, min(pairs, (w+1)*per))
	}
	wg.Wait()
}

func (c *nv12Conv) band(src frameSrc, yPlane, uv []byte, fx, fy, fw, p0, p1 int) {
	ow := c.ow
	rgb := make([]int32, fw*3*2) // two output rows of averaged R,G,B
	same := src.w == fw && src.h == 2*len(c.ys)/2 && len(c.ys) == src.h
	for p := p0; p < p1; p++ {
		for r := 0; r < 2; r++ {
			oy := p*2 + r
			row := rgb[r*fw*3 : (r+1)*fw*3]
			if same {
				s := src.rows[oy]
				for x := 0; x < fw; x++ {
					row[x*3] = int32(s[x*4+2])
					row[x*3+1] = int32(s[x*4+1])
					row[x*3+2] = int32(s[x*4])
				}
				continue
			}
			ys, yn := int(c.ys[oy]), int(c.yn[oy])
			for x := 0; x < fw; x++ {
				xs, xn := int(c.xs[x]), int(c.xn[x])
				var sr, sg, sb int32
				for yy := ys; yy < ys+yn; yy++ {
					s := src.rows[yy][xs*4 : (xs+xn)*4]
					for i := 0; i < len(s); i += 4 {
						sb += int32(s[i])
						sg += int32(s[i+1])
						sr += int32(s[i+2])
					}
				}
				n := int32(xn * yn)
				row[x*3] = (sr + n/2) / n
				row[x*3+1] = (sg + n/2) / n
				row[x*3+2] = (sb + n/2) / n
			}
		}
		putRows(rgb, yPlane, uv, ow, fx, fy, fw, p)
	}
}

// putRows writes two rows of averaged R, G, B as NV12.
func putRows(rgb []int32, yPlane, uv []byte, ow, fx, fy, fw, p int) {
	// Y for both rows
	for r := 0; r < 2; r++ {
		row := rgb[r*fw*3 : (r+1)*fw*3]
		out := yPlane[(fy+p*2+r)*ow+fx : (fy+p*2+r)*ow+fx+fw]
		for x := 0; x < fw; x++ {
			R, G, B := row[x*3], row[x*3+1], row[x*3+2]
			out[x] = byte(16 + (47*R+157*G+16*B+128)>>8)
		}
	}
	// U and V from each 2×2 block
	uvRow := uv[(fy/2+p)*ow+fx : (fy/2+p)*ow+fx+fw]
	a, b := rgb[:fw*3], rgb[fw*3:]
	for x := 0; x < fw; x += 2 {
		i := x * 3
		R := (a[i] + a[i+3] + b[i] + b[i+3] + 2) >> 2
		G := (a[i+1] + a[i+4] + b[i+1] + b[i+4] + 2) >> 2
		B := (a[i+2] + a[i+5] + b[i+2] + b[i+5] + 2) >> 2
		U := 128 + (-26*R-87*G+113*B+128)>>8
		V := 128 + (113*R-102*G-11*B+128)>>8
		uvRow[x] = clamp8(U)
		uvRow[x+1] = clamp8(V)
	}
}

func clamp8(v int32) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// ---------- the mouse pointer drawn into a picture ----------

type cursorImg struct {
	bgra   []byte // premultiplied-free BGRA with alpha
	w, h   int
	hx, hy int // hotspot
}

// patchRows returns src with the pointer drawn in at (px, py) (the pointer's screen
// position relative to the picture). Only the rows it touches are copied.
func patchRows(src frameSrc, cur *cursorImg, px, py int) frameSrc {
	if cur == nil {
		return src
	}
	x0, y0 := px-cur.hx, py-cur.hy
	if x0 >= src.w || y0 >= src.h || x0+cur.w <= 0 || y0+cur.h <= 0 {
		return src
	}
	rows := make([][]byte, len(src.rows))
	copy(rows, src.rows)
	for cy := 0; cy < cur.h; cy++ {
		y := y0 + cy
		if y < 0 || y >= src.h {
			continue
		}
		row := append([]byte(nil), rows[y]...)
		for cx := 0; cx < cur.w; cx++ {
			x := x0 + cx
			if x < 0 || x >= src.w {
				continue
			}
			p := cur.bgra[(cy*cur.w+cx)*4:]
			a := int(p[3])
			if a == 0 {
				continue
			}
			d := row[x*4:]
			for k := 0; k < 3; k++ {
				d[k] = byte((int(p[k])*a + int(d[k])*(255-a) + 127) / 255)
			}
		}
		rows[y] = row
	}
	src.rows = rows
	return src
}

// cursorFromTwo builds a pointer picture from the same pointer drawn on black and on white:
// where they agree it's solid, where white shows through it's see-through, and pixels that
// flip (the text I-beam "inverts" what's under it) are drawn white.
func cursorFromTwo(onBlack, onWhite []byte, w, h, hx, hy int) *cursorImg {
	out := make([]byte, w*h*4)
	any := false
	for i := 0; i < w*h; i++ {
		b, wh := onBlack[i*4:i*4+4], onWhite[i*4:i*4+4]
		diff := int(wh[1]) - int(b[1])
		switch {
		case diff < 0: // inverted pixel
			out[i*4], out[i*4+1], out[i*4+2], out[i*4+3] = 240, 240, 240, 255
			any = true
		case diff >= 255: // nothing here
		default:
			a := 255 - diff
			for k := 0; k < 3; k++ {
				v := int(b[k]) * 255 / a
				if v > 255 {
					v = 255
				}
				out[i*4+k] = byte(v)
			}
			out[i*4+3] = byte(a)
			any = true
		}
	}
	if !any {
		return nil
	}
	return &cursorImg{bgra: out, w: w, h: h, hx: hx, hy: hy}
}

// scaleCursor makes the pointer smaller in step with a smaller video (nearest pixel).
func scaleCursor(c *cursorImg, s float64) *cursorImg {
	if c == nil || s >= 0.99 {
		return c
	}
	w, h := int(float64(c.w)*s+0.5), int(float64(c.h)*s+0.5)
	if w < 8 || h < 8 {
		return c
	}
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		sy := y * c.h / h
		for x := 0; x < w; x++ {
			sx := x * c.w / w
			copy(out[(y*w+x)*4:(y*w+x)*4+4], c.bgra[(sy*c.w+sx)*4:])
		}
	}
	return &cursorImg{bgra: out, w: w, h: h, hx: int(float64(c.hx) * s), hy: int(float64(c.hy) * s)}
}
