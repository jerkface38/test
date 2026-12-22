package main

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"testing"
	"time"
)

type gateSim struct {
	t     time.Time
	clock *pauseClock
	mic   *audioIn
	sys   *audioIn
	g     *voiceGate
	out   []float32 // mic as recorded, mono
	sysO  []float32
	segs  [][2]float64 // open/close in real time (s)
	start time.Time
	open  bool
}

func newGateSim(hold time.Duration) *gateSim {
	s := &gateSim{t: time.Unix(1000, 0)}
	s.start = s.t
	now := func() time.Time { return s.t }
	s.clock = newPauseClockAt(now)
	s.mic, s.sys = newAudioIn(48000, 1, 32, true), newAudioIn(48000, 1, 32, true)
	s.mic.now, s.sys.now = now, now
	s.g = newVoiceGate(s.clock, []*audioIn{s.sys, s.mic}, s.mic, s.mic, hold)
	return s
}

func f32(x []float32) []byte {
	b := make([]byte, len(x)*4)
	for i, v := range x {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
	}
	return b
}

func (s *gateSim) mix(target int64) {
	for int64(len(s.out)) < target {
		n := int(target - int64(len(s.out)))
		if n > 4800 {
			n = 4800
		}
		a, b := make([]float32, n*2), make([]float32, n*2)
		s.mic.Take(a, n)
		s.sys.Take(b, n)
		for i := 0; i < n; i++ {
			s.out, s.sysO = append(s.out, a[i*2]), append(s.sysO, b[i*2])
		}
	}
}

// run plays x into the microphone in 10 ms packets; sys gets the same sound (to compare).
func (s *gateSim) run(x []float32) {
	for i := 0; i+480 <= len(x); i += 480 {
		s.t = s.t.Add(10 * time.Millisecond)
		b := f32(x[i : i+480])
		s.sys.Push(b, 480, false)
		s.mic.Push(b, 480, false)
		if i/480%2 == 1 {
			s.g.tick()
			s.mix(int64((s.clock.Active().Seconds() - 0.1) * mixRate))
		}
		w, _, _, _ := s.g.state()
		if open := !w; open != s.open {
			at := s.t.Sub(s.start).Seconds()
			if open {
				s.segs = append(s.segs, [2]float64{at, -1})
			} else {
				s.segs[len(s.segs)-1][1] = at
			}
			s.open = open
		}
	}
}

func hiss(rng *rand.Rand, sec, level float64) []float32 {
	x := make([]float32, int(sec*48000))
	for i := range x {
		x[i] = float32(rng.NormFloat64() * level)
	}
	return x
}

// typing: 7 keys a second, each a short burst with a decaying ring, much louder than the hiss
func typing(rng *rand.Rand, sec float64) []float32 {
	x := hiss(rng, sec, 0.001)
	for k := 0; k < int(sec*7); k++ {
		at := rng.Intn(len(x) - 4000)
		f := 1500 + rng.Float64()*3000
		amp := 0.05 + rng.Float64()*0.15
		for i := 0; i < 1400; i++ {
			d := math.Exp(-float64(i) / 250)
			x[at+i] += float32(amp * d * (0.6*rng.NormFloat64() + 0.4*math.Sin(2*math.Pi*f*float64(i)/48000)))
		}
	}
	return x
}

func realTalk(t *testing.T) []float32 {
	p := os.Getenv("SCREENREC_TALK") // 48 kHz stereo 16-bit
	if p == "" {
		t.Skip("SCREENREC_TALK not set")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	x := make([]float32, len(b)/4)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[i*4:]))) / 32768
	}
	return x
}

func TestNoiseDoesNotRecord(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for name, x := range map[string][]float32{"quiet": make([]float32, 48000*20), "hiss": hiss(rng, 30, 0.003),
		"loud hiss starting suddenly": append(hiss(rng, 10, 0.0005), hiss(rng, 30, 0.02)...), "typing": typing(rng, 60)} {
		s := newGateSim(2 * time.Second)
		s.run(x)
		if len(s.segs) != 0 {
			t.Errorf("%s started a recording %d times: %v", name, len(s.segs), s.segs)
		}
	}
}

func TestRealVoice(t *testing.T) {
	talk := realTalk(t)
	rng := rand.New(rand.NewSource(2))
	clip := func(a, b float64) []float32 { return append([]float32(nil), talk[int(a*48000):int(b*48000)]...) }
	s := newGateSim(2 * time.Second)
	s.run(talk)
	t.Logf("whole recording (%.0f s): kept %.0f s in %d parts: %.1f", float64(len(talk))/48000, s.clock.Active().Seconds(), len(s.segs), s.segs)

	for _, gain := range []float32{1, 0.3} { // also when much quieter
		s = newGateSim(2 * time.Second)
		s.run(hiss(rng, 8, 0.0005))
		for k := 0; k < 12; k++ {
			c := clip(20+float64(k)*15, 28+float64(k)*15)
			for i := range c {
				c[i] *= gain
			}
			s.run(c)
			s.run(typing(rng, 10))
			s.run(hiss(rng, 10, 0.0005))
		}
		s.t = s.t.Add(0)
		s.mix(int64(math.Round(s.clock.Active().Seconds() * mixRate)))
		t.Logf("gain %.1f: 12 clips of 8 s with 20 s of typing and quiet after each: %d parts, kept %.0f of 344 s", gain, len(s.segs), s.clock.Active().Seconds())
		late := 0
		for k := 0; k < 12; k++ { // each clip must be running within 1.5 s of its start, stopped by its end + 4 s
			at := 8 + float64(k)*28
			ok, stop := false, true
			for _, g := range s.segs {
				if g[0] < at+3 && g[1] > at+3 {
					ok = true
				}
				if g[0] < at+12.5 && (g[1] > at+12.5 || g[1] < 0) {
					stop = false
				}
			}
			if !ok || !stop {
				late++
				t.Errorf("gain %.1f clip %d (at %.0f s): recording=%v stopped=%v", gain, k, at, ok, stop)
			}
		}
		// both sources must line up exactly after all that opening and closing
		for i := range s.out {
			if s.out[i] != s.sysO[i] {
				t.Fatalf("gain %.1f: sources drift apart at %.2f s", gain, float64(i)/48000)
			}
		}
	}
}

// Sound must sit where the clock says, also after many starts and stops: each burst carries a
// marker, which must come out 0.8 s after the join (the lead-in) every time.
func TestLeadInAndSync(t *testing.T) {
	s := newGateSim(time.Second)
	voice := make([]float32, 48000*2)
	for i := range voice {
		tt := float64(i) / 48000
		voice[i] = float32(0.1*math.Sin(2*math.Pi*130*tt) + 0.06*math.Sin(2*math.Pi*260*tt) + 0.04*math.Sin(2*math.Pi*390*tt))
	}
	var joins []float64
	for k := 0; k < 40; k++ {
		s.run(make([]float32, 48000*5+480*(k%7)))
		joins = append(joins, s.clock.Active().Seconds())
		s.run(voice)
	}
	s.mix(int64(math.Round(s.clock.Active().Seconds() * mixRate)))
	if len(s.segs) != 40 {
		t.Fatalf("%d parts, want 40", len(s.segs))
	}
	for k, j := range joins {
		i := int(math.Round(j * 48000))
		for i < len(s.out) && math.Abs(float64(s.out[i])) < 0.02 {
			i++
		}
		onset := float64(i)/48000 - j
		// the burst starts (0.8 s − detection time) after the join: the first word is whole
		if onset < 0.45 || onset > 0.75 {
			t.Errorf("part %d: voice starts %.3f s after the join", k, onset)
		}
		if k == 0 || k == 39 {
			t.Logf("part %d: %.3f s of lead-in before the first sound", k, onset)
		}
	}
}

func TestPauseButtonAndForce(t *testing.T) {
	s := newGateSim(time.Second)
	s.run(make([]float32, 48000*3))
	if s.clock.Active() != 0 {
		t.Fatal("recorded while waiting")
	}
	s.g.setForce(true)
	s.run(make([]float32, 48000*2))
	if a := s.clock.Active().Seconds(); a < 2 || a > 2.9 {
		t.Fatalf("record anyway: %.2f", a)
	}
	s.g.setManual(true)
	a := s.clock.Active()
	s.run(make([]float32, 48000*2))
	if s.clock.Active() != a {
		t.Fatal("the Pause button must win")
	}
	s.g.setManual(false)
	if s.clock.Active() != a {
		t.Fatal("what was said during a pause must not come back as lead-in")
	}
}

// The quiet time at 16×: right length, silent, only while the screen changes, and the sound of
// the next words still lands where the picture is.
func TestFastForward(t *testing.T) {
	const w, h, fps = 320, 180, 30
	talk := realTalk(t)
	s := newGateSim(2 * time.Second)
	fast := newFastStep(16, fps)
	pic := make([]byte, nv12Size(w, h))
	var last, added int64
	line := 0
	play := func(x []float32, moving bool) {
		for i := 0; i+960 <= len(x); i += 960 { // 20 ms
			s.run(x[i : i+960])
			if s.g.fastOK() {
				if fast.due(s.t) {
					if moving {
						line = (line + 1) % h
						for x := 0; x < w; x++ {
							pic[line*w+x] += 100
							pic[(line+1)%h*w+x] += 100
							pic[(line+2)%h*w+x] += 100
							pic[(line+3)%h*w+x] += 100
						}
					}
					if fast.changed(pic, w, h) && s.g.addFast(time.Duration(last+1)*time.Second/fps+time.Second/fps/2) {
						last++
						added++
					}
				}
			} else if !s.clock.Paused() {
				if idx := int64(s.clock.Active().Seconds() * fps); idx > last {
					last = idx
				}
			}
			if a := int64(s.clock.Active().Seconds() * fps); a < last-1 || a > last+1 {
				t.Fatalf("picture %d but clock at %d", last, a)
			}
		}
	}
	quiet := func(sec int) []float32 { return make([]float32, 48000*sec) }
	clip := talk[48000*60 : 48000*68]
	play(quiet(20), true)
	if added != 0 || s.clock.Active() != 0 {
		t.Fatal("the time before the first words must stay out")
	}
	for k := 0; k < 10; k++ {
		before := added
		play(clip, true)
		play(quiet(162), true) // 2 s of it still at normal speed
		if got := added - before; got < 290 || got > 310 {
			t.Fatalf("160 s at 16×: %d frames, want about 300", got)
		}
		before = added
		play(quiet(100), false)
		if added-before > 1 {
			t.Fatalf("still screen added %d frames", added-before)
		}
	}
	play(clip, true)
	s.mix(int64(math.Round(s.clock.Active().Seconds() * mixRate)))
	total := s.clock.Active().Seconds()
	if total < 185 || total > 230 {
		t.Fatalf("total %.1f s", total)
	}
	// the last clip's sound ends exactly at the end of the video
	tail, src := s.out[len(s.out)-48000*3:], clip[len(clip)-48000*3:]
	for i := range tail {
		if tail[i] != src[i] {
			t.Fatalf("sound is off at the end, sample %d", i)
		}
	}
	t.Logf("%.0f s of real time became %.0f s", s.t.Sub(s.start).Seconds(), total)
}

func TestFastIgnoresSpecks(t *testing.T) {
	w, h := 3840, 2160
	p := make([]byte, nv12Size(w, h))
	f := newFastStep(16, 30)
	f.changed(p, w, h)
	box := func(bw, bh int, v byte) {
		for y := 0; y < bh; y++ {
			for x := 0; x < bw; x++ {
				p[(500+y)*w+500+x] = v
			}
		}
	}
	box(4, 40, 200)
	if f.changed(p, w, h) {
		t.Error("a blinking text cursor counted as a change")
	}
	box(400, 40, 200)
	if !f.changed(p, w, h) {
		t.Error("a few new words on a 4K screen must count")
	}
}
