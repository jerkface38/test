package main

// The server side of: the webcam picture, "I messed up", and keeping the last 30 seconds.

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const replaySeconds = 30

func (a *App) partsDir() string {
	d := filepath.Join(a.dataDir, "parts")
	_ = os.MkdirAll(d, 0o755)
	return d
}

// clearReplayFiles removes what an earlier run was keeping. Parts of a real recording that
// never got joined (a crash) are left alone.
func (a *App) clearReplayFiles() {
	es, _ := os.ReadDir(a.partsDir())
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "replay") {
			os.Remove(filepath.Join(a.partsDir(), e.Name()))
		}
	}
}

func (a *App) recOptsLocked(src, path string) NativeOpts {
	st := a.settings
	if src == "" {
		src = st.Source
	}
	o := NativeOpts{Source: src, Path: path, FPS: st.FPS, Quality: st.Quality, MaxH: st.MaxH,
		System: st.SystemAudio, Mic: st.Mic, MicID: st.NativeMicID, MicBoostDB: st.MicBoostDB,
		VoiceOnly: st.VoiceOnly && st.Mic, VoiceHold: st.VoiceHold, VoiceFast: st.VoiceFast,
		Zoom: st.Zoom, Tracks: st.Tracks, Denoise: st.Denoise, TempDir: a.partsDir()}
	if st.Quality == "custom" {
		o.Bitrate = int(st.BitrateMbps * 1e6)
	}
	if !strings.HasPrefix(src, "window:") {
		o.Private = append([]string(nil), st.Private...)
	}
	if st.Cam {
		a.cam.set(st.CamPos, st.CamSize, st.CamShape)
		o.Cam = a.cam
	}
	return o
}

// syncReplay starts or stops keeping the last seconds, to match the settings and whether a
// recording is going on. Changed settings restart it.
func (a *App) syncReplay() {
	a.replayMu.Lock()
	defer a.replayMu.Unlock()
	a.mu.Lock()
	want := a.settings.Replay && a.native == nil && !a.busy && !a.updating && a.plat.Native() != nil && a.settings.Engine == "windows"
	var o NativeOpts
	key := ""
	if want {
		o = a.recOptsLocked("", filepath.Join(a.partsDir(), "replay "+strconv.FormatInt(time.Now().UnixNano(), 36)+".mp4"))
		o.Replay, o.VoiceOnly, o.VoiceFast, o.Tracks, o.Zoom = replaySeconds, false, 0, false, 0
		k := o
		k.Path, k.Cam = "", nil
		key = replayKey(k)
	}
	same := a.replay != nil && key == a.replayKey
	a.mu.Unlock()
	if same {
		return
	}
	a.stopReplay()
	if !want {
		return
	}
	r, err := a.plat.Native().Start(o)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.replayErr = ""
	if err != nil {
		a.replayErr = err.Error()
		log.Printf("keeping the last seconds didn't start: %v", err)
		return
	}
	a.replay, a.replayKey = r, key
}

func replayKey(o NativeOpts) string {
	return strings.Join([]string{o.Source, strconv.Itoa(o.FPS), o.Quality, strconv.Itoa(o.Bitrate), strconv.Itoa(o.MaxH),
		strconv.FormatBool(o.System), strconv.FormatBool(o.Mic), o.MicID, strconv.FormatFloat(o.MicBoostDB, 'f', 0, 64),
		strconv.FormatBool(o.Denoise), strings.Join(o.Private, "|")}, ";")
}

func (a *App) stopReplay() {
	a.mu.Lock()
	r := a.replay
	a.replay, a.replayKey = nil, ""
	a.mu.Unlock()
	if r != nil {
		r.Stop()
	}
}

func (a *App) saveLast() (*RecentItem, error) {
	a.replayMu.Lock()
	defer a.replayMu.Unlock()
	a.mu.Lock()
	r := a.replay
	if r == nil {
		a.mu.Unlock()
		return nil, errors.New("turn on \"Keep the last 30 seconds\" first")
	}
	file, err := a.newFileLocked("mp4")
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	file.f.Close()
	sec, err := r.SaveLast(file.path)
	if err != nil {
		if fi, e := os.Stat(file.path); e == nil && fi.Size() == 0 {
			os.Remove(file.path)
		}
		return nil, err
	}
	return a.addRecent(file, sec), nil
}

func (a *App) addRecent(file *recording, seconds float64, marks ...Mark) *RecentItem {
	var size int64
	if fi, err := os.Stat(file.path); err == nil {
		size = fi.Size()
	}
	it := RecentItem{Path: file.path, Name: file.name, Seconds: seconds, Bytes: size, When: file.started.Format(time.RFC3339), Marks: marks}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings.Recent = append([]RecentItem{it}, a.settings.Recent...)
	if len(a.settings.Recent) > 8 {
		a.settings.Recent = a.settings.Recent[:8]
	}
	_ = a.saveSettings()
	return &it
}

func (a *App) extraRoutes(api func(string, func(http.ResponseWriter, *http.Request))) {
	api("cam", func(w http.ResponseWriter, r *http.Request) {
		cw, _ := strconv.Atoi(r.URL.Query().Get("w"))
		ch, _ := strconv.Atoi(r.URL.Query().Get("h"))
		if cw < 16 || ch < 16 || cw > 1920 || ch > 1080 {
			fail(w, 400, "bad size")
			return
		}
		b := make([]byte, cw*ch*4)
		if _, err := io.ReadFull(r.Body, b); err != nil {
			fail(w, 400, "short picture")
			return
		}
		a.cam.put(b, cw, ch)
		w.WriteHeader(204)
	})
	rec := func(w http.ResponseWriter) NativeRec {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.native == nil {
			fail(w, 409, "Not recording.")
		}
		return a.native
	}
	api("native/mark", func(w http.ResponseWriter, r *http.Request) {
		if n := rec(w); n != nil {
			c, err := n.Mark()
			if err != nil {
				fail(w, 409, err.Error())
				return
			}
			writeJSON(w, map[string]any{"count": c})
		}
	})
	api("native/messup", func(w http.ResponseWriter, r *http.Request) {
		if n := rec(w); n != nil {
			sec, err := n.MessUp()
			if err != nil {
				fail(w, 409, err.Error())
				return
			}
			writeJSON(w, map[string]any{"seconds": sec})
		}
	})
	api("native/putback", func(w http.ResponseWriter, r *http.Request) {
		if n := rec(w); n != nil {
			if err := n.PutBack(); err != nil {
				fail(w, 409, err.Error())
				return
			}
			writeJSON(w, map[string]any{"ok": true})
		}
	})
	api("replay/sync", func(w http.ResponseWriter, r *http.Request) {
		a.syncReplay()
		a.mu.Lock()
		defer a.mu.Unlock()
		writeJSON(w, map[string]any{"on": a.replay != nil, "error": a.replayErr})
	})
	api("replay/save", func(w http.ResponseWriter, r *http.Request) {
		it, err := a.saveLast()
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		writeJSON(w, map[string]any{"item": it, "state": a.stateLocked()})
	})
}
