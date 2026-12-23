//go:build !windows

package main

import (
	"math"
	"testing"
)

func TestMarks(t *testing.T) {
	// 30 fps; 2 s to 4 s and 3 s to 5 s are cut (they overlap): marks at 1, 3, 6 and 9 s.
	got := marksAfter([]int64{30, 90, 180, 270}, []span{{60, 120}, {90, 150}}, 30)
	want := []float64{1, 3, 6}
	if len(got) != 3 {
		t.Fatal(got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 0.001 {
			t.Fatal(got)
		}
	}
}

func TestRecMarks(t *testing.T) {
	t.Parallel()
	r, b, _ := startFake(t, NativeOpts{System: true})
	b.until(2)
	r.Mark()
	if n, _ := r.Mark(); n != 1 {
		t.Fatal("a double press made two")
	}
	b.until(5)
	r.Mark()
	b.until(6)
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if m := r.Marks(); len(m) != 2 || math.Abs(m[0]-2) > 0.3 || math.Abs(m[1]-5) > 0.3 {
		t.Fatal(m)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{`a/b\c:d`: "abcd", " my video. ": "my video", "con": "_con", "..": "", "Building Kerf #3": "Building Kerf #3", "日本": "日本"} {
		if got := cleanName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSetFormat(t *testing.T) { // the sound device changed to another format mid-way
	a := newAudioIn(48000, 2, 32, true)
	a.Push(make([]byte, 480*8), 480, false)
	a.setFormat(newAudioIn(44100, 1, 16, false))
	a.Push(make([]byte, 441*2), 441, false)
	if n := len(a.buf) / 2; n < 955 || n > 962 {
		t.Fatalf("%d frames, want about 960", n)
	}
}

func TestNoRoom(t *testing.T) {
	const gb = 1 << 30
	if noRoom(-1, NativeStatus{}) || noRoom(gb, NativeStatus{Bytes: 5 * gb}) || !noRoom(100<<20, NativeStatus{}) || !noRoom(4*gb, NativeStatus{Bytes: 5 * gb, Cuts: 1}) {
		t.Fatal("wrong")
	}
}
