package main

// The native recorder: the program captures the screen and sound itself (no browser picker).
// This file has the parts shared by Windows and the Linux test build: types, the clock that
// pauses, and the audio mixing (convert → resample → mix), which is plain Go and unit-tested.

import (
	"math"
	"sync"
	"time"
)

type Source struct {
	ID        string `json:"id"`   // "screen:1" or "window:<handle>"
	Kind      string `json:"kind"` // screen | window
	Title     string `json:"title"`
	Sub       string `json:"sub"` // "2560×1440 · main" or "chrome.exe"
	W         int    `json:"w"`
	H         int    `json:"h"`
	Minimized bool   `json:"minimized"`
	Primary   bool   `json:"primary"`
}

type Mic struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

type NativeOpts struct {
	Source     string
	Path       string
	FPS        int
	Quality    string  // small | standard | high: the bitrate comes from the picture size
	Bitrate    int     // bits per second when set (custom), else from Quality
	MaxH       int     // largest video height (0 = the source's own size)
	MicBoostDB float64 // microphone gain
	System     bool
	Mic        bool
	MicID      string
	VoiceOnly  bool     // record only while the microphone hears a voice
	VoiceHold  float64  // seconds to keep going after the voice stops
	Zoom       float64  // how far to zoom in on clicks (0 = off)
	Tracks     bool     // microphone and computer sound as extra tracks
	Denoise    bool     // reduce background noise in the microphone
	Private    []string // programs whose windows are covered, by file name
	Cam        *camOverlay
	Replay     int    // only keep the last so many seconds (SaveLast)
	TempDir    string // for parts while recording
	VoiceFast  int    // speed for the time without talking (0 = leave it out)
}

type NativeStatus struct {
	Running  bool    `json:"running"`
	Paused   bool    `json:"paused"`
	Seconds  float64 `json:"seconds"`
	Bytes    int64   `json:"bytes"`
	Frames   int64   `json:"frames"`
	Dropped  int64   `json:"dropped"`
	SysLevel float64 `json:"sysLevel"`
	MicLevel float64 `json:"micLevel"`
	SysOK    bool    `json:"sysOK"`
	MicOK    bool    `json:"micOK"`
	SysNote  string  `json:"sysNote,omitempty"`
	MicNote  string  `json:"micNote,omitempty"`
	Size     string  `json:"size"`
	Encoder  string  `json:"encoder"`
	Capture  string  `json:"capture"`
	Source   string  `json:"source"`
	Bitrate  int     `json:"bitrate"`
	Voice    bool    `json:"voice"`   // recording only when talking
	Waiting  bool    `json:"waiting"` // … and waiting for a voice now
	Forced   bool    `json:"forced"`  // … but "Record anyway" is on
	Cuts     int     `json:"cuts"`    // takes thrown away
	Replay   int     `json:"replay"`
	Fast     int     `json:"fast"` // fast-forwarding at this speed now (0 = not)
	Marks    int     `json:"marks"`
	Free     int64   `json:"free"`   // room on the disk, -1 = unknown
	NoRoom   bool    `json:"noRoom"` // stop now, or the video can't be finished
	Frozen   bool    `json:"frozen"` // the recorded window is minimized
	Err      string  `json:"err,omitempty"`
}

type NativeEngine interface {
	Sources() ([]Source, error)
	Thumb(id string, maxW int) ([]byte, error) // PNG
	Mics() ([]Mic, error)
	Start(o NativeOpts) (NativeRec, error)
}

type NativeRec interface {
	Pause(p bool)
	Force(on bool)            // with VoiceOnly: record even when nobody talks
	MessUp() (float64, error) // throw away the last take; how many seconds
	PutBack() error
	Mark() (float64, error) // a chapter mark here; how many there are
	Marks() []float64       // after Stop: where they are in the finished video, in seconds
	SaveLast(out string) (float64, error)
	Switch(source string) error // record something else from now on, same video size
	Stop() error                // finishes the file
	Status() NativeStatus
}

// bitrateFor matches bitrate() in web/index.html.
func bitrateFor(w, h, fps int, quality string) int {
	perFrame := 0.05
	capBits := 10e6
	switch quality {
	case "high":
		perFrame, capBits = 0.08, 16e6
	case "small":
		perFrame, capBits = 0.03, 6e6
	}
	v := float64(w*h*fps) * perFrame
	if fps > 30 {
		v *= 0.7
	}
	return int(math.Round(math.Min(capBits, math.Max(2e6, v))))
}

// ---------- a clock that stops while paused ----------

type pauseClock struct {
	mu       sync.Mutex
	start    time.Time
	pausedAt time.Time
	paused   bool
	pausedD  time.Duration
	now      func() time.Time // time.Now, except in tests
}

func newPauseClock() *pauseClock { return newPauseClockAt(time.Now) }

func newPauseClockAt(now func() time.Time) *pauseClock {
	return &pauseClock{start: now(), now: now}
}

// resumeWithLead ends a pause but counts its last bit (lead) as recorded.
func (c *pauseClock) resumeWithLead(lead time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused {
		c.paused = false
		c.pausedD += c.now().Sub(c.pausedAt) - lead
	}
}

func (c *pauseClock) Pause(p bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p && !c.paused {
		c.paused, c.pausedAt = true, c.now()
	} else if !p && c.paused {
		c.paused = false
		c.pausedD += c.now().Sub(c.pausedAt)
	}
}

func (c *pauseClock) Paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

// advanceTo lengthens a paused recording to at least `to`.
func (c *pauseClock) advanceTo(to time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.paused {
		return false
	}
	if add := to - (c.pausedAt.Sub(c.start) - c.pausedD); add > 0 {
		c.pausedD -= add
	}
	return true
}

// Active is the recorded time so far (pauses left out).
func (c *pauseClock) Active() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.paused {
		now = c.pausedAt
	}
	return now.Sub(c.start) - c.pausedD
}

// ---------- audio ----------

const mixRate = 48000

// audioIn collects one source's sound as 48 kHz stereo float, from whatever format the
// device gives (any rate, mono or more channels, float or 16/24/32-bit integer).
type audioIn struct {
	mu       sync.Mutex
	rate     int
	channels int
	float    bool
	bits     int
	buf      []float32 // 48 kHz stereo interleaved
	pos      float64   // resampler position (in input frames)
	prev     [2]float32
	havePrev bool
	level    float64 // decaying peak, 0..1
	heard    bool    // any sound above silence yet
	gain     float32 // 1 = as it comes
	// for pausing and "record only when I talk" (voice.go)
	voice    *voiceDet // set on the microphone when it controls the recording
	held     bool      // closed: keep only the lead-in
	pre      []float32 // the lead-in: the newest 0.8 s while closed
	taken    int64     // frames given to the mixer so far
	lastPush time.Time
	now      func() time.Time
}

// setFormat changes to another device's format; what was captured so far stays.
func (a *audioIn) setFormat(b *audioIn) {
	a.mu.Lock()
	a.rate, a.channels, a.bits, a.float = b.rate, b.channels, b.bits, b.float
	a.pos, a.havePrev, a.prev = 0, false, [2]float32{}
	a.mu.Unlock()
}

// SetGain sets a boost in decibels (0 = none).
func (a *audioIn) SetGain(db float64) {
	a.mu.Lock()
	a.gain = float32(math.Pow(10, db/20))
	a.mu.Unlock()
}

func newAudioIn(rate, channels, bits int, isFloat bool) *audioIn {
	return &audioIn{rate: rate, channels: channels, bits: bits, float: isFloat, gain: 1, now: time.Now}
}

// sample reads input frame i, channel c (0..channels-1) as float.
func (a *audioIn) sample(data []byte, i, c int) float32 {
	bps := a.bits / 8
	off := (i*a.channels + c) * bps
	if off+bps > len(data) {
		return 0
	}
	switch {
	case a.float && a.bits == 32:
		return math.Float32frombits(uint32(data[off]) | uint32(data[off+1])<<8 | uint32(data[off+2])<<16 | uint32(data[off+3])<<24)
	case a.bits == 16:
		return float32(int16(uint16(data[off])|uint16(data[off+1])<<8)) / 32768
	case a.bits == 24:
		v := int32(uint32(data[off])<<8|uint32(data[off+1])<<16|uint32(data[off+2])<<24) >> 8
		return float32(v) / 8388608
	case a.bits == 32:
		v := int32(uint32(data[off]) | uint32(data[off+1])<<8 | uint32(data[off+2])<<16 | uint32(data[off+3])<<24)
		return float32(v) / 2147483648
	}
	return 0
}

func (a *audioIn) stereo(data []byte, i int) (float32, float32) {
	if a.channels == 1 {
		v := a.sample(data, i, 0)
		return v, v
	}
	return a.sample(data, i, 0), a.sample(data, i, 1) // front left/right; others dropped
}

// Push adds frames from the device. silent=true means the device said "silence" (zeros).
// While held (paused) the level meter still moves but only a short lead-in is kept.
func (a *audioIn) Push(data []byte, frames int, silent bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastPush = a.now()
	peak := float32(0)
	step := float64(a.rate) / mixRate
	for {
		i := int(a.pos)
		if i >= frames {
			break
		}
		var l, r float32
		if !silent {
			l, r = a.stereo(data, i)
		}
		// linear interpolation between the previous frame and this one
		frac := float32(a.pos - float64(i))
		var l0, r0 float32
		if i > 0 {
			if !silent {
				l0, r0 = a.stereo(data, i-1)
			}
		} else if a.havePrev {
			l0, r0 = a.prev[0], a.prev[1]
		} else {
			l0, r0 = l, r
		}
		ol := l0 + (l-l0)*frac
		or := r0 + (r-r0)*frac
		if a.rate == mixRate {
			ol, or = l, r
		}
		if a.voice != nil {
			a.voice.feed((ol + or) / 2)
		}
		ol, or = ol*a.gain, or*a.gain
		if v := float32(math.Abs(float64(ol))); v > peak {
			peak = v
		}
		if v := float32(math.Abs(float64(or))); v > peak {
			peak = v
		}
		if a.held {
			a.pre = append(a.pre, ol, or)
		} else {
			a.buf = append(a.buf, ol, or)
		}
		a.pos += step
	}
	a.pos -= float64(frames)
	if frames > 0 {
		if silent {
			a.prev = [2]float32{}
		} else {
			a.prev[0], a.prev[1] = a.stereo(data, frames-1)
		}
		a.havePrev = true
	}
	a.level = math.Max(float64(peak), a.level*0.8)
	if peak > 0.003 {
		a.heard = true
	}
	const leadMax = int(voicePre*mixRate/time.Second) * 2
	if len(a.pre) > leadMax*2 {
		a.pre = append(a.pre[:0], a.pre[len(a.pre)-leadMax:]...)
	}
	// Normally the mixer takes everything every 20 ms. If it falls behind (the device clock
	// running ahead of ours), keep at most 2 s waiting, trimming to the newest 1 s.
	if max := mixRate * 2 * 2; len(a.buf) > max {
		a.buf = append(a.buf[:0], a.buf[len(a.buf)-mixRate*2:]...)
	}
}

// Take removes up to n frames (stereo) into dst (len 2n), leaving zeros where there is none.
func (a *audioIn) Take(dst []float32, n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	have := len(a.buf) / 2
	if have > n {
		have = n
	}
	copy(dst, a.buf[:have*2])
	for i := have * 2; i < n*2; i++ {
		dst[i] = 0
	}
	a.buf = append(a.buf[:0], a.buf[have*2:]...)
	a.taken += int64(n)
}

func (a *audioIn) Level() (float64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.level *= 0.9 // keeps falling when nothing new comes in
	return a.level, a.heard
}

// mixTo16 adds the sources and converts to 16-bit little-endian PCM, with a soft limit so
// loud moments don't crackle.
func mixTo16(srcs [][]float32, n int) []byte {
	out := make([]byte, n*4)
	for i := 0; i < n*2; i++ {
		var v float32
		for _, s := range srcs {
			v += s[i]
		}
		if v > 0.95 || v < -0.95 { // soft clip above -0.5 dB
			v = float32(math.Tanh(float64(v)))
		}
		x := int32(v * 32767)
		if x > 32767 {
			x = 32767
		} else if x < -32768 {
			x = -32768
		}
		out[i*2] = byte(x)
		out[i*2+1] = byte(x >> 8)
	}
	return out
}
