package main

import (
	"math"
	"testing"
	"time"
)

func solid(w, h int, r, g, b byte) frameSrc {
	buf := make([]byte, w*h*4)
	for i := 0; i < w*h; i++ {
		buf[i*4], buf[i*4+1], buf[i*4+2], buf[i*4+3] = b, g, r, 255
	}
	rows := make([][]byte, h)
	for y := range rows {
		rows[y] = buf[y*w*4 : (y+1)*w*4]
	}
	return frameSrc{rows: rows, w: w, h: h}
}

// The BT.709 limited-range values every decoder will turn back into the right colours.
func TestNV12Colours(t *testing.T) {
	cases := []struct {
		name    string
		r, g, b byte
		y, u, v int
	}{
		{"black", 0, 0, 0, 16, 128, 128},
		{"white", 255, 255, 255, 235, 128, 128},
		{"red", 255, 0, 0, 63, 102, 240},
		{"green", 0, 255, 0, 173, 42, 26},
		{"blue", 0, 0, 255, 32, 240, 118},
		{"app background", 14, 16, 20, 30, 130, 127},
	}
	for _, c := range cases {
		src := solid(64, 64, c.r, c.g, c.b)
		dst := make([]byte, nv12Size(64, 64))
		newNV12Conv(64, 64).convert(src, dst)
		y, u, v := int(dst[64*10+5]), int(dst[64*64+64*5+10]), int(dst[64*64+64*5+11])
		if abs(y-c.y) > 1 || abs(u-c.u) > 1 || abs(v-c.v) > 1 {
			t.Errorf("%s: got Y%d U%d V%d, want Y%d U%d V%d", c.name, y, u, v, c.y, c.u, c.v)
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Decoding our NV12 with the standard BT.709 formula gives back the original picture.
func TestNV12RoundTrip(t *testing.T) {
	w, h := 320, 180
	buf := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			buf[i], buf[i+1], buf[i+2] = byte(x*255/w), byte(y*255/h), byte((x+y)%256)
		}
	}
	rows := make([][]byte, h)
	for y := range rows {
		rows[y] = buf[y*w*4 : (y+1)*w*4]
	}
	dst := make([]byte, nv12Size(w, h))
	newNV12Conv(w, h).convert(frameSrc{rows: rows, w: w, h: h}, dst)
	var errSum float64
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x += 2 {
			Y := float64(dst[y*w+x]) - 16
			U := float64(dst[w*h+(y/2)*w+x]) - 128
			V := float64(dst[w*h+(y/2)*w+x+1]) - 128
			R := 1.164*Y + 1.793*V
			G := 1.164*Y - 0.213*U - 0.533*V
			B := 1.164*Y + 2.112*U
			i := (y*w + x) * 4
			errSum += math.Abs(R-float64(buf[i+2])) + math.Abs(G-float64(buf[i+1])) + math.Abs(B-float64(buf[i]))
		}
	}
	if avg := errSum / float64(w*h/4*3); avg > 4 {
		t.Fatalf("average colour error %.2f", avg)
	}
}

func TestScaleAndLetterbox(t *testing.T) {
	// 4K → 1080p: each output pixel is an exact 2×2 average
	src := solid(3840, 2160, 0, 0, 0)
	for y := 0; y < 2160; y++ {
		for x := 0; x < 3840; x += 2 {
			src.rows[y][x*4+1] = 200 // every other column green
		}
	}
	dst := make([]byte, nv12Size(1920, 1080))
	c := newNV12Conv(1920, 1080)
	c.convert(src, dst)
	if y := dst[500*1920+700]; abs(int(y)-int(16+(157*100+128)>>8)) > 1 {
		t.Fatalf("2×2 average wrong: Y=%d", y)
	}
	// a 4:3 window in a 16:9 frame: black bars left and right, picture in the middle
	win := solid(800, 600, 255, 255, 255)
	out := make([]byte, nv12Size(1280, 720))
	c2 := newNV12Conv(1280, 720)
	c2.convert(win, out)
	x, _, fw, _ := fitRect(800, 600, 1280, 720)
	if out[360*1280+x/2] != 16 || out[360*1280+x+fw/2] != 235 || out[360*1280+1279] != 16 {
		t.Fatalf("letterbox: left %d middle %d right %d", out[360*1280+x/2], out[360*1280+x+fw/2], out[360*1280+1279])
	}
	if out[1280*720+100*1280+x/2] != 128 {
		t.Fatal("bars must have neutral colour")
	}
	// switching to a different source later re-maps correctly
	c2.convert(solid(1280, 720, 255, 255, 255), out)
	if out[360*1280+10] != 235 {
		t.Fatalf("full-size source after a letterboxed one: %d", out[360*1280+10])
	}
}

func TestOutSize(t *testing.T) {
	for _, c := range [][5]int{{3840, 2160, 0, 3840, 2160}, {3840, 2160, 1080, 1920, 1080}, {3840, 2160, 1440, 2560, 1440},
		{5120, 1440, 0, 4096, 1152}, {1366, 768, 1080, 1366, 768}, {1365, 767, 0, 1364, 766}} {
		w, h := outSize(c[0], c[1], c[2])
		if w != c[3] || h != c[4] {
			t.Errorf("%v: got %dx%d", c, w, h)
		}
	}
}

func TestCursor(t *testing.T) {
	// a 2×2 pointer: solid red, half-see-through, an inverting pixel, and nothing
	black := []byte{0, 0, 255, 0, 0, 0, 128, 0, 255, 255, 255, 0, 0, 0, 0, 0}
	white := []byte{0, 0, 255, 0, 127, 127, 255, 0, 0, 0, 0, 0, 255, 255, 255, 0}
	c := cursorFromTwo(black, white, 2, 2, 0, 0)
	if c.bgra[3] != 255 || c.bgra[2] != 255 {
		t.Fatal("solid red")
	}
	if c.bgra[7] < 120 || c.bgra[7] > 135 || c.bgra[6] < 245 {
		t.Fatalf("half red: a=%d r=%d", c.bgra[7], c.bgra[6])
	}
	if c.bgra[11] != 255 || c.bgra[8] != 240 {
		t.Fatal("inverting pixel should be white")
	}
	if c.bgra[15] != 0 {
		t.Fatal("empty pixel")
	}
	src := solid(10, 10, 0, 0, 0)
	before := src.rows[5][5*4+2]
	p := patchRows(src, c, 5, 5)
	if p.rows[5][5*4+2] != 255 || src.rows[5][5*4+2] != before {
		t.Fatal("pointer must be drawn into a copy, not the source")
	}
	if &p.rows[0][0] != &src.rows[0][0] {
		t.Fatal("rows without the pointer must not be copied")
	}
	if patchRows(src, c, 50, 50).rows[5][5*4+2] != 0 {
		t.Fatal("pointer off the picture")
	}
	if s := scaleCursor(&cursorImg{bgra: make([]byte, 32*32*4), w: 32, h: 32, hx: 10, hy: 4}, 0.5); s.w != 16 || s.hx != 5 {
		t.Fatalf("scaled pointer %dx%d hot %d", s.w, s.h, s.hx)
	}
}

// How long a 4K frame takes here (2 cores); his PC has more.
func TestConvertSpeed(t *testing.T) {
	src := solid(3840, 2160, 30, 40, 50)
	for _, o := range [][2]int{{3840, 2160}, {1920, 1080}} {
		dst := make([]byte, nv12Size(o[0], o[1]))
		c := newNV12Conv(o[0], o[1])
		c.convert(src, dst)
		start := time.Now()
		for i := 0; i < 5; i++ {
			c.convert(src, dst)
		}
		t.Logf("4K → %dx%d: %.1f ms per frame on %d cores", o[0], o[1], float64(time.Since(start).Milliseconds())/5, c.workers)
	}
}
