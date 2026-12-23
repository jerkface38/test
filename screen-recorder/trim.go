package main

// Trimming a finished recording: keep one piece, or cut a piece out. The result is a new file
// next to the original, which is never touched. Nothing is re-encoded, so a piece can only
// start at a key picture (Windows writes one every second).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type trimInfo struct {
	Seconds float64   `json:"seconds"`
	Keys    []float64 `json:"keys"`

	fps    int
	frames []int64
	keyAt  []int64
	sounds []joinSide
}

var errCantTrim = errors.New("this file can't be trimmed here (only MP4s made by this app)")

func readTrimInfo(path string) (*trimInfo, error) {
	if !strings.EqualFold(filepath.Ext(path), ".mp4") {
		return nil, errCantTrim
	}
	ts, err := readMP4(path)
	if err != nil {
		return nil, err
	}
	v := pickTrack(ts, "vide")
	if v == nil || v.scale == 0 {
		return nil, errCantTrim
	}
	durs := make([]float64, 0, len(v.samples))
	for _, s := range v.samples {
		if s.cts != v.samples[0].cts { // pictures stored out of order
			return nil, errCantTrim
		}
		durs = append(durs, float64(s.dur))
	}
	sort.Float64s(durs)
	t := &trimInfo{fps: 30}
	if d := durs[len(durs)/2]; d > 0 {
		t.fps = max(1, min(240, int(math.Round(float64(v.scale)/d))))
	}
	last := int64(-1)
	for _, s := range v.samples {
		f := max(last+1, int64(math.Round(float64(s.dts)/float64(v.scale)*float64(t.fps))))
		t.frames = append(t.frames, f)
		if s.key {
			t.keyAt = append(t.keyAt, f)
			t.Keys = append(t.Keys, float64(f)/float64(t.fps))
		}
		last = f
	}
	t.Seconds = float64(last+1) / float64(t.fps)
	names := []string{"Everything", "Microphone", "Computer sound"}
	for n := 0; ; n++ {
		a := pickSound(ts, n)
		if a == nil {
			break
		}
		if a.scale != mixRate || a.samples[0].dur != 1024 {
			return nil, errCantTrim
		}
		if n > 0 {
			t.sounds = append(t.sounds, joinSide{path: path, name: names[min(n, 2)], track: n})
		}
	}
	return t, nil
}

// key is the last key picture at or before a moment.
func (t *trimInfo) key(sec float64) int64 {
	f := int64(math.Round(sec * float64(t.fps)))
	best := int64(0)
	for _, k := range t.keyAt {
		if k <= f {
			best = k
		}
	}
	return best
}

const forever = int64(1) << 40

func (t *trimInfo) cuts(from, to float64, keep bool) ([]span, error) {
	if math.IsNaN(from) || math.IsNaN(to) || from < 0 || to <= from {
		return nil, errors.New("pick a piece first")
	}
	atEnd := to >= t.Seconds-0.5/float64(t.fps)
	end := int64(math.Round(to * float64(t.fps)))
	if keep {
		start := t.key(from)
		if start == 0 && atEnd {
			return nil, errors.New("that's the whole recording, so there's nothing to trim")
		}
		c := []span{}
		if start > 0 {
			c = append(c, span{0, start})
		}
		if !atEnd {
			c = append(c, span{end, forever})
		}
		return c, nil
	}
	start := int64(math.Round(from * float64(t.fps)))
	if atEnd {
		if start == 0 {
			return nil, errNothingLeft
		}
		return []span{{start, forever}}, nil
	}
	if end = t.key(to); end <= start {
		return nil, errors.New("that piece is too short to cut out; make it at least a second")
	}
	return []span{{start, end}}, nil
}

func trimName(dir, name string) (*recording, error) {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if i := strings.LastIndex(base, " (trimmed"); i > 0 {
		base = base[:i]
	}
	for n := 1; n < 100; n++ {
		nm := base + " (trimmed).mp4"
		if n > 1 {
			nm = fmt.Sprintf("%s (trimmed %d).mp4", base, n)
		}
		p := filepath.Join(dir, nm)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return &recording{f: f, path: p, name: nm, started: time.Now()}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return nil, errors.New("too many trimmed copies of this one already")
}

// trimFile returns the new file, its length and the frames that were left out (with the frame rate).
func trimFile(path string, from, to float64, keep bool) (*recording, float64, error) {
	out, sec, _, _, err := trimCut(path, from, to, keep)
	return out, sec, err
}

func trimCut(path string, from, to float64, keep bool) (*recording, float64, []span, int, error) {
	t, err := readTrimInfo(path)
	if err != nil {
		return nil, 0, nil, 0, err
	}
	cuts, err := t.cuts(from, to, keep)
	if err != nil {
		return nil, 0, nil, 0, err
	}
	out, err := trimName(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, 0, nil, 0, err
	}
	out.f.Close()
	sec, err := joinMP4(out.path, []joinPart{{path: path, frames: t.frames}}, t.sounds, t.fps, cuts)
	if err != nil {
		os.Remove(out.path)
		return nil, 0, nil, 0, err
	}
	log.Printf("trimmed %s: %.2f s to %.2f s (keep %v), %.2f s left", filepath.Base(path), from, to, keep, sec)
	return out, sec, cuts, t.fps, nil
}

func (a *App) trimRoutes(api func(string, func(http.ResponseWriter, *http.Request))) {
	known := func(w http.ResponseWriter, path string) bool { // only files in the list
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, it := range a.settings.Recent {
			if it.Path == path {
				return true
			}
		}
		fail(w, 400, "not a recording in the list")
		return false
	}
	api("media", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("path")
		if !known(w, p) {
			return
		}
		f, err := os.Open(p)
		if err != nil {
			fail(w, 404, "The file isn't there any more.")
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", time.Time{}, f)
	})
	api("trim/info", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("path")
		if !known(w, p) {
			return
		}
		t, err := readTrimInfo(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				err = errors.New("The file isn't there any more.")
			}
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, t)
	})
	api("trim", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Path     string
			From, To float64
			Keep     bool
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
			fail(w, 400, "bad request")
			return
		}
		if !known(w, q.Path) {
			return
		}
		a.mu.Lock()
		busy := a.native != nil || a.busy || len(a.recs) > 0
		a.mu.Unlock()
		if busy {
			fail(w, 409, "Stop recording first.")
			return
		}
		file, sec, cuts, fps, err := trimCut(q.Path, q.From, q.To, q.Keep)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		var marks []Mark
		a.mu.Lock()
		for _, it := range a.settings.Recent {
			if it.Path != q.Path {
				continue
			}
			for _, m := range it.Marks {
				if at := marksAfter([]int64{int64(m.At * float64(fps))}, cuts, fps); len(at) == 1 {
					marks = append(marks, Mark{at[0], m.Name})
				}
			}
		}
		a.mu.Unlock()
		it := a.addRecent(file, sec, marks...)
		a.mu.Lock()
		defer a.mu.Unlock()
		writeJSON(w, map[string]any{"item": it, "state": a.stateLocked()})
	})
}
