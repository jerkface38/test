//go:build !windows

package main

import (
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inStep decodes a video and checks, picture by picture, that the white flash and the beep
// come together. It returns the number of pictures and flashes.
func inStep(t *testing.T, path string) (int, int) {
	t.Helper()
	v, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-fps_mode", "passthrough", "-vf", "crop=iw:4:0:0,scale=1:1,format=gray", "-f", "rawvideo", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a:0", "-af", "highpass=f=800,highpass=f=800", "-ac", "1", "-ar", "48000", "-f", "s16le", "-").Output()
	pts := ptsOf(t, path, "v")
	if len(pts) != len(v) {
		t.Fatalf("%d times for %d pictures", len(pts), len(v))
	}
	bad, flashes := 0, 0
	white := func(i int) bool { return i >= 0 && i < len(v) && v[i] > 140 }
	beep := func(sec float64) bool {
		at, e := int(sec*48000), 0.0
		for k := at - 240; k < at+240; k++ {
			if k >= 0 && k*2+1 < len(a) {
				e += math.Abs(float64(int16(uint16(a[k*2]) | uint16(a[k*2+1])<<8)))
			}
		}
		return e/480 > 1200
	}
	for i := range v {
		if white(i) && !white(i-1) {
			flashes++
		}
		mid := pts[i] + 0.5/30
		near := beep(mid) || beep(mid-0.03) || beep(mid+0.03)
		if white(i) && !near || beep(mid) && !white(i) && !white(i-1) && !white(i+1) {
			bad++
		}
	}
	if bad > 1 { // more than one picture (33 ms) apart
		t.Errorf("%s: sound and picture disagree in %d of %d pictures (%d flashes)", filepath.Base(path), bad, len(v), flashes)
	}
	if o, _ := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0", "-f", "null", "-").CombinedOutput(); len(o) > 0 {
		t.Errorf("doesn't play cleanly: %s", o)
	}
	return len(v), flashes
}

func startFake(t *testing.T, o NativeOpts) (*rec, *fakeBackend, string) {
	dir := t.TempDir()
	o.Path = filepath.Join(dir, "out.mp4")
	o.TempDir = filepath.Join(dir, "parts")
	os.MkdirAll(o.TempDir, 0o755)
	if o.Source == "" {
		o.Source = "screen:1"
	}
	o.FPS, o.Quality, o.VoiceHold = 30, "standard", 1
	b := &fakeBackend{t0: time.Now(), talk: func(s float64) bool { return math.Mod(s, 4) >= 2 }}
	r, err := startRec(b, o)
	if err != nil {
		t.Fatal(err)
	}
	return r.(*rec), b, dir
}

func (b *fakeBackend) until(s float64) { time.Sleep(time.Until(b.t0.Add(time.Duration(s * 1e9)))) }

func finish(t *testing.T, r *rec, dir string) float64 {
	t.Helper()
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "parts")); len(left) > 0 {
		t.Errorf("%d working files left behind", len(left))
	}
	sec, err := mp4Seconds(r.opts.Path)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(sec-r.Status().Seconds) > 0.06 {
		t.Errorf("file is %.2f s, status says %.2f", sec, r.Status().Seconds)
	}
	return sec
}

func TestRecPlain(t *testing.T) {
	t.Parallel()
	r, b, dir := startFake(t, NativeOpts{System: true, Mic: true})
	b.until(5.5)
	sec := finish(t, r, dir)
	n, fl := inStep(t, r.opts.Path)
	t.Logf("%.2f s, %d pictures, %d flashes", sec, n, fl)
	if sec < 5 || sec > 5.8 {
		t.Errorf("length %.2f", sec)
	}
}

func TestRecMessUp(t *testing.T) {
	t.Parallel()
	r, b, dir := startFake(t, NativeOpts{System: true, Mic: true, Tracks: true, Zoom: 2})
	b.until(8.5) // takes began at 2 and 6
	g1, err := r.MessUp()
	if err != nil || g1 < 2.2 || g1 > 3.1 {
		t.Fatalf("first: %.2f %v", g1, err)
	}
	b.until(9.6) // nothing new said: one more take back
	g2, err := r.MessUp()
	if err != nil || g2 < 4.3 || g2 > 5.6 {
		t.Fatalf("second: %.2f %v", g2, err)
	}
	b.until(13.5) // take at 10
	if st := r.Status(); st.Seconds < 4.7 || st.Seconds > 6.2 || st.Cuts != 2 {
		t.Errorf("shows %.2f s, %d cuts", st.Seconds, st.Cuts)
	}
	if g, err := r.MessUp(); err != nil || g < 3 || g > 4.2 {
		t.Fatalf("third: %.2f %v", g, err)
	}
	time.Sleep(700 * time.Millisecond)
	before := r.Status().Seconds
	if err := r.PutBack(); err != nil {
		t.Fatal(err)
	}
	if d := r.Status().Seconds - before; d < 3 || d > 5 {
		t.Errorf("put back %.2f s", d)
	}
	b.until(15.5)
	sec := finish(t, r, dir)
	n, fl := inStep(t, r.opts.Path)
	t.Logf("cuts of %.1f and %.1f s; %.2f s left, %d pictures, %d flashes", g1, g2, sec, n, fl)
	if sec < 6.4 || sec > 8.2 {
		t.Errorf("length %.2f", sec)
	}
	o, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type:stream_tags=handler_name", "-of", "csv=p=0", r.opts.Path).Output()
	if strings.Count(string(o), "audio") != 3 || !strings.Contains(string(o), "Microphone") {
		t.Errorf("tracks: %s", o)
	}
	// the microphone track has the voice and no beep; the computer track the other way round
	for i, want := range []string{"", "mic", "sys"} {
		if want == "" {
			continue
		}
		vol := func(f string) float64 {
			o, _ := exec.Command("ffmpeg", "-i", r.opts.Path, "-map", "0:a:"+string(rune('0'+i)), "-af", f+",volumedetect", "-f", "null", "-").CombinedOutput()
			s := string(o)
			s = s[strings.Index(s, "mean_volume: ")+13:]
			var v float64
			for _, x := range strings.Fields(s)[:1] {
				v = atof(x)
			}
			return v
		}
		voice, beep := vol("lowpass=f=300,lowpass=f=300"), vol("highpass=f=800,highpass=f=800")
		if (want == "mic") != (voice > beep) {
			t.Errorf("%s track: voice %.0f dB, beep %.0f dB", want, voice, beep)
		}
	}
}

func TestRecVoiceFastRegion(t *testing.T) {
	t.Parallel()
	r, b, dir := startFake(t, NativeOpts{Source: "region:1:200:100:1600:900", System: true, Mic: true, VoiceOnly: true, VoiceFast: 8, Denoise: true, Private: []string{"x"}})
	b.until(9.2) // talks 2–4 and 6–8, then quiet
	g, err := r.MessUp()
	if err != nil {
		t.Fatal(err)
	}
	b.until(14.5) // talks 10–12
	sec := finish(t, r, dir)
	// kept: 0.7+2+1 s, 1 s of fast, and again 0.7+2+1 plus fast
	if sec < 7 || sec > 9.6 {
		t.Errorf("length %.2f (threw away %.2f)", sec, g)
	}
	p := ptsOf(t, r.opts.Path, "v")
	for i := 1; i < len(p); i++ {
		if d := p[i] - p[i-1]; d < 0.03 || d > 1 {
			t.Errorf("gap of %.3f at %.2f", d, p[i])
		}
	}
	o, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=width,height", "-of", "csv=p=0", r.opts.Path).Output()
	if strings.TrimSpace(string(o)) != "400,224" {
		t.Errorf("size %s", o)
	}
	t.Logf("%.2f s, threw away %.2f", sec, g)
}

func TestRecReplay(t *testing.T) {
	t.Parallel()
	r, b, dir := startFake(t, NativeOpts{System: true, Replay: 4})
	b.until(4)
	r.nextPart() // as happens every 45 s
	b.until(7.5)
	for i, at := range []float64{7.5, 12} {
		b.until(at)
		out := filepath.Join(dir, "last"+string(rune('0'+i))+".mp4")
		sec, err := r.SaveLast(out)
		if err != nil || sec < 3.9 || sec > 5.2 {
			t.Fatalf("last seconds: %.2f %v", sec, err)
		}
		n, fl := inStep(t, out)
		t.Logf("saved %.2f s, %d pictures, %d flashes", sec, n, fl)
	}
	r.Stop()
	if _, err := os.Stat(r.opts.Path); err == nil {
		t.Error("the working file is still there")
	}
}

func TestRecEverythingCut(t *testing.T) {
	t.Parallel()
	r, b, _ := startFake(t, NativeOpts{System: true})
	b.until(2)
	if g, err := r.MessUp(); err != nil || g < 1.5 {
		t.Fatal(g, err)
	}
	if err := r.Stop(); err != errNothingLeft {
		t.Fatalf("got %v", err)
	}
}

func TestZoom(t *testing.T) {
	f := frameSrc{w: 3840, h: 2160, ox: 100}
	z := &zoomer{max: 2, z: 1}
	p := pointerState{x: 3100, y: 500, click: true}
	var last viewRect
	for i := 0; i < 60; i++ { // 2 s
		z.step(f, p, 1.0/30)
		p.click = false
		v := z.view(f)
		if i > 0 && (math.Abs(v.x-last.x) > 260 || v.w > last.w+0.01) {
			t.Fatalf("jumpy at %d: %+v after %+v", i, v, last)
		}
		last = v
	}
	if math.Abs(last.w-1920) > 8 || last.x > 3000 || last.x+last.w < 3000 || last.y > 500 {
		t.Fatalf("not zoomed on the click: %+v", last)
	}
	p.x, p.y = 200, 2100 // the pointer moves away: the view follows
	for i := 0; i < 28; i++ {
		z.step(f, p, 1.0/30)
	}
	if v := z.view(f); v.x > 150 || v.y+v.h < 2100 {
		t.Fatalf("didn't follow: %+v", v)
	}
	for i := 0; i < 150; i++ {
		z.step(f, p, 1.0/30)
	}
	if v := z.view(f); v.w != 3840 {
		t.Fatalf("didn't go back out: %+v", v)
	}
	// the picture of the view is right: the left half black, the right half white
	src := solid(640, 360, 0, 0, 0)
	for y := range src.rows {
		for x := 320 * 4; x < 640*4; x++ {
			src.rows[y][x] = 255
		}
	}
	for _, s := range [][2]int{{640, 360}, {320, 180}} {
		c := newNV12Conv(s[0], s[1])
		dst := make([]byte, nv12Size(s[0], s[1]))
		c.convertView(src, viewRect{240, 90, 320, 180}, dst) // the edge is a quarter in
		row := dst[s[0]*s[1]/2:]
		if row[s[0]/4-3] != 16 || row[s[0]/4+3] < 234 {
			t.Fatalf("%v: %d %d", s, row[s[0]/4-3], row[s[0]/4+3])
		}
	}
	src = solid(3840, 2160, 9, 9, 9)
	c := newNV12Conv(3840, 2160)
	dst := make([]byte, nv12Size(3840, 2160))
	t0 := time.Now()
	for i := 0; i < 4; i++ {
		c.convertView(src, viewRect{100.3, 50.7, 1920, 1080}, dst)
	}
	t.Logf("zoomed 4K picture: %d ms on %d cores", time.Since(t0).Milliseconds()/4, c.workers)
}

func TestPrivate(t *testing.T) {
	area := rect{0, 0, 1000, 1000}
	wins := []deskWindow{{r: rect{0, 0, 300, 300}, solid: true}, {r: rect{100, 100, 500, 500}, private: true}, {r: area, solid: true}, {r: rect{600, 600, 700, 700}, private: true}}
	got := visiblePrivate(wins, area)
	n := int32(0)
	for _, r := range got {
		n += (r.right - r.left) * (r.bottom - r.top)
	}
	if n != 400*400-200*200 {
		t.Fatalf("%d pixels: %+v", n, got)
	}
	f := solid(1000, 1000, 255, 255, 255)
	c := coverRects(f, got)
	if c.rows[400][400*4] == 255 || c.rows[150][150*4] != 255 || c.rows[650][650*4] != 255 || f.rows[400][400*4] != 255 {
		t.Fatal("wrong pixels covered")
	}
}

func TestWebcam(t *testing.T) {
	ow, oh := 640, 360
	dst := make([]byte, nv12Size(ow, oh))
	c := &camOverlay{}
	c.set("br", "medium", "circle")
	c.draw(dst, ow, oh) // no camera yet
	red := make([]byte, 320*180*4)
	for i := 0; i < len(red); i += 4 {
		red[i], red[i+3] = 255, 255
	}
	c.put(red, 320, 180)
	c.draw(dst, ow, oh)
	mid := (oh-10-45)*ow + ow - 10 - 45
	if dst[mid] < 60 || dst[mid] > 66 || dst[(oh-10-88)*ow+ow-10-88] != 0 || dst[100] != 0 {
		t.Fatalf("circle: middle %d corner %d", dst[mid], dst[(oh-10-88)*ow+ow-10-88])
	}
}

func TestDenoise(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	n := 48000 * 12
	talk := make([]float32, n)
	if p := os.Getenv("SCREENREC_TALK"); p != "" {
		copy(talk[48000*4:], realTalk(t)[48000*60:48000*68])
	} else {
		t.Skip()
	}
	noise := hiss(rng, 12, 0.004)
	x := make([]float32, n*2)
	for i := range talk {
		x[i*2] = talk[i] + noise[i]
		x[i*2+1] = x[i*2]
	}
	d := newDenoiser()
	for i := 0; i < len(x); i += 1920 {
		d.process(x[i:min(len(x), i+1920)])
	}
	rms := func(a, b int, f func(i int) float64) float64 {
		e := 0.0
		for i := a; i < b; i++ {
			e += f(i) * f(i)
		}
		return math.Sqrt(e / float64(b-a))
	}
	quietIn := rms(48000*2, 48000*3, func(i int) float64 { return float64(noise[i]) })
	quietOut := rms(48000*2, 48000*3, func(i int) float64 { return float64(x[i*2]) })
	const lag = 1024
	sp := rms(48000*4, n-lag, func(i int) float64 { return float64(talk[i]) })
	errIn := rms(48000*4, n-lag, func(i int) float64 { return float64(noise[i]) })
	errOut := rms(48000*4, n-lag, func(i int) float64 { return float64(x[(i+lag)*2] - talk[i]) })
	db := func(a, b float64) float64 { return 20 * math.Log10(a/b) }
	t.Logf("quiet: noise down %.1f dB; talking: signal/noise %.1f → %.1f dB", db(quietIn, quietOut), db(sp, errIn), db(sp, errOut))
	if db(quietIn, quietOut) < 7 || db(errIn, errOut) < 5 {
		t.Error("not cleaner")
	}
}

// Talking again after a break must not count the lead-in as skipped pictures (his log, 1.6.0).
func TestLeadInIsNotSkipped(t *testing.T) {
	t.Parallel()
	r, b, _ := startFake(t, NativeOpts{System: true, Mic: true, VoiceOnly: true, VoiceHold: 1, VoiceFast: 16})
	b.until(17) // the fake speaker starts again every 7 s
	st := r.Status()
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if st.Dropped > 12 {
		t.Fatalf("%d of %d counted as skipped", st.Dropped, st.Frames)
	}
}
