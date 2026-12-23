package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var AppVersion = "1.8.0" // set at build time with -X main.AppVersion=…

// Fixed port so a second copy can find the first one and bring it to the front.

//go:embed web
var webFiles embed.FS

// ---------- settings ----------

type RecentItem struct {
	Path    string  `json:"path"`
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Bytes   int64   `json:"bytes"`
	When    string  `json:"when"`
	Marks   []Mark  `json:"marks,omitempty"`
}

// Mark is a chapter: where it starts in the video, and its name.
type Mark struct {
	At   float64 `json:"at"`
	Name string  `json:"name"`
}

type Settings struct {
	Folder          string       `json:"folder"` // "" = the default (Videos\Screen Recordings)
	Format          string       `json:"format"` // mp4 | webm
	FPS             int          `json:"fps"`    // 30 | 60
	Quality         string       `json:"quality"`
	SystemAudio     bool         `json:"systemAudio"`
	Mic             bool         `json:"mic"`
	MicID           string       `json:"micId"`
	Engine          string       `json:"engine"`      // windows (records by itself) | browser (the old picker)
	Source          string       `json:"source"`      // what to record: "screen:1" or "window:<handle>"
	NativeMicID     string       `json:"nativeMicId"` // microphone for the windows engine ("" = default)
	MaxH            int          `json:"maxH"`        // largest video height: 0 = full size, 1440, 1080, 720
	BitrateMbps     float64      `json:"bitrateMbps"` // used when Quality is "custom"
	MicBoostDB      float64      `json:"micBoostDb"`  // 0 to 24
	VoiceOnly       bool         `json:"voiceOnly"`   // record only while a voice is heard
	VoiceHold       float64      `json:"voiceHold"`   // seconds to keep going after it stops
	Zoom            float64      `json:"zoom"`        // zoom in on clicks: 0 (off), 1.5, 2 or 3
	Tracks          bool         `json:"tracks"`      // microphone and computer sound as extra tracks
	Denoise         bool         `json:"denoise"`     // reduce background noise in the microphone
	Private         []string     `json:"private"`     // programs whose windows are covered
	Cam             bool         `json:"cam"`
	CamID           string       `json:"camId"`
	CamPos          string       `json:"camPos"`    // tl tr bl br
	CamSize         string       `json:"camSize"`   // small medium large
	CamShape        string       `json:"camShape"`  // circle box
	Replay          bool         `json:"replay"`    // keep the last 30 seconds ready to save
	VoiceFast       int          `json:"voiceFast"` // speed of the rest: 0 (left out), 8, 16 or 32
	HideWhileRec    bool         `json:"hideWhileRecording"`
	ShowAfterStop   bool         `json:"showAfterStop"`
	LastSeenVersion string       `json:"lastSeenVersion"`
	Recent          []RecentItem `json:"recent"`
}

func defaultSettings() Settings {
	return Settings{Format: "mp4", FPS: 30, Quality: "standard", SystemAudio: true,
		Engine: "windows", Source: "screen:1", HideWhileRec: true, ShowAfterStop: true,
		BitrateMbps: 8, MicBoostDB: 12, VoiceHold: 2, VoiceFast: 16,
		CamPos: "br", CamSize: "medium", CamShape: "circle"}
}

type App struct {
	phone *phoneLink // the phone camera (only in Phone and Screen Recorder)

	mu         sync.Mutex
	dataDir    string
	settings   Settings
	token      string
	port       int
	recs       map[string]*recording
	plat       Platform
	busy       bool      // a recording is in progress (reported by the page)
	native     NativeRec // the recording in progress with the windows engine
	nativeFile *recording
	cam        *camOverlay
	hotkeys    map[string]string // the letter each shortcut got
	replayMu   sync.Mutex        // one start, stop or save of the last seconds at a time
	replay     NativeRec
	replayKey  string
	replayErr  string
	updating   bool
}

type recording struct {
	f       *os.File
	path    string
	name    string
	nextSeq int
	bytes   int64
	started time.Time
}

// Platform is what differs between the real Windows program and the Linux test build.
type Platform interface {
	VideosDir() string
	PickFolder(start string) (string, bool, error)
	Open(path string) error
	Reveal(path string) error
	Window(action string)
	SetTitle(title string)
	Quit()
	Native() NativeEngine                            // records by itself; nil if this build can't
	Monitors() int                                   // how many screens there are
	DiskFree(dir string) int64                       // bytes left, -1 = unknown
	SearchDirs() []string                            // where to look for a newer version
	Pill(on bool, text string, paused, waiting bool) // the small floating control that isn't recorded
}

func (a *App) settingsPath() string { return filepath.Join(a.dataDir, "settings.json") }

func (a *App) loadSettings() {
	a.settings = defaultSettings()
	b, err := os.ReadFile(a.settingsPath())
	if err == nil {
		_ = json.Unmarshal(b, &a.settings)
	}
	if a.settings.Format != "webm" {
		a.settings.Format = "mp4"
	}
	if a.settings.FPS != 60 {
		a.settings.FPS = 30
	}
	a.fixSettings(&a.settings)
}

// saveSettings writes to a temp file and renames it, so a crash never leaves half a file.
func (a *App) saveSettings() error {
	b, _ := json.MarshalIndent(a.settings, "", "  ")
	tmp := a.settingsPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, a.settingsPath())
}

func (a *App) fixSettings(s *Settings) {
	if s.Engine != "browser" {
		s.Engine = "windows"
	}
	if a.plat.Native() == nil {
		s.Engine = "browser"
	}
	if !strings.HasPrefix(s.Source, "screen:") && !strings.HasPrefix(s.Source, "window:") &&
		!strings.HasPrefix(s.Source, "region:") {
		s.Source = "screen:1"
	}
	switch s.Quality {
	case "small", "standard", "high", "custom":
	default:
		s.Quality = "standard"
	}
	if s.BitrateMbps < 1 || s.BitrateMbps > 80 {
		s.BitrateMbps = 8
	}
	switch s.MaxH {
	case 0, 1440, 1080, 720:
	default:
		s.MaxH = 0
	}
	if s.MicBoostDB < 0 || s.MicBoostDB > 24 {
		s.MicBoostDB = 12
	}
	switch s.Zoom {
	case 0, 1.5, 2, 3:
	default:
		s.Zoom = 0
	}
	switch s.VoiceFast {
	case 0, 8, 16, 32:
	default:
		s.VoiceFast = 16
	}
	if s.VoiceHold < 1 || s.VoiceHold > 10 {
		s.VoiceHold = 2
	}
}

func (a *App) defaultFolder() string {
	return filepath.Join(a.plat.VideosDir(), saveTo)
}

func (a *App) folder() string {
	if a.settings.Folder != "" {
		return a.settings.Folder
	}
	return a.defaultFolder()
}

// fileName follows Snipping Tool's naming: "Screen Recording 2026-12-20 142133.mp4".
func fileName(t time.Time, ext string, n int) string {
	base := "Screen Recording " + t.Format("2006-01-02 150405")
	if n > 1 {
		base += fmt.Sprintf(" (%d)", n)
	}
	return base + "." + ext
}

// ---------- server ----------

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// listen takes the fixed port. If another copy already has it, an older copy is asked
// to close (when it isn't recording) so this newer one takes over; otherwise the running
// copy is asked to show itself and ok=false is returned.
func listen() (net.Listener, int, bool) {
	addr := fmt.Sprintf("127.0.0.1:%d", fixedPort)
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln, fixedPort, true
	}
	c := http.Client{Timeout: 2 * time.Second}
	get := func(q string) string {
		r, err := c.Get(fmt.Sprintf("http://%s/hello?%s", addr, q))
		if err != nil {
			return ""
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	if hello := get("v=1"); strings.HasPrefix(hello, helloName) {
		running := strings.TrimSpace(strings.TrimPrefix(hello, helloName))
		if versionLess(running, AppVersion) && get("quit=1") == "quitting" {
			for i := 0; i < 50; i++ {
				time.Sleep(100 * time.Millisecond)
				if ln, err = net.Listen("tcp", addr); err == nil {
					return ln, fixedPort, true
				}
			}
		} else {
			get("show=1")
			return nil, 0, false
		}
	}
	ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, true
}

// versionLess compares versions like "1.2.10" < "1.10.0".
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (a *App) stateLocked() map[string]any {
	f := a.folder()
	st, err := os.Stat(f)
	exists := err == nil && st.IsDir()
	// Recordings deleted or moved outside the app drop out of the list.
	keep := a.settings.Recent[:0]
	for _, r := range a.settings.Recent {
		if _, err := os.Stat(r.Path); err == nil {
			keep = append(keep, r)
		}
	}
	a.settings.Recent = keep
	return map[string]any{
		"version":       AppVersion,
		"settings":      a.settings,
		"folder":        f,
		"defaultFolder": a.defaultFolder(),
		"folderExists":  exists,
		"monitors":      a.plat.Monitors(),
		"native":        a.plat.Native() != nil,
		"hotkeys":       a.hotkeys,
	}
}

func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFiles, "web")
	static := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/" && homePage != "index.html" {
			b, _ := webFiles.ReadFile("web/" + homePage)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(b)
			return
		}
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("quit") == "1" {
			a.mu.Lock()
			busy := a.busy || len(a.recs) > 0 || a.native != nil
			a.mu.Unlock()
			if busy {
				io.WriteString(w, "busy")
				a.plat.Window("restore")
				return
			}
			io.WriteString(w, "quitting")
			go func() { time.Sleep(100 * time.Millisecond); a.plat.Quit() }()
			return
		}
		if q.Get("show") == "1" {
			a.plat.Window("restore")
		}
		io.WriteString(w, helloName+AppVersion)
	})

	api := func(path string, h func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc("/api/"+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Token") != a.token && r.URL.Query().Get("t") != a.token {
				fail(w, 403, "bad token")
				return
			}
			if r.Method != http.MethodPost && path != "state" && path != "sources" && path != "thumb" &&
				path != "mics" && path != "native/status" && path != "media" && path != "trim/info" && path != "phone/info" && path != "phone/poll" {
				fail(w, 405, "POST only")
				return
			}
			h(w, r)
		})
	}
	readJSON := func(r *http.Request, v any) error {
		return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
	}

	api("state", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		writeJSON(w, a.stateLocked())
	})

	api("settings", func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		if err := readJSON(r, &s); err != nil {
			fail(w, 400, err.Error())
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		s.Recent = a.settings.Recent // the list is only changed by the server
		if s.Format != "webm" {
			s.Format = "mp4"
		}
		if s.FPS != 60 {
			s.FPS = 30
		}
		a.fixSettings(&s)
		a.settings = s
		if err := a.saveSettings(); err != nil {
			fail(w, 500, "Couldn't save settings: "+err.Error())
			return
		}
		writeJSON(w, a.stateLocked())
	})

	api("pickfolder", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		start := a.folder()
		a.mu.Unlock()
		p, ok, err := a.plat.PickFolder(start)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		if !ok {
			writeJSON(w, map[string]any{"cancel": true})
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if filepath.Clean(p) == filepath.Clean(a.defaultFolder()) {
			p = "" // picking the default again goes back to following it
		}
		a.settings.Folder = p
		_ = a.saveSettings()
		writeJSON(w, a.stateLocked())
	})

	api("start", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Ext string `json:"ext"`
		}
		_ = readJSON(r, &req)
		ext := "mp4"
		if req.Ext == "webm" {
			ext = "webm"
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		rec, err := a.newFileLocked(ext)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		id := newToken()[:12]
		a.recs[id] = rec
		writeJSON(w, map[string]any{"id": id, "path": rec.path, "name": rec.name})
	})

	// ---------- the windows engine ----------

	a.extraRoutes(api)
	a.trimRoutes(api)
	a.listRoutes(api)
	if appMode == "phone" {
		a.phoneRoutes(api)
	}

	api("sources", func(w http.ResponseWriter, r *http.Request) {
		eng := a.plat.Native()
		if eng == nil {
			writeJSON(w, map[string]any{"sources": []Source{}})
			return
		}
		src, err := eng.Sources()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"sources": src})
	})

	api("thumb", func(w http.ResponseWriter, r *http.Request) {
		eng := a.plat.Native()
		if eng == nil {
			fail(w, 404, "no thumbnails")
			return
		}
		mw, _ := strconv.Atoi(r.URL.Query().Get("w"))
		if mw < 40 || mw > 1600 {
			mw = 240
		}
		b, err := eng.Thumb(r.URL.Query().Get("id"), mw)
		if err != nil {
			fail(w, 404, err.Error())
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})

	api("mics", func(w http.ResponseWriter, r *http.Request) {
		eng := a.plat.Native()
		if eng == nil {
			writeJSON(w, map[string]any{"mics": []Mic{}})
			return
		}
		m, err := eng.Mics()
		if err != nil {
			fail(w, 500, "Couldn't list microphones: "+err.Error())
			return
		}
		writeJSON(w, map[string]any{"mics": m})
	})

	api("native/start", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Source string `json:"source"`
		}
		_ = readJSON(r, &req)
		eng := a.plat.Native()
		if eng == nil {
			fail(w, 400, "this build can't record by itself")
			return
		}
		a.mu.Lock()
		if a.native != nil || a.updating {
			a.mu.Unlock()
			fail(w, 409, "Already recording.")
			return
		}
		file, err := a.newFileLocked("mp4")
		if a.phone != nil && err == nil { // both videos go in one folder
			file, err = a.phone.screenFile(file)
		}
		if err != nil {
			a.mu.Unlock()
			fail(w, 500, err.Error())
			return
		}
		file.f.Close()
		o := a.recOptsLocked(req.Source, file.path)
		a.busy = true // closing the window now waits for this recording
		a.mu.Unlock()
		a.syncReplay() // makes way: the recording comes first
		rec, err := eng.Start(o)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			a.busy = false
			if fi, e := os.Stat(file.path); e == nil && fi.Size() == 0 {
				os.Remove(file.path)
			}
			log.Printf("native start failed for %s: %v", o.Source, err)
			fail(w, 500, err.Error())
			return
		}
		a.native, a.nativeFile = rec, file
		if a.phone != nil {
			a.phone.screenStarted(rec.Status().Seconds)
		}
		writeJSON(w, map[string]any{"name": file.name, "path": file.path, "status": rec.Status()})
	})

	api("native/force", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			On bool `json:"on"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		rec := a.native
		a.mu.Unlock()
		if rec != nil {
			rec.Force(req.On)
		}
		writeJSON(w, map[string]any{"ok": rec != nil})
	})

	api("native/switch", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Source string `json:"source"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		rec := a.native
		a.mu.Unlock()
		if rec == nil {
			fail(w, 409, "Not recording.")
			return
		}
		if err := rec.Switch(req.Source); err != nil {
			fail(w, 500, "Couldn't switch: "+err.Error())
			return
		}
		a.mu.Lock()
		a.settings.Source = req.Source
		_ = a.saveSettings()
		a.mu.Unlock()
		writeJSON(w, a.nativeStatus(rec))
	})

	api("native/status", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		rec := a.native
		a.mu.Unlock()
		if rec == nil {
			writeJSON(w, NativeStatus{})
			return
		}
		writeJSON(w, a.nativeStatus(rec))
	})

	api("native/pause", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Pause bool `json:"pause"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		rec := a.native
		a.mu.Unlock()
		if rec != nil {
			rec.Pause(req.Pause)
		}
		writeJSON(w, map[string]any{"ok": rec != nil})
	})

	api("native/stop", func(w http.ResponseWriter, r *http.Request) {
		item, stopErr, err := a.stopNative()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		res := map[string]any{"item": item, "state": a.stateLocked()}
		if stopErr != nil {
			res["warning"] = stopErr.Error()
		}
		writeJSON(w, res)
	})

	api("chunk", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		seq, _ := strconv.Atoi(r.URL.Query().Get("seq"))
		a.mu.Lock()
		rec := a.recs[id]
		a.mu.Unlock()
		if rec == nil {
			fail(w, 404, "no such recording")
			return
		}
		if seq != rec.nextSeq {
			fail(w, 409, fmt.Sprintf("chunk %d arrived, expected %d", seq, rec.nextSeq))
			return
		}
		n, err := io.Copy(rec.f, r.Body)
		rec.bytes += n
		if err != nil {
			fail(w, 500, "Couldn't write the recording: "+err.Error())
			return
		}
		rec.nextSeq++
		writeJSON(w, map[string]any{"bytes": rec.bytes})
	})

	api("finish", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      string  `json:"id"`
			Seconds float64 `json:"seconds"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		rec := a.recs[req.ID]
		delete(a.recs, req.ID)
		a.mu.Unlock()
		if rec == nil {
			fail(w, 404, "no such recording")
			return
		}
		if err := rec.f.Close(); err != nil {
			fail(w, 500, "Couldn't finish the file: "+err.Error())
			return
		}
		if rec.bytes > 0 {
			if err := fixMP4Duration(rec.path, req.Seconds); err != nil {
				log.Printf("length fix skipped for %s: %v", rec.name, err)
			}
		}
		st, _ := os.Stat(rec.path)
		var size int64
		if st != nil {
			size = st.Size()
		}
		item := RecentItem{Path: rec.path, Name: rec.name, Seconds: req.Seconds, Bytes: size,
			When: rec.started.Format(time.RFC3339)}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.settings.Recent = append([]RecentItem{item}, a.settings.Recent...)
		if len(a.settings.Recent) > 8 {
			a.settings.Recent = a.settings.Recent[:8]
		}
		_ = a.saveSettings()
		writeJSON(w, map[string]any{"item": item, "state": a.stateLocked()})
	})

	api("discard", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		rec := a.recs[req.ID]
		delete(a.recs, req.ID)
		a.mu.Unlock()
		if rec != nil {
			rec.f.Close()
			if rec.bytes == 0 {
				os.Remove(rec.path) // only an empty file is removed; anything recorded is kept
			}
		}
		writeJSON(w, map[string]any{"ok": true})
	})

	api("open", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ What, Path string }
		_ = readJSON(r, &req)
		a.mu.Lock()
		folder := a.folder()
		known := false
		for _, it := range a.settings.Recent {
			if it.Path == req.Path {
				known = true
			}
		}
		a.mu.Unlock()
		var err error
		switch req.What {
		case "folder":
			_ = os.MkdirAll(folder, 0o755)
			err = a.plat.Open(folder)
		case "file", "reveal":
			if !known {
				fail(w, 400, "not a recording in the list")
				return
			}
			if req.What == "file" {
				err = a.plat.Open(req.Path)
			} else {
				err = a.plat.Reveal(req.Path)
			}
		}
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})

	api("forget", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		_ = readJSON(r, &req)
		a.mu.Lock()
		defer a.mu.Unlock()
		keep := a.settings.Recent[:0]
		for _, it := range a.settings.Recent {
			if it.Path != req.Path {
				keep = append(keep, it)
			}
		}
		a.settings.Recent = keep
		_ = a.saveSettings()
		writeJSON(w, a.stateLocked())
	})

	api("window", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action string }
		_ = readJSON(r, &req)
		a.plat.Window(req.Action)
		writeJSON(w, map[string]any{"ok": true})
	})

	api("status", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Busy    bool   `json:"busy"`
			Title   string `json:"title"`
			Clock   string `json:"clock"`
			Paused  bool   `json:"paused"`
			Waiting bool   `json:"waiting"`
		}
		_ = readJSON(r, &req)
		a.mu.Lock()
		a.busy = req.Busy
		a.mu.Unlock()
		if req.Title != "" {
			a.plat.SetTitle(req.Title)
		}
		a.plat.Pill(req.Busy, req.Clock, req.Paused, req.Waiting)
		writeJSON(w, map[string]any{"ok": true})
	})

	api("update/check", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		dirs := a.plat.SearchDirs()
		a.mu.Unlock()
		u := updateFor(dirs)
		if u == nil {
			writeJSON(w, map[string]any{"found": false})
			return
		}
		writeJSON(w, map[string]any{"found": true, "update": u})
	})

	api("update/apply", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.busy || len(a.recs) > 0 || a.native != nil {
			a.mu.Unlock()
			fail(w, 409, "Finish the recording first, then update.")
			return
		}
		if a.updating {
			a.mu.Unlock()
			fail(w, 409, "Already updating.")
			return
		}
		a.updating = true
		dirs := a.plat.SearchDirs()
		a.mu.Unlock()
		a.syncReplay() // stops while updating
		done := func(err error) {
			a.mu.Lock()
			a.updating = false
			a.mu.Unlock()
			fail(w, 500, err.Error())
		}
		u := updateFor(dirs)
		if u == nil {
			done(errors.New("That update isn't there any more."))
			return
		}
		staged, err := stageUpdate(u, a.dataDir)
		if err != nil {
			done(err)
			return
		}
		exe, err := os.Executable()
		if err != nil {
			done(err)
			return
		}
		if err := installOver(exe, staged); err != nil {
			done(err)
			return
		}
		cmd := exec.Command(exe, "--updated")
		if err := cmd.Start(); err != nil {
			os.Rename(exe+".old", exe) // put the old one back
			done(fmt.Errorf("the new version didn't start: %v", err))
			return
		}
		_ = cmd.Process.Release()
		log.Printf("updated %s to %s from %s", AppVersion, u.Version, u.Path)
		writeJSON(w, map[string]any{"ok": true, "version": u.Version})
		// The new copy asks this one to close (listen()); this is only a safety net.
		go func() { time.Sleep(20 * time.Second); a.plat.Quit() }()
	})

	api("quit", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
		go func() { time.Sleep(100 * time.Millisecond); a.plat.Quit() }()
	})
	return mux
}

// newFileLocked makes the next free "Screen Recording <date> <time>.<ext>" in the folder.
func (a *App) newFileLocked(ext string) (*recording, error) {
	dir := a.folder()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("Couldn't make the folder %s: %v", dir, err)
	}
	now := time.Now()
	for n := 1; n < 100; n++ {
		name := fileName(now, ext, n)
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return &recording{f: f, path: path, name: name, started: now}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("Couldn't create %s: %v", path, err)
		}
	}
	return nil, fmt.Errorf("Couldn't find a free file name in %s", dir)
}

// stopNative finishes the windows-engine recording and adds it to the list. stopErr is a
// problem during recording when the file still exists (what was recorded is kept).
func (a *App) stopNative() (item *RecentItem, stopErr, err error) {
	a.mu.Lock()
	rec, file := a.native, a.nativeFile
	a.mu.Unlock()
	if rec == nil {
		return nil, nil, errors.New("not recording")
	}
	seconds := rec.Status().Seconds
	stopErr = rec.Stop()
	a.mu.Lock()
	a.native, a.nativeFile, a.busy = nil, nil, false
	a.mu.Unlock()
	fi, e := os.Stat(file.path)
	if e != nil || fi.Size() == 0 {
		os.Remove(file.path)
		if stopErr != nil {
			return nil, nil, stopErr
		}
		return nil, nil, errors.New("Nothing was recorded.")
	}
	if e := fixMP4Duration(file.path, seconds); e != nil {
		log.Printf("length fix skipped for %s: %v", file.name, e)
	}
	if fi, e = os.Stat(file.path); e != nil {
		return nil, stopErr, e
	}
	if s, e := mp4Length(file.path); e == nil {
		seconds = s
	}
	var marks []Mark
	for _, m := range rec.Marks() {
		marks = append(marks, Mark{At: min(m, seconds)})
	}
	return a.addRecent(file, seconds, marks...), stopErr, nil
}

// closeAll closes any open files (the app is exiting); what was written stays on disk.
func (a *App) closeAll() {
	if a.phone != nil {
		a.phone.mu.Lock()
		a.phone.closeTake(0)
		a.phone.mu.Unlock()
	}
	a.stopReplay()
	a.mu.Lock()
	rec := a.native
	a.mu.Unlock()
	if rec != nil {
		log.Printf("closing during a recording: finishing it")
		a.stopNative()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, rec := range a.recs {
		rec.f.Close()
		delete(a.recs, id)
	}
}

func newApp(dataDir string, plat Platform) *App {
	_ = os.MkdirAll(dataDir, 0o755)
	a := &App{dataDir: dataDir, token: newToken(), recs: map[string]*recording{}, plat: plat, cam: &camOverlay{}, hotkeys: map[string]string{}}
	a.clearReplayFiles()
	a.loadSettings()
	return a
}

// nativeStatus is a recording's state plus how much room the disk has.
func (a *App) nativeStatus(rec NativeRec) NativeStatus {
	st := rec.Status()
	a.mu.Lock()
	dir, tracks := a.folder(), a.settings.Tracks
	a.mu.Unlock()
	st.Free = a.plat.DiskFree(existingDir(dir))
	if tracks { // these are always joined at the end, which needs a second copy
		st.Cuts = max(st.Cuts, 1)
	}
	st.NoRoom = noRoom(st.Free, st)
	return st
}
