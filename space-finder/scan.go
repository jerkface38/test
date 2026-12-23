package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

type root struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // video or game
}

type raw struct {
	path string
	size int64
	at   time.Time
}

// walkAll visits real files below dir. Links to other places are not followed.
func walkAll(dir string, seen *atomic.Int64, f func(path string, fi fs.FileInfo)) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir // not allowed in here
			}
			return nil
		}
		if d.IsDir() {
			if n := strings.ToLower(d.Name()); p != dir && (n == "$recycle.bin" || n == "system volume information") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			seen.Add(1)
			f(p, fi)
		}
		return nil
	})
}

var extras = map[string]bool{"extras": true, "featurettes": true, "sample": true, "samples": true, "behind the scenes": true, "deleted scenes": true, "trailers": true, "bonus": true, "interviews": true}

func scanVideos(dir string, seen *atomic.Int64) ([]file, error) {
	by := map[string][]raw{} // release folder -> its videos
	err := walkAll(dir, seen, func(p string, fi fs.FileInfo) {
		if !isVideo(p) || fi.Size() < 5<<20 {
			return
		}
		d := filepath.Dir(p)
		for d != dir && extras[strings.ToLower(filepath.Base(d))] {
			d = filepath.Dir(d)
		}
		by[d] = append(by[d], raw{p, fi.Size(), arrived(fi)})
	})
	var out []file
	for d, rs := range by {
		sort.Slice(rs, func(i, j int) bool { return rs[i].size > rs[j].size })
		big := parsePath(dir, rs[0].path)
		for i, r := range rs {
			m := parsePath(dir, r.path)
			// Samples and extras belong to the film in the same folder.
			if i > 0 && d != dir && !big.Show && !m.Show && (r.size < rs[0].size/5 || filepath.Dir(r.path) != d) {
				out = append(out, file{Path: r.path, Size: r.size, Arrived: r.at, M: big, Extra: true})
				continue
			}
			out = append(out, file{Path: r.path, Size: r.size, Arrived: r.at, M: m})
		}
	}
	return out, err
}

func scanGames(dir string, seen *atomic.Int64) ([]file, error) {
	for _, c := range []string{filepath.Join(dir, "steamapps", "common"), filepath.Join(dir, "common")} {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			dir = c
			break
		}
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []file
	for _, e := range es {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		var n int64
		_ = walkAll(p, seen, func(_ string, fi fs.FileInfo) { n += fi.Size() })
		if n > 1<<20 {
			out = append(out, file{Path: p, Size: n, M: media{Title: e.Name()}, Game: true})
		}
	}
	return out, nil
}

// ---------- what fills a drive ----------

type node struct {
	name string
	size int64
	n    int
	dirs map[string]*node
	fs   []raw
}

type bigRow struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Files int    `json:"files"`
	Dir   bool   `json:"dir"`
}

func scanTree(dir string, seen *atomic.Int64) (*node, error) {
	top := &node{name: dir, dirs: map[string]*node{}}
	err := walkAll(dir, seen, func(p string, fi fs.FileInfo) {
		rel, _ := filepath.Rel(dir, p)
		at := top
		parts := strings.Split(rel, string(filepath.Separator))
		at.size += fi.Size()
		at.n++
		for _, x := range parts[:len(parts)-1] {
			c := at.dirs[x]
			if c == nil {
				c = &node{name: x, dirs: map[string]*node{}}
				at.dirs[x] = c
			}
			c.size += fi.Size()
			c.n++
			at = c
		}
		if fi.Size() > 1<<20 {
			at.fs = append(at.fs, raw{path: p, size: fi.Size()})
		}
	})
	return top, err
}

func (t *node) list(base string, parts []string) []bigRow {
	at, p := t, base
	for _, x := range parts {
		if x == "" {
			continue
		}
		if at = at.dirs[x]; at == nil {
			return nil
		}
		p = filepath.Join(p, x)
	}
	var out []bigRow
	for _, d := range at.dirs {
		out = append(out, bigRow{d.name, filepath.Join(p, d.name), d.size, d.n, true})
	}
	for _, f := range at.fs {
		out = append(out, bigRow{filepath.Base(f.path), f.path, f.size, 1, false})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out[:min(len(out), 200)]
}

// within says whether p is inside dir.
func within(dir, p string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// leftovers are the small files that come with a film. Anything else keeps the folder.
var leftovers = map[string]bool{".srt": true, ".sub": true, ".idx": true, ".ass": true, ".ssa": true, ".vtt": true, ".sup": true, ".nfo": true, ".sfv": true, ".jpg": true, ".jpeg": true, ".png": true, ".txt": true, ".url": true, ".md5": true, ".db": true, ".xml": true}

// removal decides what to move to the Recycle Bin for these files: a film's whole folder when
// nothing else worth keeping is in it, otherwise just the files.
func removal(rootDir string, paths []string) []string {
	mine := map[string]bool{}
	for _, p := range paths {
		mine[p] = true
	}
	alone := func(dir string) bool {
		if !within(rootDir, dir) {
			return false
		}
		ok := true
		var n atomic.Int64
		err := walkAll(dir, &n, func(p string, fi fs.FileInfo) {
			if !mine[p] && (!leftovers[strings.ToLower(filepath.Ext(p))] || fi.Size() > 100<<20) {
				ok = false
			}
		})
		return ok && err == nil && n.Load() < 5000
	}
	set := map[string]bool{}
	for _, p := range paths {
		pick := p
		for d := filepath.Dir(p); alone(d); d = filepath.Dir(d) {
			pick = d
		}
		set[pick] = true
	}
	var out []string
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
