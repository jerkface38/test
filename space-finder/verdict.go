package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// What the app thinks about a file.
const (
	vSafe    = "safe"    // finished, and it has waited long enough
	vWait    = "wait"    // finished, but not yet
	vLook    = "look"    // probably, but the list says something you should see first
	vKeep    = "keep"    // on the list and not finished
	vUnknown = "unknown" // not on the list
)

type file struct {
	Path    string
	Size    int64
	Arrived time.Time
	M       media
	Game    bool
	Extra   bool // a sample or bonus clip of the film M
}

type item struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Year    int      `json:"year"`
	Kind    string   `json:"kind"` // movie, show, game
	Verdict string   `json:"verdict"`
	Why     string   `json:"why"`
	Until   string   `json:"until,omitempty"`
	What    string   `json:"what"` // "S1 E1-E8"
	Size    int64    `json:"size"`
	Paths   []string `json:"paths"`
	Sizes   []int64  `json:"sizes"`
	ByList  bool     `json:"byList"` // it waits because the list says so
	films   int
	Listed  string `json:"listed"`          // the title on the list
	Guess   string `json:"guess,omitempty"` // a title that looks like it
	Note    string `json:"note,omitempty"`
	Season  int    `json:"season"`
	Ep      int    `json:"ep"`
	Twice   bool   `json:"twice"`
	key     string
	eps     []media
}

func done(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "completed", "complete", "finished", "watched", "done", "beat", "beaten", "played":
		return true
	}
	return false
}
func unwanted(s string) bool {
	s = strings.ToLower(strings.ReplaceAll(s, "’", "'"))
	return s == "won't watch" || s == "wont watch" || s == "dropped" || s == "won't play"
}

var reCareful = regexp.MustCompile(`(?i)rewatch|not 100%|verify|unsure if (?:already )?seen|which version|3d version`)
var reNotCareful = regexp.MustCompile(`(?i)not a rewatch`)

func careful(note string) bool {
	return reCareful.MatchString(reNotCareful.ReplaceAllString(note, ""))
}

func kindOf(f file) string {
	if f.Game {
		return "game"
	}
	if f.M.Show {
		return "show"
	}
	return "movie"
}

func listKind(t string) string {
	switch strings.ToLower(t) {
	case "movie", "film":
		return "movie"
	case "game":
		return "game"
	case "book", "manga":
		return "book"
	case "":
		return ""
	}
	return "show" // TV Show, Anime, K-Drama ...
}

// find looks a title up. sure is false when it only looks alike and a person has to say yes.
func find(list []entry, alias map[string]string, f file) (e *entry, sure bool) {
	k, kind := norm(f.M.Title), kindOf(f)
	yes := false
	if a, ok := alias[kind+"|"+k]; ok {
		if a == "" {
			return nil, false
		}
		k, yes = norm(reParen.ReplaceAllString(a, "")), true
	}
	var close *entry
	var best *entry
	for i := range list {
		l := &list[i]
		lk := listKind(l.Type)
		if lk == "book" || (lk == "game") != (kind == "game") && lk != "" {
			continue
		}
		if l.key == k {
			// The same name can be a remake, or a film and a series.
			clash := l.year > 0 && f.M.Year > 0 && (l.year-f.M.Year > 1 || f.M.Year-l.year > 1) ||
				lk != "" && lk != kind && !(strings.EqualFold(l.Type, "anime") && kind == "movie")
			if yes || !clash {
				if best == nil || done(best.Status) && !done(l.Status) { // two rows: believe the careful one
					best = l
				}
				continue
			}
			close = l
			continue
		}
		if close == nil && alike(l.key, k) && (lk == kind || lk == "") {
			close = l
		}
	}
	if best != nil {
		return best, true
	}
	return close, false
}

// alike: a small typo, or one name is the beginning of the other.
func alike(a, b string) bool {
	if len(a) < 6 || len(b) < 6 {
		return false
	}
	long, short := a, b
	if len(a) < len(b) {
		long, short = b, a
	}
	if strings.HasPrefix(long, short+" ") && strings.Contains(short, " ") && (lastNumber(short) != "" || lastNumber(long) == "") {
		return true
	}
	if lastNumber(a) != lastNumber(b) {
		return false // "Now You See Me 2" isn't a typo of "Now You See Me"
	}
	return len(long)-len(short) <= 2 && distance(a, b) <= 2
}

func lastNumber(s string) string {
	f := strings.Fields(s)
	if len(f) > 0 && strings.Trim(f[len(f)-1], "0123456789") == "" {
		return f[len(f)-1]
	}
	return ""
}

func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([]int, len(y)+1)
	for j := range d {
		d[j] = j
	}
	for i := 1; i <= len(x); i++ {
		p := d[0]
		d[0] = i
		for j := 1; j <= len(y); j++ {
			c := p
			if x[i-1] != y[j-1] {
				c = 1 + min(p, d[j], d[j-1])
			}
			p, d[j] = d[j], c
		}
	}
	return d[len(y)]
}

// finished says whether this file has been watched, going by its row, and why.
func finished(e *entry, f file) (bool, string) {
	kind := kindOf(f)
	if unwanted(e.Status) {
		return true, "Your list says you don't want this one"
	}
	if kind != "show" {
		if done(e.Status) {
			return true, "Finished"
		}
		return false, "Your list says: " + e.Status
	}
	m := f.M
	season := m.Season
	if season == 0 {
		season = 1
	}
	if done(e.Status) {
		if e.Season == 0 || m.Season != 0 && m.Season <= e.Season || m.Season == 0 && e.Season == 1 {
			return true, "Finished"
		}
		if m.Season == 0 {
			return false, "Finished through season " + fmt.Sprint(e.Season) + ", but the file doesn't say its season"
		}
		return false, fmt.Sprintf("You finished season %d. This is season %d", e.Season, m.Season)
	}
	// Watching: only this season's earlier episodes count. Older seasons may have been skipped.
	if e.Through > 0 && m.Ep > 0 && max(m.Ep, m.EpTo) <= e.Through && season == max(1, e.Season) {
		return true, fmt.Sprintf("You're past it: watched through episode %d", e.Through)
	}
	return false, "Your list says: " + e.Status
}

type rules struct {
	WaitDays int
	Alias    map[string]string // file title -> list title you confirmed ("" = not this one)
	Ready    map[string]bool   // paths you said are fine to delete now
	Today    time.Time
}

func judge(files []file, list []entry, r rules) []*item {
	today := r.Today.Format("2006-01-02")
	groups := map[string]*item{}
	var out []*item
	for _, f := range files {
		kind := kindOf(f)
		key := kind + "|" + norm(f.M.Title)
		if kind == "movie" && f.M.Year > 0 {
			key += fmt.Sprint("|", f.M.Year)
		}
		it := item{Title: f.M.Title, Year: f.M.Year, Kind: kind, key: key}
		e, sure := find(list, r.Alias, f)
		switch {
		case e == nil:
			it.Verdict, it.Why = vUnknown, "Not on your list"
		case !sure:
			it.Verdict, it.Why, it.Guess, it.Note = vUnknown, "Not on your list by this name", e.Title, e.Note
			if e.year > 0 && f.M.Year > 0 && e.key == norm(f.M.Title) {
				it.Why = fmt.Sprintf("Your list has the %d one. This file says %d", e.year, f.M.Year)
			}
		default:
			it.Listed, it.Note = e.Title, e.Note
			ok, why := finished(e, f)
			it.Why = why
			until := ""
			if r.WaitDays > 0 && !f.Arrived.IsZero() {
				until = f.Arrived.AddDate(0, 0, r.WaitDays).Format("2006-01-02")
			}
			byList := e.KeepUntil > today
			if e.KeepUntil > until {
				until = e.KeepUntil
			}
			switch {
			case !ok:
				it.Verdict = vKeep
			case until > today && (byList || !r.Ready[f.Path]):
				it.Verdict, it.Until, it.ByList = vWait, until, byList
			case careful(e.Note) && !r.Ready[f.Path] && !unwanted(e.Status):
				it.Verdict = vLook
			default:
				it.Verdict = vSafe
			}
		}
		gk := it.key + "|" + it.Verdict + "|" + it.Why
		g := groups[gk]
		if g == nil {
			it.ID = fmt.Sprintf("i%d", len(out)+1)
			g = &it
			groups[gk] = g
			out = append(out, g)
		}
		g.Size += f.Size
		g.Paths, g.Sizes = append(g.Paths, f.Path), append(g.Sizes, f.Size)
		g.ByList = g.ByList || it.ByList
		if !f.Extra {
			g.films++
		}
		g.Until = max(g.Until, it.Until) // the whole row waits for its newest file
		g.eps = append(g.eps, f.M)
	}
	versions := map[string]int{}
	for _, g := range out {
		if g.Kind == "movie" {
			versions[g.key] += g.films
		}
	}
	for _, g := range out {
		g.What = describe(g)
		if g.Kind == "movie" {
			g.Twice = versions[g.key] > 1
		} else if g.Kind == "show" {
			seen := map[[2]int]bool{}
			for _, m := range g.eps {
				k := [2]int{m.Season, m.Ep}
				g.Twice = g.Twice || m.Ep > 0 && seen[k]
				seen[k] = true
				if m.Season > g.Season || m.Season == g.Season && max(m.Ep, m.EpTo) > g.Ep {
					g.Season, g.Ep = m.Season, max(m.Ep, m.EpTo)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// describe names the episodes in a row: "Season 1, episodes 1-8".
func describe(g *item) string {
	if g.Kind != "show" {
		if n := len(g.Paths); n > 1 && g.Kind == "movie" {
			return fmt.Sprintf("%d files", n)
		}
		return ""
	}
	by := map[int][]int{}
	for _, m := range g.eps {
		by[m.Season] = append(by[m.Season], m.Ep)
		for e := m.Ep + 1; m.Ep > 0 && e <= m.EpTo && e < m.Ep+50; e++ {
			by[m.Season] = append(by[m.Season], e)
		}
	}
	var ss []int
	for s := range by {
		ss = append(ss, s)
	}
	sort.Ints(ss)
	var parts []string
	for _, s := range ss {
		es := by[s]
		sort.Ints(es)
		var runs []string
		for i := 0; i < len(es); {
			j := i
			for j+1 < len(es) && es[j+1] <= es[j]+1 {
				j++
			}
			if es[i] == es[j] {
				runs = append(runs, fmt.Sprint(es[i]))
			} else {
				runs = append(runs, fmt.Sprintf("%d-%d", es[i], es[j]))
			}
			i = j + 1
		}
		name := fmt.Sprintf("Season %d", s)
		if s == 0 {
			name = ""
		}
		if len(es) > 0 && es[len(es)-1] > 0 {
			if name != "" {
				name += ", "
			}
			name += "episode"
			if len(es) > 1 {
				name += "s"
			}
			name += " " + strings.Join(runs, ", ")
		}
		if name != "" {
			parts = append(parts, name)
		}
	}
	return strings.Join(parts, " · ")
}
