package main

import (
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// SCREENREC_MEDIA points at a folder of recordings made by the browser test.
func TestFixDurations(t *testing.T) {
	dir := os.Getenv("SCREENREC_MEDIA")
	if dir == "" {
		t.Skip("no media")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, src := range files {
		ext := filepath.Ext(src)
		if ext != ".mp4" && ext != ".webm" {
			continue
		}
		dst := filepath.Join(t.TempDir(), "x"+ext)
		in, _ := os.Open(src)
		out, _ := os.Create(dst)
		io.Copy(out, in)
		in.Close()
		out.Close()
		// what ffmpeg says the streams last, from the timestamps of every packet
		o, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "packet=pts_time,duration_time", "-of", "csv=p=0", src).Output()
		real := 0.0
		for _, ln := range strings.Split(strings.TrimSpace(string(o)), "\n") {
			parts := strings.Split(ln, ",")
			p, _ := strconv.ParseFloat(parts[0], 64)
			d := 0.0
			if len(parts) > 1 {
				d, _ = strconv.ParseFloat(parts[1], 64)
			}
			if p+d > real {
				real = p + d
			}
		}
		if err := fixMP4Duration(dst, 1.0); err != nil { // a wrong guess: the file's own times must win
			t.Fatalf("%s: %v", src, err)
		}
		o, _ = exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", dst).Output()
		d, err := strconv.ParseFloat(strings.TrimSpace(string(o)), 64)
		if err != nil || d < real-0.1 || d > real+0.1 {
			t.Errorf("%s: duration after fix %q, packets end at %.3f", src, o, real)
		}
		if ext == ".mp4" {
			hd, _ := mp4HeaderLength(dst)
			if hd < real-0.1 || hd > real+0.1 {
				t.Errorf("%s: mvhd says %.3f, packets end at %.3f", src, hd, real)
			}
		}
		// still decodes all the way through
		if o, err := exec.Command("ffmpeg", "-v", "error", "-i", dst, "-f", "null", "-").CombinedOutput(); err != nil || len(o) > 0 {
			t.Errorf("%s: decode errors: %s %v", src, o, err)
		}
		t.Logf("%s → %.3f s", filepath.Base(src), d)
	}
}

// mp4HeaderLength reads the length written in mvhd and mehd (they must agree).
func mp4HeaderLength(path string) (float64, error) {
	b, _ := os.ReadFile(path)
	top, _ := readBoxes(b, 0, len(b))
	for _, k := range top {
		if k.typ != "moov" {
			continue
		}
		kids, _ := readBoxes(b, k.start+8, k.end)
		var scale uint32
		var mv, me uint64
		for _, c := range kids {
			p := c.start + 8
			if c.typ == "mvhd" {
				scale = binary.BigEndian.Uint32(b[p+20:])
				mv = binary.BigEndian.Uint64(b[p+24:])
			}
			if c.typ == "mvex" {
				mk, _ := readBoxes(b, p, c.end)
				for _, m := range mk {
					if m.typ == "mehd" {
						me = binary.BigEndian.Uint64(b[m.start+12:])
					}
				}
			}
		}
		if mv != me {
			return 0, nil
		}
		return float64(mv) / float64(scale), nil
	}
	return 0, nil
}
