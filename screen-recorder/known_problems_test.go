//go:build !windows

package main

// Problems the Code Map turned up, each shown by running the real code. These are not normal
// tests: they are skipped unless PROBLEMS=1, and each one FAILS for as long as its problem is
// there. When one is fixed it passes; then move it to the normal tests.
//
//	PROBLEMS=1 go test -run TestProblem .

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func problem(t *testing.T) {
	if os.Getenv("PROBLEMS") == "" {
		t.Skip("set PROBLEMS=1 to run")
	}
}

// probePlat is the test platform with a disk per folder and an engine whose start takes a moment.
type probePlat struct {
	testPlatform
	free   func(string) int64
	eng    NativeEngine
	videos string
	quit   chan bool
}

func (p *probePlat) DiskFree(d string) int64 {
	if p.free != nil {
		return p.free(d)
	}
	return 500e9
}
func (p *probePlat) Native() NativeEngine { return p.eng }
func (p *probePlat) VideosDir() string    { return p.videos }
func (p *probePlat) Quit()                { p.quit <- true }

func probeApp(t *testing.T, p *probePlat) (*App, *httptest.Server, func(string, string) (int, string)) {
	p.videos, p.quit = t.TempDir(), make(chan bool, 1)
	if p.eng == nil {
		p.eng = fakeEngine{}
	}
	a := newApp(t.TempDir(), p)
	s := httptest.NewServer(a.handler())
	t.Cleanup(s.Close)
	return a, s, func(path, body string) (int, string) {
		r, _ := http.NewRequest("POST", s.URL+"/api/"+path, strings.NewReader(body))
		r.Header.Set("X-Token", a.token)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
}

// lateBy feeds a click at a known moment and says how much later than the clock it comes out.
// skew is how much faster the device's clock runs; stall is one pause in the delivery.
func lateBy(seconds int, skew float64, stall time.Duration) float64 {
	in := newAudioIn(mixRate, 1, 16, false)
	const step = 480 // 10 ms of our time
	sent, took, out := 0, 0, -1
	click := int(float64(seconds-3) * mixRate * (1 + skew)) // in device samples
	buf := make([]float32, 2*step)
	for now := step; now <= seconds*mixRate; now += step {
		sec := float64(now) / mixRate
		if stall == 0 || sec < 5 || sec >= 5+stall.Seconds() {
			to := int(float64(now) * (1 + skew))
			pcm := make([]byte, (to-sent)*2)
			if click >= sent && click < to {
				pcm[(click-sent)*2+1] = 0x60
			}
			in.Push(pcm, to-sent, false)
			sent = to
		}
		if now > mixRate/10 { // the mixer runs 100 ms behind
			in.Take(buf, step)
			for i := 0; i < step && out < 0; i++ {
				if buf[i*2] > 0.3 {
					out = took + i
				}
			}
			took += step
		}
	}
	return float64(out)/mixRate - float64(seconds-3)
}

func TestProblemSoundDriftsLate(t *testing.T) {
	problem(t)
	t.Logf("perfect microphone clock, 1 hour: %+.3f s", lateBy(3600, 0, 0))
	for _, h := range []int{1, 2, 3} {
		t.Logf("microphone clock 0.01%% fast, %d h: %+.3f s", h, lateBy(3600*h, 0.0001, 0))
	}
	if d := lateBy(3600, 0.0001, 0); math.Abs(d) > 0.05 {
		t.Errorf("the voice is %.2f s late after an hour", d)
	}
}

func TestProblemSoundLateAfterHiccup(t *testing.T) {
	problem(t)
	if d := lateBy(60, 0, 600*time.Millisecond); math.Abs(d) > 0.05 {
		t.Errorf("one 0.6 s hiccup at 0:05, and at 0:57 the sound is still %.2f s late", d)
	}
}

type slowEngine struct{ fakeEngine }

func (slowEngine) Start(o NativeOpts) (NativeRec, error) {
	time.Sleep(300 * time.Millisecond) // starting a real encoder takes a moment
	return fakeEngine{}.Start(o)
}

func TestProblemTwoRecordingsAtOnce(t *testing.T) {
	problem(t)
	a, _, call := probeApp(t, &probePlat{eng: slowEngine{}})
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i], _ = call("native/start", `{"source":"screen:1"}`) }()
	}
	wg.Wait()
	a.mu.Lock()
	r := a.native
	a.mu.Unlock()
	if r != nil {
		r.Stop()
	}
	if codes[0] == 200 && codes[1] == 200 {
		t.Error("both starts were accepted: one recording runs on with nothing able to stop it")
	}
}

func TestProblemPartsDiskNotWatched(t *testing.T) {
	problem(t)
	var a *App
	p := &probePlat{}
	p.free = func(d string) int64 { // the videos drive is empty, the drive with the parts is full
		if a != nil && strings.HasPrefix(d, a.dataDir) {
			return 1 << 20
		}
		return 500e9
	}
	a, _, call := probeApp(t, p)
	if c, b := call("native/start", `{"source":"screen:1"}`); c != 200 {
		t.Fatal(b)
	}
	defer call("native/stop", "")
	_, b := call("native/status", "")
	if !strings.Contains(b, `"noRoom":true`) {
		t.Error("the drive that holds the working files has 1 MB left and the app doesn't notice")
	}
}

type brokenBackend struct{ fakeBackend }
type brokenWriter struct{ mediaWriter }

func (brokenWriter) video([]byte, int64, int64) error { return errors.New("write failed (0x8007000E)") }
func (b *brokenBackend) openWriter(path string, w, h, fps, rate int, au bool, first []byte) (mediaWriter, string, error) {
	mw, n, err := b.fakeBackend.openWriter(path, w, h, fps, rate, au, first)
	return brokenWriter{mw}, n, err
}

func TestProblemStopCrashesWhenEncoderFailsAtOnce(t *testing.T) {
	problem(t)
	dir := t.TempDir()
	r, err := startRec(&brokenBackend{fakeBackend{t0: time.Now(), talk: func(float64) bool { return false }}},
		NativeOpts{Source: "screen:1", Path: filepath.Join(dir, "o.mp4"), TempDir: dir, FPS: 30, Quality: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	defer func() {
		if e := recover(); e != nil {
			t.Errorf("Stop crashed: %v", e)
		}
	}()
	t.Logf("stop said: %v", r.Stop())
}

func TestProblemListForgetsUnpluggedDrive(t *testing.T) {
	problem(t)
	a, _, call := probeApp(t, &probePlat{})
	drive := filepath.Join(t.TempDir(), "usb")
	os.MkdirAll(drive, 0o755)
	v := filepath.Join(drive, "v.mp4")
	os.WriteFile(v, []byte("x"), 0o644)
	a.settings.Recent = []RecentItem{{Path: v, Name: "v.mp4", Marks: []Mark{{At: 3, Name: "my chapter"}}}}
	os.Rename(drive, drive+"-unplugged")
	call("settings", `{}`)
	os.Rename(drive+"-unplugged", drive)
	if _, b := call("settings", `{}`); !strings.Contains(b, "my chapter") {
		t.Error("the drive is back, but the recording and its chapter names are gone from the list")
	}
}

func TestProblemAnyoneCanCloseIt(t *testing.T) {
	problem(t)
	p := &probePlat{}
	_, s, _ := probeApp(t, p)
	r, _ := http.NewRequest("GET", s.URL+"/hello?quit=1", nil)
	r.Header.Set("Origin", "https://some-website.example")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if res, err := http.DefaultClient.Do(r); err == nil {
		res.Body.Close()
	}
	select {
	case <-p.quit:
		t.Error("a request marked as coming from a web page closed the app, without its token")
	case <-time.After(time.Second):
	}
}

func TestProblemUpdateNameNotFound(t *testing.T) {
	problem(t)
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "Screen Recorder.exe"), make([]byte, 2<<20), 0o755)
	if findUpdate([]string{d}, "0.0.1") == nil {
		t.Error("\"Screen Recorder.exe\", the name used in Claude Creations, is never seen as an update")
	}
}

func TestProblemCrashLeavesPartsUnmentioned(t *testing.T) {
	problem(t)
	a, _, call := probeApp(t, &probePlat{})
	os.WriteFile(filepath.Join(a.partsDir(), "abc part 2.mp4"), []byte("x"), 0o644)
	a.clearReplayFiles()
	_, b := call("state", "")
	if left, _ := os.ReadDir(a.partsDir()); len(left) == 1 && !strings.Contains(b, "part 2") {
		t.Error("a piece of a crashed recording stays on the disk for good and the app never says so")
	}
}

func TestProblemListedTwiceWhenClosing(t *testing.T) {
	problem(t)
	a, _, call := probeApp(t, &probePlat{})
	call("native/start", `{"source":"screen:1"}`)
	time.Sleep(time.Second)
	var wg sync.WaitGroup
	for range 2 { // the page stops it, and the closing window does too
		wg.Add(1)
		go func() { defer wg.Done(); a.stopNative() }()
	}
	wg.Wait()
	if n := len(a.settings.Recent); n != 1 {
		t.Errorf("one recording is in the list %d times", n)
	}
}

func TestProblemPhoneUploadBlocksEverything(t *testing.T) {
	problem(t)
	a, _, _ := probeApp(t, &probePlat{})
	p := &phoneLink{app: a, token: "k", take: &phoneTake{id: "x", dir: t.TempDir()}}
	s := httptest.NewTLSServer(p.handler())
	defer s.Close()
	c, err := tls.Dial("tcp", s.Listener.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer net.Conn(c).Close()
	// the phone says a big piece is coming, sends the start of it, and walks out of the Wi-Fi
	fmt.Fprintf(c, "POST /p/k/chunk?id=x&seq=0&type=mp4 HTTP/1.1\r\nHost: a\r\nContent-Length: 5000000\r\n\r\nabc")
	time.Sleep(300 * time.Millisecond)
	got := make(chan bool, 1)
	go func() { p.mu.Lock(); p.mu.Unlock(); got <- true }()
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Error("while a piece is arriving (or stuck), everything about the phone waits: status, stop, close")
	}
}
