package main

// "Record only when I talk": listens to the microphone and starts and stops the recording
// clock by itself, so one video holds just the parts with talking.
//
//   voiceDet   decides, 50 times a second, whether the sound is a voice. A voice hums: its
//              waveform repeats 70–400 times a second. Clicks, fans and hiss don't.
//   voiceGate  opens and closes the recording. While closed, every sound source keeps its
//              last 0.8 s, which is put in front when it opens so the first word isn't cut.

import (
	"math"
	"sync"
	"time"
)

const (
	voiceRate  = 8000           // the detector works on 8 kHz mono
	voiceHop   = voiceRate / 50 // 20 ms
	voiceWin   = voiceRate / 25 // 40 ms: at least two periods of a low voice
	voiceNeed  = 5              // this many voiced hops …
	voiceSpan  = 12             // … among this many start a recording (0.1 s of voice in 0.24 s)
	voiceKeep  = 3              // … and this many keep it going
	voicePre   = 800 * time.Millisecond
	voiceFloor = 0.0004 // about -68 dB: quieter than this is never a voice
)

type voiceDet struct {
	hold    int // hops to stay open after the last voiced hop
	acc     float32
	accN    int
	win     []float32
	noise   float64 // running estimate of the background level (RMS)
	recent  [voiceSpan]bool
	at      int
	hops    int64
	lastV   int64
	talking bool
	hp, hpX float64 // high-pass state: removes rumble below about 80 Hz
}

func newVoiceDet(hold time.Duration) *voiceDet {
	return &voiceDet{hold: int(hold / (20 * time.Millisecond)), noise: 0.002}
}

// feed takes one 48 kHz mono sample.
func (v *voiceDet) feed(s float32) {
	v.acc += s
	if v.accN++; v.accN < mixRate/voiceRate {
		return
	}
	x := float64(v.acc) / float64(v.accN)
	v.acc, v.accN = 0, 0
	v.hp = 0.94 * (v.hp + x - v.hpX)
	v.hpX = x
	v.win = append(v.win, float32(v.hp))
	if len(v.win) >= voiceWin {
		v.hop()
		v.win = append(v.win[:0], v.win[voiceHop:]...)
	}
}

func (v *voiceDet) hop() {
	var e float64
	for _, s := range v.win {
		e += float64(s) * float64(s)
	}
	rms := math.Sqrt(e / float64(len(v.win)))
	voiced := rms > voiceFloor && rms > v.noise*2.2 && periodicity(v.win) > 0.55
	// The background estimate drops quickly and rises slowly, and not during a voice.
	switch {
	case rms < v.noise:
		v.noise += (rms - v.noise) * 0.2
	case !voiced:
		v.noise += (rms - v.noise) * 0.01
	}
	v.recent[v.at] = voiced
	v.at = (v.at + 1) % voiceSpan
	v.hops++
	n := 0
	for _, r := range v.recent {
		if r {
			n++
		}
	}
	if n >= voiceNeed {
		v.talking = true
		v.lastV = v.hops
	} else if v.talking && n >= voiceKeep {
		v.lastV = v.hops
	}
	if v.talking && v.hops-v.lastV > int64(v.hold) {
		v.talking = false
	}
}

// periodicity is the best match (0..1) of the window with itself shifted by one voice period.
func periodicity(w []float32) float64 {
	best := 0.0
	for lag := voiceRate / 400; lag <= voiceRate/70; lag++ {
		var xy, xx, yy float64
		for i := 0; i+lag < len(w); i++ {
			a, b := float64(w[i]), float64(w[i+lag])
			xy += a * b
			xx += a * a
			yy += b * b
		}
		if xx > 0 && yy > 0 {
			if c := xy / math.Sqrt(xx*yy); c > best {
				best = c
			}
		}
	}
	return best
}

// ---------- audioIn: holding back sound while closed ----------

func (a *audioIn) setVoice(d *voiceDet) {
	a.mu.Lock()
	a.voice = d
	a.mu.Unlock()
}

func (a *audioIn) talking() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.voice != nil && a.voice.talking
}

// close stops keeping sound, except for the rolling lead-in.
func (a *audioIn) close() {
	a.mu.Lock()
	a.held, a.pre = true, a.pre[:0]
	a.mu.Unlock()
}

// open starts keeping sound again. recorded is the length recorded so far and lead how much
// lead-in to put in front, both in frames. Setting the waiting sound to exactly what the
// mixer still needs keeps sound and picture together however often this happens.
func (a *audioIn) open(recorded int64, lead int, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	need := int(recorded - a.taken)
	if need < 0 {
		need = 0
	}
	a.buf = fitTail(a.buf, need, false)
	// Computer sound sends nothing while nothing plays: count that time as silence.
	if gap := now.Sub(a.lastPush); gap > 60*time.Millisecond {
		n := int(gap.Seconds() * mixRate)
		if n > lead {
			n = lead
		}
		a.pre = append(a.pre, make([]float32, n*2)...)
	}
	a.buf = append(a.buf, fitTail(a.pre, lead, true)...)
	a.pre, a.held = a.pre[:0], false
}

// fitTail makes s exactly n stereo frames: the newest n (or the first n), silence added.
func fitTail(s []float32, n int, newest bool) []float32 {
	out := make([]float32, n*2)
	if newest {
		if len(s) > n*2 {
			s = s[len(s)-n*2:]
		}
		copy(out[n*2-len(s):], s)
	} else {
		copy(out, s)
	}
	return out
}

// ---------- the gate ----------

type voiceGate struct {
	mu     sync.Mutex
	clock  *pauseClock
	srcs   []*audioIn
	mic    *audioIn // nil = no voice control: only the Pause button closes it
	now    func() time.Time
	manual bool // the Pause button
	force  bool // "Record anyway"
	isOpen bool
	shutAt time.Time
	takes  *audioIn  // the microphone, for noticing where each take starts
	marks  []float64 // where talking started after a break, in recorded seconds
	was    bool
	voiceT float64 // the last moment a voice was heard, in recorded seconds
	byHand bool    // closed with the Pause button: no lead-in, that sound was left out on purpose
	opens  int64   // how many times it opened with a jump in the clock
}

// newVoiceGate starts open, or (with voice control) closed and waiting for a voice.
func newVoiceGate(clock *pauseClock, srcs []*audioIn, mic, takes *audioIn, hold time.Duration) *voiceGate {
	g := &voiceGate{clock: clock, srcs: srcs, mic: mic, takes: takes, now: clock.now, isOpen: true, voiceT: -1}
	for _, s := range srcs { // what came in while the encoder was starting isn't in the video
		s.open(0, 0, clock.now())
	}
	if mic == nil && takes != nil {
		takes.setVoice(newVoiceDet(1500 * time.Millisecond))
	}
	if mic != nil {
		mic.setVoice(newVoiceDet(hold))
		g.tick()
	}
	return g
}

func (g *voiceGate) setManual(p bool) { g.mu.Lock(); g.manual = p; g.mu.Unlock(); g.tick() }
func (g *voiceGate) setForce(f bool)  { g.mu.Lock(); g.force = f; g.mu.Unlock(); g.tick() }

func (g *voiceGate) state() (waiting, manual, force bool, opens int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.isOpen && !g.manual, g.manual, g.force, g.opens
}

// tick opens or closes the recording when needed. Called every 20 ms.
func (g *voiceGate) tick() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.takes != nil {
		talk, voice := g.takes.voiceState()
		at := g.clock.Active().Seconds()
		if talk && !g.was {
			if g.isOpen && !g.manual {
				at = math.Max(0, at-0.4) // talking began a little before it was noticed
			}
			g.marks = append(g.marks, at)
		}
		if voice {
			g.voiceT = math.Max(g.voiceT, at)
		}
		g.was = talk
	}
	want := !g.manual && (g.mic == nil || g.force || g.mic.talking())
	if g.manual && !g.isOpen {
		g.byHand = true
	}
	if want == g.isOpen {
		return
	}
	now := g.now()
	if !want {
		g.clock.Pause(true)
		for _, s := range g.srcs {
			s.close()
		}
		g.isOpen, g.shutAt, g.byHand = false, now, g.manual
		return
	}
	var lead time.Duration
	if !g.byHand && g.mic != nil {
		if lead = now.Sub(g.shutAt); lead > voicePre {
			lead = voicePre
		}
	}
	recorded := int64(math.Round(g.clock.Active().Seconds() * mixRate))
	for _, s := range g.srcs {
		s.open(recorded, int(lead.Seconds()*mixRate), now)
	}
	g.clock.resumeWithLead(lead)
	g.isOpen = true
	if lead > 0 {
		g.opens++
	}
}

// ---------- fast-forward: the time without talking, sped up ----------

// fastStep decides which pictures of the quiet time go in the video: one every `every`, and
// only when the screen has really changed since the last one that went in.
type fastStep struct {
	every time.Duration
	next  time.Time
	last  []byte // a sample of the brightness of the last picture in the video
}

func newFastStep(speed, fps int) *fastStep {
	return &fastStep{every: time.Second * time.Duration(speed) / time.Duration(fps)}
}

// due says whether it's time for another picture.
func (f *fastStep) due(now time.Time) bool {
	if now.Before(f.next) {
		return false
	}
	f.next = now.Add(f.every)
	return true
}

const fastGrid = 4 // look at every 4th pixel both ways

// changed compares a w×h NV12 picture with the last one that went in, and remembers it if it
// differs. Specks (a blinking text cursor, the taskbar clock) don't count, but they do add up
// with other changes, because the comparison is always with the last picture in the video.
func (f *fastStep) changed(nv12 []byte, w, h int) bool {
	cols, rows := w/fastGrid, h/fastGrid
	cur := make([]byte, 0, cols*rows)
	for y := 0; y < rows; y++ {
		line := nv12[y*fastGrid*w:]
		for x := 0; x < cols; x++ {
			cur = append(cur, line[x*fastGrid])
		}
	}
	if len(f.last) != len(cur) {
		f.last = cur
		return true
	}
	n := 0
	for i, c := range cur {
		if d := int(c) - int(f.last[i]); d > 12 || d < -12 {
			n++
		}
	}
	if n*4000 < len(cur) { // under 0.025% of the picture
		return false
	}
	f.last = cur
	return true
}

// fastOK: the recording is waiting for a voice, after at least one was heard.
func (g *voiceGate) fastOK() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fastOKLocked()
}

func (g *voiceGate) fastOKLocked() bool {
	return g.mic != nil && !g.isOpen && !g.manual && g.opens > 0
}

// addFast makes the recording at least `to` long while it's waiting (silence is added to
// match). It returns false if a voice or the Pause button came first.
func (g *voiceGate) addFast(to time.Duration) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fastOKLocked() && g.clock.advanceTo(to)
}

// voiceState says whether someone is talking (short breaks included) and whether a voice is
// sounding right now.
func (a *audioIn) voiceState() (talk, voice bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if v := a.voice; v != nil {
		return v.talking, v.talking && v.hops-v.lastV < 5
	}
	return false, false
}

// lastTake is where the take to throw away begins, in recorded seconds. Asked again before
// anything new was said, it goes back one more take. Without a microphone: 10 seconds.
func (g *voiceGate) lastTake(now float64) float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.takes == nil {
		return math.Max(0, now-10)
	}
	from := 0.0
	for len(g.marks) > 0 {
		m := g.marks[len(g.marks)-1]
		g.marks = g.marks[:len(g.marks)-1]
		if g.voiceT > m {
			from = m
			break
		}
	}
	if g.was { // carrying on without a break: the next take starts here
		g.marks = append(g.marks, now)
	}
	g.voiceT = now
	return from
}

func (g *voiceGate) addTake(at float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.marks = append(g.marks, at)
	g.voiceT = math.Max(g.voiceT, at+0.01)
}
