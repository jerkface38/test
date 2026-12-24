// codemap builds a Map of a project: every line belongs to a chunk, every chunk says what it
// does and why, and the links between chunks are worked out from the code itself.
//
//	codemap [-accept] [-goos windows] <project folder> <notes.md> <out.html> <out.md>
//
// The notes hold the words (see README.md for the form). The code says what touches what:
// for Go through Go's own type checker, for page code and Python by name, and between a page
// and its program by the addresses it asks for. It stops with a list when something isn't
// mapped, and marks chunks whose code changed after their notes were last checked (-accept
// says: the notes have been read against the code as it is now).
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

//go:embed map.html
var pageHTML string

type link struct {
	To   int    `json:"to"`
	How  string `json:"how"`  // code | page | shared | noted
	What string `json:"what"` // names, or the reason
}

type chunk struct {
	Name     string            `json:"name"`
	File     string            `json:"file"`
	Group    string            `json:"group"`
	From     int               `json:"from"`
	To       int               `json:"to"`
	Text     map[string]string `json:"text"`
	Problems []string          `json:"problems,omitempty"`
	Out      []link            `json:"out,omitempty"`
	Changed  bool              `json:"changed,omitempty"`
	at       string
	noted    []string
	sum      string
}

type problem struct{ ID, Title, Size, Proof, Text, Fix string }

type project struct {
	Name, About string
	Chunks      []*chunk
	Problems    []problem
	Code        map[string][]string
	Lines       int
}

var bad []string

func complain(f string, a ...any) { bad = append(bad, fmt.Sprintf(f, a...)) }

var fields = []string{"does", "why", "others", "breaks", "proof", "notice", "again"}

func readNotes(path string) *project {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	p := &project{Code: map[string][]string{}}
	var c *chunk
	var pr *problem
	file, group := "", ""
	std := map[string]string{}
	split := regexp.MustCompile(`^([a-z?]+): ?(.*)$`)
	for n, l := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		switch {
		case strings.HasPrefix(l, "# "):
			p.Name = l[2:]
		case strings.HasPrefix(l, "## file: "):
			file, group, std, c, pr = l[9:], "", map[string]string{}, nil, nil
		case strings.HasPrefix(l, "## "):
			c, pr = nil, nil
		case strings.HasPrefix(l, "### ") && file == "":
			f := strings.Split(l[4:], " | ")
			if len(f) != 4 {
				complain("line %d: a problem needs: id | title | size | proof", n+1)
				continue
			}
			p.Problems = append(p.Problems, problem{ID: f[0], Title: f[1], Size: f[2], Proof: f[3]})
			pr = &p.Problems[len(p.Problems)-1]
		case strings.HasPrefix(l, "### "):
			c = &chunk{Name: l[4:], File: file, Group: group, Text: map[string]string{}}
			for k, v := range std {
				c.Text[k] = v
			}
			p.Chunks = append(p.Chunks, c)
		case strings.TrimSpace(l) == "":
		default:
			m := split.FindStringSubmatch(l)
			switch {
			case pr != nil && m != nil && m[1] == "fix":
				pr.Fix = m[2]
			case pr != nil:
				pr.Text += l + " "
			case m == nil:
				complain("line %d isn't understood: %s", n+1, l)
			case m[1] == "about":
				p.About = m[2]
			case c == nil && m[1] == "group":
				group = m[2]
			case c == nil:
				std[m[1]] = m[2]
			case m[1] == "at":
				c.at = m[2]
			case m[1] == "link":
				c.noted = append(c.noted, m[2])
			case m[1] == "problem":
				c.Problems = strings.Split(m[2], ", ")
			default:
				c.Text[m[1]] = m[2]
			}
		}
	}
	return p
}

// place finds each chunk's lines. A chunk runs until the next one begins, so none is left out.
func (p *project) place(root string) {
	byFile := map[string][]*chunk{}
	for _, c := range p.Chunks {
		byFile[c.File] = append(byFile[c.File], c)
	}
	for f, cs := range byFile {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			complain("%v", err)
			continue
		}
		ls := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(b), "\r", ""), "\n"), "\n")
		p.Code[f] = ls
		p.Lines += len(ls)
		i := 0
		for n, c := range cs {
			if n == 0 {
				c.From = 1
				continue
			}
			for i++; i < len(ls) && !strings.HasPrefix(strings.TrimSpace(ls[i]), c.at); i++ {
			}
			if i >= len(ls) || c.at == "" {
				complain("%s: \"%s\" begins at \"%s\", which isn't there", f, c.Name, c.at)
				break
			}
			from := i
			for from > 0 && (strings.HasPrefix(ls[from-1], "//") || strings.HasPrefix(ls[from-1], "# ")) { // its own comment
				from--
			}
			c.From = from + 1
			cs[n-1].To = from
		}
		cs[len(cs)-1].To = len(ls)
	}
	names := map[string]bool{}
	for _, c := range p.Chunks {
		if names[c.Name] {
			complain("two chunks are called \"%s\"", c.Name)
		}
		names[c.Name] = true
		for _, k := range fields {
			if c.Text[k] == "" {
				complain("\"%s\" has no \"%s\"", c.Name, k)
			}
		}
		if ls := p.Code[c.File]; c.From > 0 && c.To >= c.From && c.To <= len(ls) {
			h := sha256.Sum256([]byte(strings.Join(ls[c.From-1:c.To], "\n")))
			c.sum = hex.EncodeToString(h[:6])
		} else {
			complain("\"%s\" has no lines", c.Name)
		}
	}
}

func (p *project) find(file string, line int) int {
	for i, c := range p.Chunks {
		if c.File == file && line >= c.From && line <= c.To {
			return i
		}
	}
	return -1
}

func (p *project) byName(n string) int {
	for i, c := range p.Chunks {
		if c.Name == n {
			return i
		}
	}
	return -1
}

type linkSet map[[2]int]map[string]map[string]bool // from,to → how → names

func (l linkSet) add(from, to int, how, what string) {
	if from < 0 || to < 0 || from == to {
		return
	}
	k := [2]int{from, to}
	if l[k] == nil {
		l[k] = map[string]map[string]bool{}
	}
	if l[k][how] == nil {
		l[k][how] = map[string]bool{}
	}
	l[k][how][what] = true
}

type quiet struct{ types.Importer }

func (q quiet) Import(p string) (*types.Package, error) {
	if pk, err := q.Importer.Import(p); err == nil {
		return pk, nil
	}
	pk := types.NewPackage(p, filepath.Base(p)) // outside code we don't map
	pk.MarkComplete()
	return pk, nil
}

// goLinks asks Go's type checker what each name really refers to.
func (p *project) goLinks(root, goos string, ls linkSet) {
	ctx := build.Default
	ctx.GOOS, ctx.CgoEnabled = goos, false
	bp, err := ctx.ImportDir(root, 0)
	if err != nil {
		return
	}
	fs := token.NewFileSet()
	var files []*ast.File
	for _, n := range append(append([]string{}, bp.GoFiles...), bp.TestGoFiles...) {
		f, err := parser.ParseFile(fs, filepath.Join(root, n), nil, 0)
		if err != nil {
			complain("%v", err)
			continue
		}
		files = append(files, f)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: quiet{importer.ForCompiler(fs, "source", nil)}, Error: func(error) {}}
	pkg, _ := conf.Check("main", fs, files, info)
	at := func(pos token.Pos) int {
		q := fs.Position(pos)
		rel, _ := filepath.Rel(root, q.Filename)
		return p.find(filepath.ToSlash(rel), q.Line)
	}
	shared := map[types.Object]string{} // fields and package-level values
	for _, o := range info.Defs {
		if v, ok := o.(*types.Var); ok && v.IsField() {
			shared[v] = v.Name()
		}
	}
	for _, n := range pkg.Scope().Names() {
		if v, ok := pkg.Scope().Lookup(n).(*types.Var); ok {
			shared[v] = n
		}
	}
	written := map[*ast.Ident]bool{}
	var mark func(e ast.Expr)
	mark = func(e ast.Expr) {
		switch t := e.(type) {
		case *ast.SelectorExpr:
			written[t.Sel] = true
		case *ast.Ident:
			written[t] = true
		case *ast.IndexExpr:
			mark(t.X)
		case *ast.StarExpr:
			mark(t.X)
		case *ast.ParenExpr:
			mark(t.X)
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for _, l := range n.Lhs {
					mark(l)
				}
			case *ast.IncDecStmt:
				mark(n.X)
			case *ast.CallExpr:
				if s, ok := n.Fun.(*ast.SelectorExpr); ok {
					switch s.Sel.Name {
					case "Store", "Swap", "Add", "CompareAndSwap":
						mark(s.X)
					}
				}
			}
			return true
		})
	}
	sets, reads := map[types.Object]map[int]bool{}, map[types.Object]map[int]bool{}
	for id, o := range info.Uses {
		if _, imp := o.(*types.PkgName); imp || o.Pkg() != pkg {
			continue
		}
		from := at(id.Pos())
		if from < 0 {
			continue
		}
		if v, ok := o.(*types.Var); ok {
			o = v.Origin()
			if shared[o] == "" {
				continue
			}
			m := reads
			if written[id] {
				m = sets
			}
			if m[o] == nil {
				m[o] = map[int]bool{}
			}
			m[o][from] = true
			if v.IsField() {
				continue
			}
		}
		if f, ok := o.(*types.Func); ok { // through an interface it reaches every type that fits
			if r := f.Type().(*types.Signature).Recv(); r != nil {
				if it, ok := r.Type().Underlying().(*types.Interface); ok {
					for _, n := range pkg.Scope().Names() {
						t, ok := pkg.Scope().Lookup(n).(*types.TypeName)
						if !ok || types.IsInterface(t.Type()) {
							continue
						}
						pt := types.NewPointer(t.Type())
						if types.Implements(pt, it) {
							if m, _, _ := types.LookupFieldOrMethod(pt, true, pkg, f.Name()); m != nil && m.Pkg() == pkg {
								ls.add(from, at(m.Pos()), "code", f.Name())
							}
						}
					}
				}
			}
		}
		ls.add(from, at(o.Pos()), "code", o.Name())
	}
	// Two pieces that never call each other but use the same remembered value: one changes it,
	// the other relies on it. Only for values few pieces change, or everything would be linked.
	for o, ws := range sets {
		if len(ws) > 4 || len(reads[o]) > 8 || len(shared[o]) < 4 {
			continue
		}
		for w := range ws {
			for r := range reads[o] {
				if strings.HasSuffix(p.Chunks[w].File, "_test.go") || strings.HasSuffix(p.Chunks[r].File, "_test.go") {
					continue
				}
				ls.add(r, w, "shared", shared[o])
			}
		}
	}
}

var (
	defJS  = regexp.MustCompile(`(?:^|[^\w.])(?:function\s+|const\s+|let\s+)([A-Za-z_]\w{2,})\s*(?:\(|=\s*(?:async\s*)?\()`)
	defPy  = regexp.MustCompile(`^\s*(?:def|class)\s+(\w{3,})`)
	addrGo = regexp.MustCompile(`(?:api|on)\("([a-z/]+)"`)
	addrJS = regexp.MustCompile(`(?:api\("|/api/|post\(")([a-z]+(?:/[a-z]+)?)\b`)
	tagGo  = regexp.MustCompile("^\\s*(\\w+)\\s+\\S.*json:\"(\\w{4,})")
	tagStr = regexp.MustCompile(`^type (?:Settings|NativeStatus) struct`)
)

// nameLinks: page code and Python by the names of their functions; a page to its program by
// the addresses it asks for, and by the names of the settings and status it reads.
func (p *project) nameLinks(ls linkSet) {
	routes, tags := map[string]int{}, map[string]int{}
	files := make([]string, 0, len(p.Code))
	for f := range p.Code {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") {
			continue
		}
		in := false
		for i, l := range p.Code[f] {
			for _, m := range addrGo.FindAllStringSubmatch(l, -1) {
				routes[m[1]] = p.find(f, i+1)
			}
			if tagStr.MatchString(l) {
				in = true
			} else if strings.HasPrefix(l, "}") {
				in = false
			}
			if m := tagGo.FindStringSubmatch(l); in && m != nil {
				tags[m[2]] = p.find(f, i+1)
			}
		}
	}
	for _, f := range files {
		ext := filepath.Ext(f)
		def := defJS
		switch ext {
		case ".html":
		case ".py":
			def = defPy
		default:
			continue
		}
		where := map[string]int{}
		for i, l := range p.Code[f] {
			for _, m := range def.FindAllStringSubmatch(l, -1) {
				if _, ok := where[m[1]]; !ok {
					where[m[1]] = p.find(f, i+1)
				}
			}
		}
		word := regexp.MustCompile(`\w+`)
		id := regexp.MustCompile(`\$\("(\w+)"\)|\[\["(\w+)"`)
		ids := map[string]int{}
		idDef := regexp.MustCompile(`id="(\w+)"`)
		for i, l := range p.Code[f] {
			for _, m := range idDef.FindAllStringSubmatch(l, -1) {
				if ids[m[1]] == 0 {
					ids[m[1]] = p.find(f, i+1) + 1
				}
			}
		}
		for i, l := range p.Code[f] {
			from := p.find(f, i+1)
			if strings.HasPrefix(strings.TrimSpace(l), "//") || strings.HasPrefix(p.Chunks[from].at, `"use strict"`) {
				continue
			}
			for _, w := range word.FindAllString(l, -1) {
				if to, ok := where[w]; ok {
					ls.add(from, to, "code", w)
				}
			}
			if ext != ".html" {
				continue
			}
			for _, m := range addrJS.FindAllStringSubmatch(l, -1) {
				if to, ok := routes[m[1]]; ok {
					ls.add(from, to, "page", m[1])
				}
			}
			for _, m := range id.FindAllStringSubmatch(l, -1) {
				if to := ids[m[1]+m[2]]; to > 0 {
					ls.add(from, to-1, "code", m[1]+m[2])
				}
			}
			for t, to := range tags {
				if i := strings.Index(l, "."+t); i >= 0 && !isWord(l, i+1+len(t)) {
					ls.add(from, to, "page", t)
				}
			}
		}
	}
}

func isWord(s string, i int) bool {
	return i < len(s) && (s[i] == '_' || s[i] >= '0' && s[i] <= '9' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z')
}

func main() {
	accept := flag.Bool("accept", false, "the notes match the code as it is now")
	goos := flag.String("goos", "windows", "which system's Go files to follow first")
	skip := flag.String("skip", `^(third_party|build)/|\.(syso|png|ico)$|^\.|go\.sum$`, "files that aren't ours to map")
	flag.Parse()
	if flag.NArg() != 4 {
		fmt.Fprintln(os.Stderr, "codemap [-accept] <project folder> <notes.md> <out.html> <out.md>")
		os.Exit(2)
	}
	root, notes := flag.Arg(0), flag.Arg(1)
	p := readNotes(notes)
	p.place(root)
	no := regexp.MustCompile(*skip)
	_ = filepath.WalkDir(root, func(f string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, f)
		rel = filepath.ToSlash(rel)
		if err == nil && !d.IsDir() && !no.MatchString(rel) && !strings.Contains(rel, "__pycache__") && p.Code[rel] == nil {
			complain("%s isn't on the map", rel)
		}
		return nil
	})
	known := map[string]bool{}
	for _, x := range p.Problems {
		known[x.ID] = true
	}
	ls := linkSet{}
	if len(bad) == 0 {
		p.goLinks(root, *goos, ls)
		p.goLinks(root, "linux", ls)
		p.nameLinks(ls)
	}
	for i, c := range p.Chunks {
		for _, x := range c.Problems {
			if !known[x] {
				complain("\"%s\" points to problem %s, which isn't there", c.Name, x)
			}
		}
		for _, l := range c.noted {
			to, why, _ := strings.Cut(l, " | ")
			if n := p.byName(to); n < 0 {
				complain("\"%s\" links to \"%s\", which isn't there", c.Name, to)
			} else {
				ls.add(i, n, "noted", why)
			}
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		fmt.Fprintln(os.Stderr, strings.Join(bad, "\n"))
		os.Exit(1)
	}
	for k, hows := range ls {
		for _, how := range []string{"code", "page", "shared", "noted"} {
			if len(hows[how]) == 0 {
				continue
			}
			var w []string
			for n := range hows[how] {
				w = append(w, n)
			}
			sort.Strings(w)
			p.Chunks[k[0]].Out = append(p.Chunks[k[0]].Out, link{k[1], how, strings.Join(w, ", ")})
		}
	}
	n := 0
	for _, c := range p.Chunks {
		sort.SliceStable(c.Out, func(i, j int) bool { return c.Out[i].To < c.Out[j].To })
		n += len(c.Out)
	}

	seenFile := strings.TrimSuffix(notes, ".md") + ".seen.json"
	seen := map[string]string{}
	if b, err := os.ReadFile(seenFile); err == nil {
		_ = json.Unmarshal(b, &seen)
	}
	changed := 0
	for _, c := range p.Chunks {
		if seen[c.Name] != c.sum {
			if c.Changed = !*accept; c.Changed {
				changed++
				fmt.Printf("changed since its notes were checked: %s (%s:%d)\n", c.Name, c.File, c.From)
			}
		}
	}
	if *accept {
		seen = map[string]string{}
		for _, c := range p.Chunks {
			seen[c.Name] = c.sum
		}
		b, _ := json.MarshalIndent(seen, "", " ")
		_ = os.WriteFile(seenFile, b, 0o644)
	}
	j, _ := json.Marshal(p) // "<" comes out as \u003c, so the code can't end the script
	page := strings.Replace(strings.Replace(pageHTML, "/*NAME*/", p.Name, 1), "/*DATA*/null", string(j), 1)
	if err := os.WriteFile(flag.Arg(2), []byte(page), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(flag.Arg(3), []byte(p.forClaude()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%d lines in %d files, all in %d chunks; %d links; %d problems; %d chunks to look at again\n", p.Lines, len(p.Code), len(p.Chunks), n, len(p.Problems), changed)
}

// forClaude is the same Map as text, for a Claude chat that is about to change the code.
func (p *project) forClaude() string {
	var b strings.Builder
	in := make([][]string, len(p.Chunks))
	for _, c := range p.Chunks {
		for _, l := range c.Out {
			in[l.To] = append(in[l.To], c.Name+" ["+l.What+"]")
		}
	}
	fmt.Fprintf(&b, "# Map of %s (for Claude)\n\n%s\n\nMade by codemap from the code and its notes; don't edit this copy, change the notes. Before changing a chunk: read it, everything under \"touched by\", and \"breaks\". Line numbers are from when it was made.\n\n## Problems\n\n", p.Name, p.About)
	for _, x := range p.Problems {
		fmt.Fprintf(&b, "- **%s %s** (%s, %s). %sFix: %s\n", x.ID, x.Title, x.Size, x.Proof, x.Text, x.Fix)
	}
	last := ""
	for i, c := range p.Chunks {
		if c.File != last {
			last = c.File
			fmt.Fprintf(&b, "\n## %s\n", last)
		}
		fmt.Fprintf(&b, "\n### %s (lines %d-%d)\n", c.Name, c.From, c.To)
		if c.Changed {
			b.WriteString("- CHANGED since these notes were checked\n")
		}
		for _, k := range fields {
			fmt.Fprintf(&b, "- %s: %s\n", k, c.Text[k])
		}
		if len(c.Problems) > 0 {
			fmt.Fprintf(&b, "- problems: %s\n", strings.Join(c.Problems, ", "))
		}
		var out []string
		for _, l := range c.Out {
			out = append(out, p.Chunks[l.To].Name+" ["+l.What+"]")
		}
		if len(out) > 0 {
			fmt.Fprintf(&b, "- uses: %s\n", strings.Join(out, "; "))
		}
		if len(in[i]) > 0 {
			fmt.Fprintf(&b, "- touched by: %s\n", strings.Join(in[i], "; "))
		}
	}
	return b.String()
}
