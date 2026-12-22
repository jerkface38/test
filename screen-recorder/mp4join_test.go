package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func ff(t *testing.T, args ...string) string {
	o, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v %s", err, o)
	}
	return string(o)
}

func ptsOf(t *testing.T, path, stream string) []float64 {
	o, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "packet=pts_time", "-of", "csv=p=0", path).Output()
	var out []float64
	for _, l := range strings.Fields(string(o)) {
		v, _ := strconv.ParseFloat(strings.Trim(l, ","), 64)
		out = append(out, v)
	}
	return out
}

// A real recording from Windows (SCREENREC_REAL): right length, and a cut that comes out exact.
func TestRealWindowsFile(t *testing.T) {
	src := os.Getenv("SCREENREC_REAL")
	if src == "" {
		t.Skip()
	}
	sec, err := mp4Seconds(src)
	if err != nil || math.Abs(sec-237.48) > 0.1 {
		t.Fatalf("length %.3f %v", sec, err)
	}
	ts, _ := readMP4(src)
	v := pickTrack(ts, "vide")
	if len(v.samples) != 7124 || !v.samples[30].key || v.samples[29].key {
		t.Fatalf("%d pictures", len(v.samples))
	}
	out := filepath.Join(t.TempDir(), "o.mp4")
	got, err := joinMP4(out, []joinPart{{path: src}}, nil, nil, 30, []span{{100, 900}, {6000, 1 << 40}})
	if err != nil || math.Abs(got-(6000-800)/30.0) > 0.001 {
		t.Fatalf("joined %.3f %v", got, err)
	}
	if e := ff(t, "-i", out, "-t", "20", "-f", "null", "-"); e != "" {
		t.Fatal(e)
	}
	if p := ptsOf(t, out, "v"); len(p) != 5200 || math.Abs(p[5199]-5199/30.0) > 0.001 {
		t.Fatalf("%d pictures", len(p))
	}
}

// Two parts with different sound pitches and a flash each second, joined with cuts.
func TestJoinParts(t *testing.T) {
	d := t.TempDir()
	mk := func(name string, freq, sec int, plain bool) string {
		p := filepath.Join(d, name)
		mv := "frag_keyframe+empty_moov+default_base_moof"
		if plain {
			mv = "0"
		}
		ff(t, "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=s=320x180:r=30:d=%d", sec), "-f", "lavfi", "-i", fmt.Sprintf("sine=f=%d:r=48000:d=%d", freq, sec),
			"-c:v", "libx264", "-preset", "ultrafast", "-g", "30", "-c:a", "aac", "-ac", "2", "-movflags", mv, p)
		return p
	}
	a, b := mk("a.mp4", 300, 10, false), mk("b.mp4", 1200, 6, true)
	side := filepath.Join(d, "s.m4a")
	ff(t, "-f", "lavfi", "-i", "sine=f=600:r=48000:d=16", "-c:a", "aac", "-ac", "2", side)
	out := filepath.Join(d, "o.mp4")
	// part b begins at frame 300; frames 220–300 were a mistake
	sec, err := joinMP4(out, []joinPart{{path: a, frames: seq(300)}, {path: b, base: 300}}, []string{side}, []string{"Microphone"}, 30, []span{{220, 300}})
	if err != nil || math.Abs(sec-400/30.0) > 0.001 {
		t.Fatalf("%.3f %v", sec, err)
	}
	if e := ff(t, "-i", out, "-map", "0", "-f", "null", "-"); e != "" {
		t.Fatal(e)
	}
	p := ptsOf(t, out, "v")
	for i := range p {
		if math.Abs(p[i]-float64(i)/30) > 0.0005 {
			t.Fatalf("picture %d at %.4f", i, p[i])
		}
	}
	if len(p) != 400 {
		t.Fatalf("%d pictures", len(p))
	}
	// the pitch changes where the picture does (7.333 s)
	raw := filepath.Join(d, "o.raw")
	ff(t, "-i", out, "-map", "0:a:0", "-ac", "1", "-ar", "48000", "-f", "s16le", raw)
	pcm, _ := os.ReadFile(raw)
	at := -1.0
	for i := 0; i+960 < len(pcm)/2; i += 240 {
		z := 0
		for k := i + 1; k < i+960; k++ {
			if (int8(pcm[k*2+1]) < 0) != (int8(pcm[k*2-1]) < 0) {
				z++
			}
		}
		if z > 30 {
			at = float64(i)/48000 + 0.01
			break
		}
	}
	if math.Abs(at-220/30.0) > 0.05 {
		t.Fatalf("sound changes at %.3f, picture at %.3f", at, 220/30.0)
	}
	o, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type:stream_disposition=default", "-of", "csv=p=0", out).Output()
	if string(o) != "video,1\naudio,1\naudio,0\n" {
		t.Fatalf("tracks: %q", o)
	}
	// pictures the encoder dropped times for are put back at their real frames
	fr := make([]int64, 300)
	for i := range fr {
		fr[i] = int64(i * 2)
	}
	sec, err = joinMP4(out, []joinPart{{path: a, frames: fr}}, nil, nil, 30, nil)
	if err != nil || math.Abs(sec-599/30.0) > 0.001 {
		t.Fatalf("retimed %.3f %v", sec, err)
	}
	if _, err := joinMP4(out, []joinPart{{path: a}}, nil, nil, 30, []span{{0, 1 << 40}}); err != errNothingLeft {
		t.Fatal(err)
	}
	// a file cut off by a crash still gives what was written
	x, _ := os.ReadFile(a)
	os.WriteFile(a, x[:len(x)*2/3], 0o644)
	if sec, err = joinMP4(out, []joinPart{{path: a}}, nil, nil, 30, nil); err != nil || sec < 3 {
		t.Fatalf("cut-off file: %.2f %v", sec, err)
	}
}

func seq(n int) []int64 {
	s := make([]int64, n)
	for i := range s {
		s[i] = int64(i)
	}
	return s
}

func atof(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
