//go:build !windows

package main

// The Linux test build: the real recorder (rec.go) with made-up screens and sounds, and
// ffmpeg as the encoder. The picture flashes white exactly while the computer sound beeps
// (the first 0.1 s of every second), and the microphone "talks" for 2 s out of every 7.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type fakeEngine struct{}

var fakeSources = []Source{
	{ID: "screen:1", Kind: "screen", Title: "Screen 1", Sub: "2560×1440 · main", W: 2560, H: 1440, Primary: true},
	{ID: "screen:2", Kind: "screen", Title: "Screen 2", Sub: "1920×1080", W: 1920, H: 1080},
	{ID: "window:101", Kind: "window", Title: "Anti-Blitz 2", Sub: "Anti-Blitz 2.exe", W: 1600, H: 900},
	{ID: "window:102", Kind: "window", Title: "League of Legends", Sub: "LeagueClientUx.exe", W: 1280, H: 720},
	{ID: "window:103", Kind: "window", Title: "Notes - a very long window title that goes on and on", Sub: "notepad.exe · minimized", W: 800, H: 600, Minimized: true},
	{ID: "window:104", Kind: "window", Title: "Screen Recorder", Sub: "ScreenRecorder.exe · this app", W: 500, H: 720},
}

func (fakeEngine) Sources() ([]Source, error) { return fakeSources, nil }

func (fakeEngine) Mics() ([]Mic, error) {
	return []Mic{{ID: "mic-a", Name: "Headset Microphone (Razer)", Default: true}, {ID: "mic-b", Name: "Webcam Microphone"}}, nil
}

func (fakeEngine) Thumb(id string, maxW int) ([]byte, error) {
	for _, s := range fakeSources {
		if s.ID != id {
			continue
		}
		w, h := maxW, maxW*s.H/s.W
		if s.Minimized {
			w, h = 48, 48
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				v := 0.35 + 0.4*float64(y)/float64(h)
				img.Set(x, y, color.RGBA{uint8(len(s.Title) * 4), uint8(255 * v * 0.6), uint8(255 * v), 255})
			}
		}
		var b bytes.Buffer
		png.Encode(&b, img)
		return b.Bytes(), nil
	}
	return nil, fmt.Errorf("no such source")
}

func (fakeEngine) Start(o NativeOpts) (NativeRec, error) {
	if os.Getenv("SCREENREC_FAKE_FAIL") == "1" {
		return nil, fmt.Errorf("Windows' video encoder didn't start: write failed (0x80004005)")
	}
	return startRec(&fakeBackend{t0: time.Now(), talk: func(s float64) bool { s = math.Mod(s, 7); return s >= 2 && s < 4 }}, o)
}

type fakeBackend struct {
	t0     time.Time
	talk   func(sec float64) bool
	clicks atomic.Int32 // how many clicks to report
}

func (*fakeBackend) threadInit() {}

type fakeCap struct {
	b    *fakeBackend
	w, h int
	n    int
	buf  []byte
}

func (c *fakeCap) kind() string { return "test" }
func (c *fakeCap) close()       {}

func (c *fakeCap) grab() (frameSrc, error) {
	c.n++
	s := time.Since(c.b.t0).Seconds()
	v := byte(40)
	if math.Mod(s, 1) < 0.1 {
		v = 255
	}
	rows := make([][]byte, c.h)
	for y := range rows {
		rows[y] = c.buf[y*c.w*4 : (y+1)*c.w*4]
		for x := 0; x < c.w*4; x += 4 {
			rows[y][x], rows[y][x+1], rows[y][x+2] = v, v, v
		}
	}
	for y := c.h / 2; y < c.h/2+40; y++ { // something that always moves
		for x := 0; x < 40; x++ {
			rows[y][((c.n*8+x)%c.w)*4] = 200
		}
	}
	return frameSrc{rows: rows, w: c.w, h: c.h}, nil
}

func (b *fakeBackend) openCapture(id string) (capturer, string, error) {
	c := &fakeCap{b: b, w: 640, h: 360, buf: make([]byte, 640*360*4)}
	if strings.HasPrefix(id, "region:") {
		_, x, y, w, h, err := parseRegion(id)
		if err != nil {
			return nil, "", err
		}
		return &cropCap{c, x / 4, y / 4, w / 4, h / 4}, id, nil // the picture is a quarter of the "screen"
	}
	for _, s := range fakeSources {
		if s.ID == id {
			return c, id, nil
		}
	}
	return nil, "", errors.New("that window isn't open any more")
}

func (b *fakeBackend) fallback(id string) (capturer, error) {
	c, _, err := b.openCapture(id)
	return c, err
}

func (b *fakeBackend) pointer() pointerState {
	p := pointerState{x: 480, y: 90}
	if b.clicks.Load() > 0 {
		b.clicks.Add(-1)
		p.click = true
	}
	return p
}

func (*fakeBackend) privateRects([]string, rect) []rect { return []rect{{0, 0, 100, 50}} }

func (b *fakeBackend) openSound(mic bool, id string) (*soundDev, string) {
	in := newAudioIn(mixRate, 2, 16, false)
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		n := 0
		at := func(i int) float64 { // the sample's value
			s := float64(i) / mixRate
			if !mic {
				if math.Mod(s, 1) < 0.1 {
					return 0.3 * math.Sin(2*math.Pi*1000*s)
				}
				return 0
			}
			if os.Getenv("SCREENREC_FAKE_MICSILENT") == "1" || !b.talk(s) {
				return 0
			}
			return 0.02*math.Sin(2*math.Pi*140*s) + 0.012*math.Sin(2*math.Pi*280*s) + 0.008*math.Sin(2*math.Pi*420*s)
		}
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			to := int(time.Since(b.t0).Seconds() * mixRate)
			if n == 0 {
				n = to
			}
			pcm := make([]byte, 0, (to-n)*4)
			for ; n < to; n++ {
				v := int16(at(n) * 32767)
				pcm = append(pcm, byte(v), byte(v>>8), byte(v), byte(v>>8))
			}
			in.Push(pcm, len(pcm)/4, false)
		}
	}()
	return &soundDev{in: in, close: func() { once.Do(func() { close(stop) }) }, note: func() string { return "" }}, ""
}

// ffWriter feeds ffmpeg through two pipes. It ignores the times it is given, like an encoder
// that loses them would, so the tests prove that the finished file has them right anyway.
type ffWriter struct {
	cmd  *exec.Cmd
	v, a chan []byte
	wg   sync.WaitGroup
	dir  string
}

func (b *fakeBackend) openWriter(path string, w, h, fps, bitrate int, audio bool, first []byte) (mediaWriter, string, error) {
	dir, err := os.MkdirTemp("", "ffw")
	if err != nil {
		return nil, "", err
	}
	f := &ffWriter{dir: dir}
	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	pipe := func(name string) chan []byte {
		p := filepath.Join(dir, name)
		syscall.Mkfifo(p, 0o600)
		c := make(chan []byte, 100000)
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			o, err := os.OpenFile(p, os.O_WRONLY, 0)
			for b := range c {
				if err == nil {
					_, err = io.Copy(o, bytes.NewReader(b))
				}
			}
			if o != nil {
				o.Close()
			}
		}()
		return c
	}
	if w > 0 {
		f.v = pipe("v")
		args = append(args, "-probesize", "32", "-f", "rawvideo", "-pix_fmt", "nv12", "-s", fmt.Sprintf("%dx%d", w, h), "-r", fmt.Sprint(fps), "-i", filepath.Join(dir, "v"))
	}
	if audio {
		f.a = pipe("a")
		args = append(args, "-probesize", "32", "-f", "s16le", "-ar", "48000", "-ac", "2", "-i", filepath.Join(dir, "a"), "-c:a", "aac", "-b:a", "160k")
	}
	if w > 0 {
		args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-g", fmt.Sprint(fps), "-b:v", fmt.Sprint(bitrate))
	}
	f.cmd = exec.Command("ffmpeg", append(args, "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", path)...)
	f.cmd.Stderr = os.Stderr
	if err := f.cmd.Start(); err != nil {
		return nil, "", err
	}
	if first != nil {
		f.video(first, 0, 0)
	}
	return f, "test (ffmpeg)", nil
}

func (f *ffWriter) video(b []byte, t, d int64) error { f.v <- append([]byte(nil), b...); return nil }
func (f *ffWriter) audio(b []byte, t, d int64) error { f.a <- append([]byte(nil), b...); return nil }

func (f *ffWriter) finish() error {
	if f.v != nil {
		close(f.v)
	}
	if f.a != nil {
		close(f.a)
	}
	f.wg.Wait()
	defer os.RemoveAll(f.dir)
	return f.cmd.Wait()
}
