package main

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func probeFrames(t *testing.T, p string) {
	t.Helper()
	if b, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", p, "-map", "0", "-f", "null", "-").CombinedOutput(); err != nil || len(b) > 0 {
		t.Fatalf("doesn't decode cleanly: %v %s", err, b)
	}
}

func TestTrim(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "Screen Recording 1.mp4")
	// 10 s, a key picture a second, and three sound tracks like Separate sound tracks makes
	c := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x180:r=30:d=10", "-f", "lavfi", "-i", "sine=440:r=48000:d=10",
		"-map", "0", "-map", "1", "-map", "1", "-map", "1", "-c:v", "libx264", "-bf", "0", "-g", "30", "-pix_fmt", "yuv420p", "-c:a", "aac", src)
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	before, _ := os.ReadFile(src)
	for _, x := range []struct {
		from, to float64
		keep     bool
		want     float64
	}{{3, 7, true, 4}, {3.5, 7, true, 4}, {0, 6, true, 6}, {4, 10, true, 6}, {2, 5, false, 7}, {0, 3, false, 7}, {8, 10, false, 8}} {
		out, sec, err := trimFile(src, x.from, x.to, x.keep)
		if err != nil || math.Abs(sec-x.want) > 0.05 {
			t.Fatalf("%+v: %.2f s, %v", x, sec, err)
		}
		probeFrames(t, out.path)
		if ts, _ := readMP4(out.path); len(ts) != 4 {
			t.Fatalf("%d tracks", len(ts))
		}
		if again, _, err := trimFile(out.path, 1, 3, true); err != nil { // trimming a trimmed one
			t.Fatal(err)
		} else {
			probeFrames(t, again.path)
		}
	}
	for _, x := range []struct {
		from, to float64
		keep     bool
	}{{0, 10, true}, {0, 10, false}, {2.1, 2.6, false}, {5, 5, true}} {
		if _, _, err := trimFile(src, x.from, x.to, x.keep); err == nil {
			t.Fatalf("%+v should be refused", x)
		}
	}
	if after, _ := os.ReadFile(src); string(after) != string(before) {
		t.Fatal("the original changed")
	}
}

func TestTrimRealWindowsFile(t *testing.T) {
	src := os.Getenv("SCREENREC_REAL")
	if src == "" {
		t.Skip("set SCREENREC_REAL")
	}
	p := filepath.Join(t.TempDir(), "real.mp4")
	if err := os.Symlink(src, p); err != nil {
		t.Fatal(err)
	}
	out, sec, err := trimFile(p, 60, 80, false)
	if err != nil || math.Abs(sec-(237.48-20)) > 0.3 {
		t.Fatal(sec, err)
	}
	short, sec, err := trimFile(out.path, 50, 70, true)
	if err != nil || math.Abs(sec-20) > 0.2 {
		t.Fatal(sec, err)
	}
	probeFrames(t, short.path)
}
