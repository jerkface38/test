package main

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func sineBytes(rate, ch, bits int, isFloat bool, freq float64, frames int, start int) []byte {
	bps := bits / 8
	b := make([]byte, frames*ch*bps)
	for i := 0; i < frames; i++ {
		v := 0.5 * math.Sin(2*math.Pi*freq*float64(start+i)/float64(rate))
		for c := 0; c < ch; c++ {
			off := (i*ch + c) * bps
			switch {
			case isFloat:
				binary.LittleEndian.PutUint32(b[off:], math.Float32bits(float32(v)))
			case bits == 16:
				binary.LittleEndian.PutUint16(b[off:], uint16(int16(v*32767)))
			case bits == 24:
				x := int32(v * 8388607)
				b[off], b[off+1], b[off+2] = byte(x), byte(x>>8), byte(x>>16)
			case bits == 32:
				binary.LittleEndian.PutUint32(b[off:], uint32(int32(v*2147483647)))
			}
		}
	}
	return b
}

// Every common device format comes out as 48 kHz stereo with the right length and pitch.
func TestAudioInFormats(t *testing.T) {
	cases := []struct {
		rate, ch, bits int
		float          bool
	}{{48000, 2, 32, true}, {44100, 2, 32, true}, {44100, 1, 16, false}, {96000, 8, 24, false}, {16000, 1, 32, false}, {48000, 6, 16, false}}
	for _, c := range cases {
		a := newAudioIn(c.rate, c.ch, c.bits, c.float)
		// 1 second, in uneven packets like a real device
		sent := 0
		for sent < c.rate {
			n := 441 + sent%97
			if sent+n > c.rate {
				n = c.rate - sent
			}
			a.Push(sineBytes(c.rate, c.ch, c.bits, c.float, 440, n, sent), n, false)
			sent += n
		}
		got := len(a.buf) / 2
		if got < mixRate-2 || got > mixRate+2 {
			t.Errorf("%+v: %d frames, want %d", c, got, mixRate)
		}
		// pitch: count rising zero crossings on the left channel → about 440
		cross := 0
		for i := 1; i < got; i++ {
			if a.buf[(i-1)*2] < 0 && a.buf[i*2] >= 0 {
				cross++
			}
		}
		if cross < 436 || cross > 444 {
			t.Errorf("%+v: %d cycles, want 440", c, cross)
		}
		// level: 0.5 sine
		lvl, heard := a.Level()
		if !heard || lvl < 0.4 || lvl > 0.55 {
			t.Errorf("%+v: level %.2f heard %v", c, lvl, heard)
		}
		// left == right for mono, and nothing near full scale
		for i := 0; i < got; i++ {
			if math.Abs(float64(a.buf[i*2])) > 0.51 {
				t.Fatalf("%+v: sample %d too loud: %f", c, i, a.buf[i*2])
			}
		}
	}
}

func TestAudioInSilenceAndPause(t *testing.T) {
	a := newAudioIn(48000, 2, 32, true)
	a.Push(make([]byte, 480*8), 480, true)
	if len(a.buf) != 960 {
		t.Fatalf("silence: %d", len(a.buf))
	}
	if _, heard := a.Level(); heard {
		t.Fatal("silence counted as sound")
	}
	a.close()
	a.Push(sineBytes(48000, 2, 32, true, 440, 480, 0), 480, false) // paused
	if len(a.buf) != 960 {
		t.Fatalf("paused input was kept: %d", len(a.buf))
	}
	if lvl, _ := a.Level(); lvl < 0.3 {
		t.Fatalf("meter should still move while paused: %.2f", lvl)
	}
	a.open(480, 0, time.Now())
	dst := make([]float32, 2000)
	a.Take(dst, 1000) // more than there is: the rest is zeros
	if len(a.buf) != 0 || dst[1999] != 0 {
		t.Fatal("take")
	}
	// a device running fast can't make the buffer grow without end
	for i := 0; i < 300; i++ {
		a.Push(sineBytes(48000, 2, 32, true, 440, 480, 0), 480, false)
	}
	if len(a.buf) > mixRate*4 {
		t.Fatalf("buffer grew to %d", len(a.buf))
	}
}

func TestMix(t *testing.T) {
	x := []float32{0.6, -0.6, 0.1, 0}
	y := []float32{0.6, -0.6, 0.1, 0}
	b := mixTo16([][]float32{x, y}, 2)
	first := int16(binary.LittleEndian.Uint16(b))
	if first < 26000 || first > 32767 {
		t.Fatalf("loud mix not limited softly: %d", first)
	}
	if v := int16(binary.LittleEndian.Uint16(b[4:])); v < 6500 || v > 6600 {
		t.Fatalf("quiet mix changed: %d", v)
	}
}

func TestPauseClock(t *testing.T) {
	c := newPauseClock()
	time.Sleep(60 * time.Millisecond)
	c.Pause(true)
	a := c.Active()
	time.Sleep(80 * time.Millisecond)
	if d := c.Active() - a; d != 0 {
		t.Fatalf("clock moved while paused: %v", d)
	}
	c.Pause(false)
	time.Sleep(40 * time.Millisecond)
	if got := c.Active(); got < 95*time.Millisecond || got > 140*time.Millisecond {
		t.Fatalf("active %v", got)
	}
}

func TestBitrateMatchesPage(t *testing.T) {
	if b := bitrateFor(2560, 1440, 60, "standard"); b != 7741440 {
		t.Fatalf("1440p60 standard %d", b)
	}
	if b := bitrateFor(3840, 2160, 60, "high"); b != 16e6 {
		t.Fatalf("4k cap %d", b)
	}
}
