package main

// Reading what a video is from its file name.

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type media struct {
	Title  string
	Year   int
	Show   bool
	Season int // 0 = not said
	Ep     int // 0 = a whole season, or not said
	EpTo   int
}

var (
	reSE      = regexp.MustCompile(`(?i)(?:^|[\s\-(\[])S(\d{1,2})(?:\s?-\s?S?(\d{1,2}))?(?:\s?E(\d{1,4})(?:\s?-?\s?E?(\d{1,4}))?)?(?:v\d)?(?:$|[\s\-)\]])`)
	reX       = regexp.MustCompile(`(?i)(?:^|\s)(\d{1,2})x(\d{2,3})(?:$|\s)`)
	reE       = regexp.MustCompile(`(?i)(?:^|\s)E(?:P|pisode)?\s?(\d{1,4})(?:$|\s)`)
	reSeason  = regexp.MustCompile(`(?i)^(?:season|series)\s?(\d{1,2})\b`)
	reDash    = regexp.MustCompile(`^(.*\S)\s+-\s+(\d{1,4})(?:v\d)?(?:\s|$)`)
	reYear    = regexp.MustCompile(`(?:^|[\s(\[])(19\d\d|20[0-3]\d)(?:$|[\s)\]])`)
	reQuality = regexp.MustCompile(`(?i)(?:^|[\s(\[_])(?:\d{3,4}p|m1080p|4k|uhd|blu-?ray(?:rip)?|b[rd]-?rip|bdrip|web-?(?:dl|rip)?|hdtv|dvd(?:rip)?|hdrip|remux|x26[45]|h\s?26[45]|hevc|av1|xvid|cam|hdcam|telesync|screener|proper|repack|internal|extended|unrated|remastered|upscaled?|imax|directors? cut|dual|multi|half-sbs|3d|complete|nordic|vostfr|dovi|hdr10?|sdr|bd)(?:$|[\s)\]_,])`)
	reSite    = regexp.MustCompile(`^(?:\[[^\]]*\]\s*)+`)
	reSpaces  = regexp.MustCompile(`\s+`)
)

var videoExt = map[string]bool{".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".mpg": true, ".mpeg": true, ".webm": true, ".iso": true}

func isVideo(name string) bool { return videoExt[strings.ToLower(filepath.Ext(name))] }

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// parseName reads one name (a file without its ending, or a folder).
func parseName(s string) media {
	s = strings.ReplaceAll(s, "_", " ")
	if strings.Count(s, " ") < 2 || strings.Count(s, ".") > strings.Count(s, " ") {
		s = strings.ReplaceAll(s, ".", " ")
	}
	s = strings.TrimSpace(reSpaces.ReplaceAllString(reSite.ReplaceAllString(s, ""), " "))
	var m media
	end := len(s)
	cut := func(at int) { end = min(end, at) }
	if q := reQuality.FindStringIndex(s); q != nil && q[0] > 0 {
		cut(q[0])
	}
	if x := reSE.FindStringSubmatchIndex(s); x != nil {
		g := func(i int) int {
			if x[2*i] < 0 {
				return 0
			}
			return atoi(s[x[2*i]:x[2*i+1]])
		}
		m.Show, m.Season, m.Ep, m.EpTo = true, g(1), g(3), g(4)
		if to := g(2); to > m.Season && m.Ep == 0 { // "S01-02": the last one decides
			m.Season = to
		}
		cut(x[0])
	} else if x := reX.FindStringSubmatchIndex(s); x != nil && x[0] > 0 {
		m.Show, m.Season, m.Ep = true, atoi(s[x[2]:x[3]]), atoi(s[x[4]:x[5]])
		cut(x[0])
	} else if x := reE.FindStringSubmatchIndex(s); x != nil {
		m.Show, m.Ep = true, atoi(s[x[2]:x[3]])
		cut(x[0])
	} else if x := reDash.FindStringSubmatchIndex(s[:end]); x != nil {
		if n := atoi(s[x[4]:x[5]]); n < 1900 {
			m.Show, m.Ep = true, n
			cut(x[3])
		}
	}
	t := s[:end]
	ys := reYear.FindAllStringSubmatchIndex(t, -1)
	if len(ys) > 0 { // the last year, unless the name starts with it ("2012 2009 ...", "1917")
		if y := ys[len(ys)-1]; strings.TrimSpace(strings.Trim(t[:y[2]], "([ ")) != "" {
			m.Year = atoi(t[y[2]:y[3]])
			t = t[:y[2]]
		}
	}
	m.Title = strings.Trim(t, " -([.,")
	return m
}

// parsePath reads a file, with help from its folders when the name says too little.
func parsePath(root, path string) media {
	base := filepath.Base(path)
	m := parseName(strings.TrimSuffix(base, filepath.Ext(base)))
	for d := filepath.Dir(path); d != root && len(d) > len(root); d = filepath.Dir(d) {
		name := filepath.Base(d)
		if x := reSeason.FindStringSubmatch(name); x != nil {
			m.Show = true
			if m.Season == 0 {
				m.Season = atoi(x[1])
			}
			continue
		}
		p := parseName(name)
		if m.Title == "" || (m.Show && len(norm(m.Title)) < 3) {
			m.Title, m.Year = p.Title, max(m.Year, p.Year)
		}
		if norm(p.Title) == norm(m.Title) && m.Year == 0 {
			m.Year = p.Year
		}
		if p.Show && !m.Show && p.Title != "" { // "Show S01" folder with loosely named files
			m.Show, m.Season, m.Title, m.Year = true, p.Season, p.Title, p.Year
		}
		break
	}
	if m.Title == "" {
		m.Title = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return m
}

var roman = map[string]string{"ii": "2", "iii": "3", "iv": "4", "one": "1", "two": "2", "three": "3", "four": "4"}

// norm makes titles comparable: "Dune: Part Two" and "Dune.Part.Two" are the same.
func norm(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("&", " and ", "'", "", "’", "", "`", "", "\"", "").Replace(s)
	f := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range f {
		if n, ok := roman[w]; ok && i > 0 {
			f[i] = n
		}
	}
	if len(f) > 1 && f[0] == "the" {
		f = f[1:]
	}
	oneLetters := map[string]bool{}
	for _, w := range f {
		if len(w) == 1 && w[0] >= 'a' && w[0] <= 'z' {
			oneLetters[w] = true
		}
	}
	for i := 0; i+1 < len(f); { // "L.A." and "L A" are "LA"
		if a, b := f[i], f[i+1]; len(a) <= 3 && len(b) == 1 && oneLetters[f[i]] && b[0] >= 'a' && b[0] <= 'z' {
			f[i] = a + b
			oneLetters[f[i]] = true
			f = append(f[:i+1], f[i+2:]...)
			continue
		}
		i++
	}
	return strings.Join(f, " ")
}
