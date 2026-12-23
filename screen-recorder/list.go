package main

// The recordings list: rename, chapter names, a picture out of a video, and room on the disk.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// cleanName makes what was typed into a name Windows accepts, "" if nothing is left.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, s)
	if s = strings.TrimSpace(s); len([]rune(s)) > 120 {
		s = string([]rune(s)[:120])
	}
	s = strings.TrimRight(s, " .")
	switch u := strings.ToUpper(strings.SplitN(s, ".", 2)[0]); {
	case u == "CON", u == "PRN", u == "AUX", u == "NUL",
		len(u) == 4 && (strings.HasPrefix(u, "COM") || strings.HasPrefix(u, "LPT")) && u[3] >= '0' && u[3] <= '9':
		return "_" + s
	}
	return s
}

const roomSpare = 500 << 20

// noRoom: finishing a video that has cuts or extra tracks needs a second copy of it for a moment.
func noRoom(free int64, st NativeStatus) bool {
	need := int64(roomSpare)
	if st.Cuts > 0 {
		need += st.Bytes
	}
	return free >= 0 && free < need
}

func (a *App) listRoutes(api func(string, func(http.ResponseWriter, *http.Request))) {
	// change runs f on the list entry with this path.
	change := func(w http.ResponseWriter, path string, f func(*RecentItem) error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for i := range a.settings.Recent {
			if it := &a.settings.Recent[i]; it.Path == path {
				if err := f(it); err != nil {
					fail(w, 409, err.Error())
					return
				}
				_ = a.saveSettings()
				writeJSON(w, a.stateLocked())
				return
			}
		}
		fail(w, 400, "not a recording in the list")
	}
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v) != nil {
			fail(w, 400, "bad request")
			return false
		}
		return true
	}
	api("rename", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path, Name string }
		if !read(w, r, &q) {
			return
		}
		change(w, q.Path, func(it *RecentItem) error {
			ext := filepath.Ext(it.Path)
			name := cleanName(q.Name)
			if strings.EqualFold(filepath.Ext(name), ext) {
				name = cleanName(name[:len(name)-len(ext)])
			}
			if name == "" {
				return errors.New("Type a name first.")
			}
			to := filepath.Join(filepath.Dir(it.Path), name+ext)
			if to == it.Path {
				return nil
			}
			if _, err := os.Stat(to); err == nil && !strings.EqualFold(to, it.Path) {
				return errors.New("There's already a file with that name.")
			}
			if err := os.Rename(it.Path, to); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return errors.New("The file isn't there any more.")
				}
				return errors.New("It couldn't be renamed. Is it open in another program?")
			}
			it.Path, it.Name = to, name+ext
			return nil
		})
	})
	api("marks", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Path  string
			Marks []Mark
		}
		if read(w, r, &q) {
			change(w, q.Path, func(it *RecentItem) error { it.Marks = q.Marks; return nil })
		}
	})
	api("picture", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		b, err := io.ReadAll(io.LimitReader(r.Body, 100<<20))
		if err != nil {
			fail(w, 400, "bad picture")
			return
		}
		if _, err := png.DecodeConfig(bytes.NewReader(b)); err != nil {
			fail(w, 400, "bad picture")
			return
		}
		a.mu.Lock()
		known := false
		for _, it := range a.settings.Recent {
			known = known || it.Path == path
		}
		a.mu.Unlock()
		if !known {
			fail(w, 400, "not a recording in the list")
			return
		}
		base := strings.TrimSuffix(path, filepath.Ext(path)) + " picture"
		for n := 1; n < 1000; n++ {
			p := fmt.Sprintf("%s %d.png", base, n)
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err == nil {
				_, err = f.Write(b)
				if e := f.Close(); err == nil {
					err = e
				}
			}
			if err != nil {
				fail(w, 500, "The picture couldn't be saved: "+err.Error())
				return
			}
			writeJSON(w, map[string]any{"name": filepath.Base(p)})
			return
		}
		fail(w, 409, "too many pictures of this one already")
	})
	api("room", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		dir := a.folder()
		a.mu.Unlock()
		writeJSON(w, map[string]any{"free": a.plat.DiskFree(existingDir(dir))})
	})
}

// existingDir walks up to a folder that exists (the videos folder may not yet).
func existingDir(d string) string {
	for {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
		up := filepath.Dir(d)
		if up == d {
			return d
		}
		d = up
	}
}
