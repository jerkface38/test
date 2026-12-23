package main

// The Watch List spreadsheet. The app reads it, and changes single cells in place, so colours,
// notes and extra columns that were added in Excel stay as they are.

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type entry struct {
	Row        int
	Title      string
	Type       string
	Status     string
	Season     int
	Through    int
	FinishedOn string
	KeepUntil  string
	Note       string
	year       int
	key        string
}

var columns = []string{"Title", "Type", "Status", "Season", "Through episode", "Finished on", "Keep until", "Note"}

type sheet struct {
	part  string         // the worksheet inside the file
	xml   string         // its text
	cols  map[string]int // heading -> column number, from 1
	last  int            // last row with a title
	rows  []entry
	files map[string][]byte
	order []*zip.FileHeader
}

type xCell struct {
	R  string `xml:"r,attr"`
	T  string `xml:"t,attr"`
	V  string `xml:"v"`
	Is xText  `xml:"is"`
}
type xText struct {
	T string `xml:"t"`
	R []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (t xText) text() string {
	s := t.T
	for _, r := range t.R {
		s += r.T
	}
	return s
}

func colNum(ref string) (col, row int) {
	i := 0
	for ; i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z'; i++ {
		col = col*26 + int(ref[i]-'A') + 1
	}
	return col, atoi(ref[i:])
}

func colName(n int) string {
	s := ""
	for ; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return s
}

func openSheet(file string) (*sheet, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("this isn't an Excel (.xlsx) file")
	}
	s := &sheet{files: map[string][]byte{}}
	for _, f := range z.File {
		if f.UncompressedSize64 > 100<<20 {
			return nil, errors.New("the spreadsheet is too big")
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		c, err := io.ReadAll(io.LimitReader(r, 100<<20))
		r.Close()
		if err != nil {
			return nil, err
		}
		h := f.FileHeader
		s.order = append(s.order, &h)
		s.files[f.Name] = c
	}
	var shared struct {
		SI []xText `xml:"si"`
	}
	if c := s.files["xl/sharedStrings.xml"]; c != nil {
		if err := xml.Unmarshal(c, &shared); err != nil {
			return nil, err
		}
	}
	for _, h := range s.order { // the first sheet with Title and Status headings
		if path.Dir(h.Name) != "xl/worksheets" {
			continue
		}
		var x struct {
			Rows []struct {
				R int     `xml:"r,attr"`
				C []xCell `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.Unmarshal(s.files[h.Name], &x); err != nil {
			return nil, err
		}
		cols := map[string]int{}
		var rows []entry
		last := 0
		for _, r := range x.Rows {
			vals := map[int]string{}
			for _, c := range r.C {
				n, _ := colNum(c.R)
				v := c.V
				switch c.T {
				case "s":
					if i, err := strconv.Atoi(c.V); err == nil && i >= 0 && i < len(shared.SI) {
						v = shared.SI[i].text()
					}
				case "inlineStr":
					v = c.Is.text()
				}
				vals[n] = strings.TrimSpace(v)
			}
			if len(cols) == 0 {
				for n, v := range vals {
					for _, w := range columns {
						if strings.EqualFold(v, w) {
							cols[w] = n
						}
					}
				}
				if cols["Title"] == 0 || cols["Status"] == 0 {
					cols = map[string]int{}
				}
				continue
			}
			g := func(c string) string { return vals[cols[c]] }
			if g("Title") == "" {
				continue
			}
			e := entry{Row: r.R, Title: g("Title"), Type: g("Type"), Status: g("Status"), Season: number(g("Season")), Through: number(g("Through episode")),
				FinishedOn: date(g("Finished on")), KeepUntil: date(g("Keep until")), Note: g("Note")}
			e.fill()
			rows = append(rows, e)
			last = r.R
		}
		if len(cols) > 0 {
			s.part, s.xml, s.cols, s.rows, s.last = h.Name, string(s.files[h.Name]), cols, rows, last
			if last == 0 {
				s.last = 1
			}
			return s, nil
		}
	}
	return nil, errors.New("the spreadsheet needs a row with the headings Title and Status")
}

func number(s string) int {
	f, _ := strconv.ParseFloat(s, 64)
	return int(f)
}

// date reads 2026-12-23, 12/23/2026, or Excel's own day number; "" if it's none of these.
func date(s string) string {
	for _, l := range []string{"2006-01-02", "1/2/2006", "1/2/06", "Jan 2, 2006", "January 2, 2006", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 30000 && f < 80000 {
		return time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(f)).Format("2006-01-02")
	}
	return ""
}

var (
	reParen    = regexp.MustCompile(`\s*\(([^)]*)\)`)
	reNoteYear = regexp.MustCompile(`^((?:19|20)\d\d)(?:-\d\d)?\b`)
)

func (e *entry) fill() {
	t := e.Title
	for _, x := range reParen.FindAllStringSubmatch(t, -1) {
		if y := atoi(x[1]); y > 1900 && y < 2100 {
			e.year = y
		}
	}
	if x := reNoteYear.FindStringSubmatch(e.Note); x != nil && e.year == 0 {
		e.year = atoi(x[1])
	}
	e.key = norm(reParen.ReplaceAllString(t, ""))
}

var esc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

var reStyle = regexp.MustCompile(`\ss="(\d+)"`)

// set puts a text or number in a cell of a row that may not exist yet.
func (s *sheet) set(row int, col string, val string) {
	n := s.cols[col]
	if n == 0 {
		return
	}
	ref := colName(n) + strconv.Itoa(row)
	cell := func(style string) string {
		if style != "" {
			style = ` s="` + style + `"`
		}
		if val == "" {
			return fmt.Sprintf(`<c r="%s"%s/>`, ref, style)
		}
		if _, err := strconv.Atoi(val); err == nil && (col == "Season" || col == "Through episode") {
			return fmt.Sprintf(`<c r="%s"%s><v>%s</v></c>`, ref, style, val)
		}
		return fmt.Sprintf(`<c r="%s"%s t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, esc.Replace(val))
	}
	reRow := regexp.MustCompile(`(?s)<row\b[^>]*\br="` + strconv.Itoa(row) + `"[^>]*?(?:/>|>.*?</row>)`)
	loc := reRow.FindStringIndex(s.xml)
	if loc == nil { // a new row after the last one that is smaller
		at := strings.Index(s.xml, "</sheetData>")
		if at < 0 {
			s.xml = strings.Replace(s.xml, "<sheetData/>", "<sheetData></sheetData>", 1)
			at = strings.Index(s.xml, "</sheetData>")
		}
		for _, r := range regexp.MustCompile(`<row\b[^>]*\br="(\d+)"`).FindAllStringSubmatchIndex(s.xml, -1) {
			if atoi(s.xml[r[2]:r[3]]) > row {
				at = r[0]
				break
			}
		}
		s.xml = s.xml[:at] + fmt.Sprintf(`<row r="%d">%s</row>`, row, cell(s.styleAbove(row, n))) + s.xml[at:]
		return
	}
	r := s.xml[loc[0]:loc[1]]
	if strings.HasSuffix(r, "/>") && !strings.Contains(r, "</row>") {
		r = strings.TrimSuffix(r, "/>") + "></row>"
	}
	reCell := regexp.MustCompile(`(?s)<c\b[^>]*\br="` + ref + `"[^>]*?(?:/>|>.*?</c>)`)
	if c := reCell.FindStringIndex(r); c != nil {
		style := ""
		if x := reStyle.FindStringSubmatch(r[c[0] : c[0]+strings.Index(r[c[0]:], ">")]); x != nil {
			style = x[1]
		}
		r = r[:c[0]] + cell(style) + r[c[1]:]
	} else {
		at := strings.Index(r, "</row>")
		for _, c := range regexp.MustCompile(`<c\b[^>]*\br="([A-Z]+)\d+"`).FindAllStringSubmatchIndex(r, -1) {
			if k, _ := colNum(r[c[2]:c[3]]); k > n {
				at = c[0]
				break
			}
		}
		r = r[:at] + cell(s.styleAbove(row, n)) + r[at:]
	}
	s.xml = s.xml[:loc[0]] + r + s.xml[loc[1]:]
}

// styleAbove copies the look of the same column in the last filled row.
func (s *sheet) styleAbove(row, col int) string {
	if s.last == row || s.last < 2 {
		return ""
	}
	x := regexp.MustCompile(`<c\b[^>]*\br="` + colName(col) + strconv.Itoa(s.last) + `"[^>]*>`).FindString(s.xml)
	if m := reStyle.FindStringSubmatch(x); m != nil {
		return m[1]
	}
	return ""
}

var errListOpen = errors.New("The spreadsheet is open in Excel. Close it there, then try again.")

func (s *sheet) save(file string) error {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, h := range s.order {
		c := s.files[h.Name]
		if h.Name == s.part {
			c = []byte(s.xml)
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: h.Name, Method: zip.Deflate, Modified: h.Modified})
		if err != nil {
			return err
		}
		if _, err := w.Write(c); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file), "~$"+filepath.Base(file))); err == nil {
		return errListOpen
	}
	tmp := file + ".new"
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	if _, err := openSheet(tmp); err != nil { // never replace a good file with a bad one
		os.Remove(tmp)
		return fmt.Errorf("the change couldn't be checked, so the spreadsheet was left alone: %w", err)
	}
	if err := os.Rename(tmp, file); err != nil {
		os.Remove(tmp)
		return errListOpen
	}
	return nil
}
