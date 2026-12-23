package main

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	AppName    = "Space Finder"
	AppVersion = "0.1.0"
	fixedPort  = 47691
)

//go:embed web
var web embed.FS

type drive struct {
	Path  string `json:"path"`
	Free  int64  `json:"free"`
	Total int64  `json:"total"`
}

type platform interface {
	Drives() []drive
	Desktop() string
	PickFolder(start string) (string, bool, error)
	PickList(start string) (string, bool, error)
	Reveal(path string) error
	Open(path string) error
	Trash(paths []string) error
	OpenBin() error
	Show()
	Quit()
}

type settings struct {
	Roots    []root            `json:"roots"`
	Asked    bool              `json:"asked"` // folders were suggested once
	WaitDays int               `json:"waitDays"`
	List     string            `json:"list"`
	Alias    map[string]string `json:"alias"`
	Ready    map[string]bool   `json:"ready"`
}

type app struct {
	mu       sync.Mutex
	dir      string
	token    string
	plat     platform
	set      settings
	files    []file
	items    []*item
	rev      int
	scanned  time.Time
	scanning bool
	seen     atomic.Int64
	problems []string
	list     []entry
	listMod  time.Time
	listErr  string
	day      string
	tree     *node
	treeDir  string
	treeBusy bool
	writeMu  sync.Mutex
}

func newApp(dir string, p platform) *app {
	_ = os.MkdirAll(dir, 0o755)
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	a := &app{dir: dir, plat: p, token: hex.EncodeToString(b)}
	a.set.WaitDays = 14
	if b, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		_ = json.Unmarshal(b, &a.set)
	}
	if a.set.Alias == nil {
		a.set.Alias = map[string]string{}
	}
	if a.set.Ready == nil {
		a.set.Ready = map[string]bool{}
	}
	if !a.set.Asked {
		a.set.Roots, a.set.Asked = a.suggest(), true
		a.save()
	}
	return a
}

func (a *app) save() {
	b, _ := json.MarshalIndent(a.set, "", " ")
	tmp := filepath.Join(a.dir, "settings.json.new")
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(a.dir, "settings.json"))
	}
}

func (a *app) listPath() string {
	if a.set.List != "" {
		return a.set.List
	}
	return filepath.Join(a.plat.Desktop(), "Claude Creations", "Watch List", "Watch List.xlsx")
}

var (
	reVideoDir = regexp.MustCompile(`(?i)\b(movies?|films?|shows?|tv|series|anime|torrents?)\b`)
	reGameDir  = regexp.MustCompile(`(?i)(\bgames?\b|steamlibrary)`)
)

// suggest looks at the top folders of each drive for ones that sound like movies or games.
func (a *app) suggest() []root {
	out := []root{}
	for _, d := range a.plat.Drives() {
		es, _ := os.ReadDir(d.Path)
		for _, e := range es {
			if !e.IsDir() || strings.HasPrefix(e.Name(), "$") {
				continue
			}
			p := filepath.Join(d.Path, e.Name())
			switch {
			case reGameDir.MatchString(e.Name()):
				if !strings.Contains(strings.ToLower(e.Name()), "torrent") {
					out = append(out, root{p, "game"})
				}
			case reVideoDir.MatchString(e.Name()):
				out = append(out, root{p, "video"})
			}
		}
	}
	return out
}

// readList reads the spreadsheet again if it changed (a.mu is held).
func (a *app) readList() bool {
	fi, err := os.Stat(a.listPath())
	if err != nil {
		e := "The Watch List spreadsheet isn't at " + a.listPath()
		changed := a.listErr != e
		a.list, a.listErr, a.listMod = nil, e, time.Time{}
		return changed
	}
	if fi.ModTime().Equal(a.listMod) {
		return false
	}
	s, err := openSheet(a.listPath())
	if err != nil { // half saved, or locked for a moment: keep the old one and try again
		e := "The Watch List couldn't be read: " + err.Error()
		changed := a.listErr != e
		a.listErr = e
		return changed
	}
	a.list, a.listErr, a.listMod = s.rows, "", fi.ModTime()
	return true
}

func (a *app) judge() {
	now := time.Now()
	a.day = now.Format("2006-01-02")
	a.items = judge(a.files, a.list, rules{a.set.WaitDays, a.set.Alias, a.set.Ready, now})
	a.rev++
}

func (a *app) scan() {
	a.mu.Lock()
	if a.scanning {
		a.mu.Unlock()
		return
	}
	a.scanning = true
	a.seen.Store(0)
	roots := append([]root(nil), a.set.Roots...)
	a.mu.Unlock()
	var files []file
	var bad []string
	have := map[string]bool{}
	for _, r := range roots {
		do := scanVideos
		if r.Kind == "game" {
			do = scanGames
		}
		fs, err := do(r.Path, &a.seen)
		if err != nil {
			bad = append(bad, r.Path+" couldn't be read")
			log.Printf("scan %s: %v", r.Path, err)
		}
		for _, f := range fs {
			if !have[f.Path] { // one chosen folder can be inside another
				have[f.Path] = true
				files = append(files, f)
			}
		}
	}
	a.mu.Lock()
	a.files, a.problems, a.scanning, a.scanned = files, bad, false, time.Now()
	a.readList()
	a.judge()
	a.mu.Unlock()
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (a *app) state(known int) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.readList() || a.day != time.Now().Format("2006-01-02") {
		a.judge()
	}
	m := map[string]any{"rev": a.rev, "scanning": a.scanning, "seen": a.seen.Load(), "drives": a.plat.Drives(), "listErr": a.listErr,
		"listPath": a.listPath(), "listCount": len(a.list), "problems": a.problems, "version": AppVersion, "scanned": !a.scanned.IsZero(),
		"roots": a.set.Roots, "waitDays": a.set.WaitDays, "treeBusy": a.treeBusy, "treeDir": a.treeDir, "treeReady": a.tree != nil}
	if known != a.rev {
		m["items"] = a.items
		t := []string{}
		for _, e := range a.list {
			t = append(t, e.Title)
		}
		m["titles"] = t
	}
	return m
}

func (a *app) item(id string) *item {
	for _, i := range a.items {
		if i.ID == id {
			return i
		}
	}
	return nil
}

// finish writes "finished" for a title into the spreadsheet: its row, or a new one.
func (a *app) finish(title, kind string, season, through int, whole bool) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	a.mu.Lock()
	p := a.listPath()
	a.mu.Unlock()
	s, err := openSheet(p)
	if err != nil {
		return errors.New("The Watch List couldn't be opened: " + err.Error())
	}
	day := time.Now().Format("2006-01-02")
	// One backup a day, before the first change.
	bk := filepath.Join(a.dir, "backups", "Watch List "+day+".xlsx")
	if _, err := os.Stat(bk); err != nil {
		_ = os.MkdirAll(filepath.Dir(bk), 0o755)
		if b, err := os.ReadFile(p); err == nil {
			_ = os.WriteFile(bk, b, 0o644)
		}
	}
	row, old := 0, entry{}
	for _, e := range s.rows {
		if e.Title == title {
			row, old = e.Row, e
			break
		}
	}
	if row == 0 {
		row = s.last + 1
		s.set(row, "Title", title)
		s.set(row, "Type", map[string]string{"movie": "Movie", "game": "Game", "show": "TV Show"}[kind])
	}
	if kind == "show" && !whole {
		if through > 0 {
			s.set(row, "Status", "Watching")
			s.set(row, "Through episode", fmt.Sprint(through))
		} else {
			s.set(row, "Status", "Completed")
			s.set(row, "Through episode", "")
			season = max(season, map[bool]int{true: old.Season}[done(old.Status)]) // don't take back an older "finished"
		}
		s.set(row, "Season", fmt.Sprint(max(season, 1)))
	} else {
		s.set(row, "Status", "Completed")
		s.set(row, "Season", "")
		s.set(row, "Through episode", "")
	}
	if through == 0 {
		s.set(row, "Finished on", day)
	}
	return s.save(p)
}

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, _ := web.ReadFile("web/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("show") == "1" {
			a.plat.Show()
		}
		io.WriteString(w, "spacefinder "+AppVersion)
	})
	api := func(name string, f func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc("/api/"+name, func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(a.token)) != 1 || r.Method != "POST" {
				fail(w, 403, "not allowed")
				return
			}
			f(w, r)
		})
	}
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v) != nil {
			fail(w, 400, "bad request")
			return false
		}
		return true
	}
	ok := func(w http.ResponseWriter) { reply(w, map[string]any{"ok": true}) }
	api("state", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Rev int }
		if read(w, r, &q) {
			reply(w, a.state(q.Rev))
		}
	})
	api("scan", func(w http.ResponseWriter, r *http.Request) { go a.scan(); ok(w) })
	api("settings", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Roots    *[]root
			WaitDays *int
		}
		if !read(w, r, &q) {
			return
		}
		a.mu.Lock()
		if q.Roots != nil {
			a.set.Roots = *q.Roots
		}
		if q.WaitDays != nil {
			a.set.WaitDays = max(0, min(365, *q.WaitDays))
		}
		a.save()
		a.judge()
		a.mu.Unlock()
		ok(w)
	})
	api("pickfolder", func(w http.ResponseWriter, r *http.Request) {
		p, yes, err := a.plat.PickFolder("")
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		reply(w, map[string]any{"path": p, "ok": yes})
	})
	api("picklist", func(w http.ResponseWriter, r *http.Request) {
		p, yes, err := a.plat.PickList(a.listPath())
		if err == nil && yes {
			_, err = openSheet(p)
		}
		if err != nil {
			fail(w, 409, "That file can't be used: "+err.Error())
			return
		}
		if yes {
			a.mu.Lock()
			a.set.List, a.listMod = p, time.Time{}
			a.save()
			a.mu.Unlock()
		}
		ok(w)
	})
	api("openlist", func(w http.ResponseWriter, r *http.Request) {
		if err := a.plat.Open(a.listPath()); err != nil {
			fail(w, 500, err.Error())
			return
		}
		ok(w)
	})
	api("openbin", func(w http.ResponseWriter, r *http.Request) { _ = a.plat.OpenBin(); ok(w) })
	// Is this file that title? Yes, no, or a title typed in.
	api("same", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID, Title string }
		if !read(w, r, &q) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		it := a.item(q.ID)
		if it == nil {
			fail(w, 409, "The list changed. Try again.")
			return
		}
		a.set.Alias[it.Kind+"|"+norm(it.Title)] = q.Title
		a.save()
		a.judge()
		ok(w)
	})
	api("ready", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID string }
		if !read(w, r, &q) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if it := a.item(q.ID); it != nil {
			for _, p := range it.Paths {
				a.set.Ready[p] = true
			}
			a.save()
			a.judge()
		}
		ok(w)
	})
	api("finish", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID              string
			Season, Through int
			Whole           bool
		}
		if !read(w, r, &q) {
			return
		}
		a.mu.Lock()
		it := a.item(q.ID)
		a.mu.Unlock()
		if it == nil {
			fail(w, 409, "The list changed. Try again.")
			return
		}
		title := it.Listed
		if title == "" {
			title = it.Title
			if it.Year > 0 && it.Kind == "movie" {
				title += fmt.Sprintf(" (%d)", it.Year)
			}
		}
		if err := a.finish(title, it.Kind, q.Season, q.Through, q.Whole); err != nil {
			fail(w, 409, err.Error())
			return
		}
		ok(w)
	})
	api("reveal", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path string }
		if !read(w, r, &q) {
			return
		}
		if _, err := os.Stat(q.Path); err != nil {
			fail(w, 409, "It isn't there any more. Scan again.")
			return
		}
		if err := a.plat.Reveal(q.Path); err != nil {
			fail(w, 500, err.Error())
			return
		}
		ok(w)
	})
	// What exactly would go: asked before the "are you sure" window.
	plan := func(ids []string) (out []string, size int64, err error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, id := range ids {
			it := a.item(id)
			if p, one := strings.CutPrefix(id, "f:"); one { // a single copy
				for _, f := range a.files {
					if f.Path == p && !f.Game {
						it = &item{Kind: "movie", Paths: []string{p}, Size: f.Size}
					}
				}
			}
			if it == nil {
				return nil, 0, errors.New("The list changed. Try again.")
			}
			if it.Kind == "game" {
				return nil, 0, errors.New("Uninstall games from Steam or Windows, so nothing is left behind.")
			}
			byRoot := map[string][]string{}
			for _, p := range it.Paths {
				best := ""
				for _, r := range a.set.Roots {
					if within(r.Path, p) && len(r.Path) > len(best) {
						best = r.Path
					}
				}
				if best == "" {
					return nil, 0, errors.New("That file isn't in one of your folders any more.")
				}
				byRoot[best] = append(byRoot[best], p)
			}
			for r, ps := range byRoot {
				out = append(out, removal(r, ps)...)
			}
			size += it.Size
		}
		return out, size, nil
	}
	api("plan", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ IDs []string }
		if !read(w, r, &q) {
			return
		}
		ps, n, err := plan(q.IDs)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		reply(w, map[string]any{"paths": ps, "size": n})
	})
	api("trash", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			IDs   []string
			Paths []string // what the person saw; it has to be the same
		}
		if !read(w, r, &q) {
			return
		}
		ps, _, err := plan(q.IDs)
		if err == nil && strings.Join(ps, "\n") != strings.Join(q.Paths, "\n") {
			err = errors.New("Something changed in those folders. Look at the list again.")
		}
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		terr := a.plat.Trash(ps)
		a.mu.Lock()
		keep := a.files[:0]
		for _, f := range a.files {
			if _, err := os.Stat(f.Path); err == nil || !errors.Is(err, os.ErrNotExist) {
				keep = append(keep, f)
			}
		}
		a.files = keep
		a.judge()
		a.mu.Unlock()
		left := 0
		for _, p := range ps {
			if _, err := os.Stat(p); err == nil {
				left++
			}
		}
		log.Printf("recycle bin: %d of %d went", len(ps)-left, len(ps))
		if left > 0 {
			msg := fmt.Sprintf("%d of %d couldn't be moved. They may be open in another program.", left, len(ps))
			if terr != nil {
				msg += " " + terr.Error()
			}
			fail(w, 409, msg)
			return
		}
		ok(w)
	})
	api("tree", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Dir   string
			Parts []string
			Fresh bool
		}
		if !read(w, r, &q) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.treeBusy {
			reply(w, map[string]any{"busy": true, "seen": a.seen.Load()})
			return
		}
		if a.tree == nil || a.treeDir != q.Dir || q.Fresh {
			known := false
			for _, d := range a.plat.Drives() {
				known = known || d.Path == q.Dir
			}
			if !known {
				fail(w, 400, "not a drive")
				return
			}
			a.treeBusy, a.treeDir = true, q.Dir
			a.seen.Store(0)
			go func() {
				t, err := scanTree(q.Dir, &a.seen)
				if err != nil {
					log.Printf("drive %s: %v", q.Dir, err)
				}
				a.mu.Lock()
				a.tree, a.treeBusy = t, false
				a.mu.Unlock()
			}()
			reply(w, map[string]any{"busy": true, "seen": 0})
			return
		}
		reply(w, map[string]any{"rows": a.tree.list(q.Dir, q.Parts)})
	})
	return mux
}

// listen takes the fixed port; a second start only brings the first window forward.
func listen() (net.Listener, bool) {
	addr := fmt.Sprintf("127.0.0.1:%d", fixedPort)
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln, true
	}
	c := http.Client{Timeout: 2 * time.Second}
	if r, err := c.Get("http://" + addr + "/hello?show=1"); err == nil {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 100))
		r.Body.Close()
		if strings.HasPrefix(string(b), "spacefinder ") {
			return nil, false
		}
	}
	ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	return ln, true
}
