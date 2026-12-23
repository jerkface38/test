package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNames(t *testing.T) {
	for in, w := range map[string]media{
		"A.Taxi.Driver.2017.720p.BluRay.x264-GROUP":                                                            {Title: "A Taxi Driver", Year: 2017},
		"Batman vs. Teenage Mutant Ninja Turtles 2019 BluRay 10Bit 1080p DD5.1 H265-GROUP":                     {Title: "Batman vs. Teenage Mutant Ninja Turtles", Year: 2019},
		"1408 2007 Directors Cut 1080p UHD BluRay DDP5 1 DV HDR x265-GROUP":                                    {Title: "1408", Year: 2007},
		"2 Guns 2013 UHD BluRay 2160p DDP 7 1 DV HDR x265-GROUP":                                               {Title: "2 Guns", Year: 2013},
		"2.Fast.2.Furious.2003.1080p.BrRip.x264.GROUP":                                                         {Title: "2 Fast 2 Furious", Year: 2003},
		"DEMON.LORD.2099.S01E07.1080p.AV1.10bit-GROUP":                                                         {Title: "DEMON LORD 2099", Show: true, Season: 1, Ep: 7},
		"Dexter Resurrection S02E03 Live Free and Die 2160p ATV WEB-DL DDP5 1":                                 {Title: "Dexter Resurrection", Show: true, Season: 2, Ep: 3},
		"Lanterns.2026.S01E05.1080p.WEB.h264-GROUP":                                                            {Title: "Lanterns", Year: 2026, Show: true, Season: 1, Ep: 5},
		"Altered.Carbon.S01-02.2018.1080p.Netflix.WebRip":                                                      {Title: "Altered Carbon", Show: true, Season: 2},
		"Hell Teacher Jigoku Sensei Nube 2025 S01E01-02 REPACK 1080p WEB-DL":                                   {Title: "Hell Teacher Jigoku Sensei Nube", Year: 2025, Show: true, Season: 1, Ep: 1, EpTo: 2},
		"In Spectre (2020) - S01E01 - One Eye One Leg [Bluray-1080p][10bit]":                                   {Title: "In Spectre", Year: 2020, Show: true, Season: 1, Ep: 1},
		"Hitoribocchi.no.Isekai.Kouryaku.E01.MULTi.1080p.x264-GROUP":                                           {Title: "Hitoribocchi no Isekai Kouryaku", Show: true, Ep: 1},
		"[Group] Tomb Raider King - 07 (1080p) [ABCD1234]":                                                     {Title: "Tomb Raider King", Show: true, Ep: 7},
		"Clayface (2026) 1080p WEBRip 5.1-GROUP":                                                               {Title: "Clayface", Year: 2026},
		"Den of Thieves 2 - Pantera (2025) (2160p AMZN WEB-DL H265 HDR10+ DDP Atmos 5.1 English - GROUP)":      {Title: "Den of Thieves 2 - Pantera", Year: 2025},
		"Flex x Cop (2024) S01 (1080p DSNP WEB-DL H264 SDR AAC 2.0 Korean - GROUP)":                            {Title: "Flex x Cop", Year: 2024, Show: true, Season: 1},
		"Blade Runner 2049 2017 1080p":                                                                         {Title: "Blade Runner 2049", Year: 2017},
		"From Old Country Bumpkin to Master Swordsman S01 2025 Complete 1080p Amazon WEB-DL AVC DDP 2 0-GROUP": {Title: "From Old Country Bumpkin to Master Swordsman", Show: true, Season: 1},
	} {
		if g := parseName(in); g != w {
			t.Errorf("%s\n got %+v\nwant %+v", in, g, w)
		}
	}
	r := filepath.FromSlash("/m")
	for in, w := range map[string]media{
		"/m/Arcane/Season 2/S02E07.mkv":                    {Title: "Arcane", Show: true, Season: 2, Ep: 7},
		"/m/Arcane/Season 2/Arcane - 07.mkv":               {Title: "Arcane", Show: true, Season: 2, Ep: 7},
		"/m/Cashero S01 1080p NF/Cashero.S01E03.1080p.mkv": {Title: "Cashero", Show: true, Season: 1, Ep: 3},
		"/m/Get Out 2017 UHD BluRay/get.out.mkv":           {Title: "get out", Year: 2017},
	} {
		if g := parsePath(r, filepath.FromSlash(in)); g != w {
			t.Errorf("%s\n got %+v\nwant %+v", in, g, w)
		}
	}
}

var seed = "/mnt/user-data/outputs/sf/Watch List.xlsx"

func at(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

func f(name string, arrived string) file {
	return file{Path: name, Size: 1e9, Arrived: at(arrived), M: parsePath("/m", "/m/"+name)}
}

// A real list and typical file names.
func TestVerdicts(t *testing.T) {
	s, err := openSheet(seed)
	if err != nil {
		t.Skip(err)
	}
	old := "2026-11-01"
	for _, c := range []struct{ name, arrived, want string }{
		{"Get Out 2017 UHD BluRay 1080p.mkv", old, vSafe},
		{"Get Out 2017 UHD BluRay 1080p.mkv", "2026-12-15", vWait},
		{"Dune.Part.Two.2024.1080p.WEB-DL.mkv", old, vSafe},
		{"Dune_3_2026_1080p.mkv", old, vUnknown},
		{"Dune.1984.1080p.mkv", old, vUnknown},
		{"Resident.Evil.2002.1080p.mkv", old, vUnknown}, // the list's is 2026
		{"Resident.Evil.2026.1080p.mkv", old, vSafe},
		{"Now.You.See.Me.2.2016.1080p.mkv", old, vSafe},
		{"Now.You.See.Me.3.2025.1080p.mkv", old, vUnknown},
		{"Dexter Resurrection S02E07 Game On 2160p.mkv", old, vSafe},
		{"Dexter.Resurrection.S02E08.1080p.mkv", old, vKeep},
		{"Dexter.Resurrection.S01E01.1080p.mkv", old, vKeep}, // the list only speaks about season 2
		{"Lanterns.2026.S01E01.1080p.mkv", old, vSafe},
		{"Lanterns.S02E01.1080p.mkv", old, vKeep},
		{"Arcane.S02E07.1080p.mkv", old, vSafe},
		{"Tomb Raider King S02E01 1080p.mkv", old, vKeep},
		{"Daredevil Born Again 2025 S01 1080p.mkv", old, vSafe},
		{"Daredevil Born Again 2025 S02 1080p.mkv", old, vKeep},
		{"Daredevil.2003.1080p.mkv", old, vUnknown}, // a film, the list has the series
		{"Fargo 1996 1080p.mkv", old, vSafe},
		{"Fargo.S01E01.1080p.mkv", old, vUnknown},
		{"Fast.&.Furious.2009.1080p.mkv", old, vLook}, // "rewatchable favorite"
		{"Shaolin.Soccer.2001.mkv", old, vLook},
		{"Hitmans Wifes Bodyguard 2021 2160p.mkv", old, vSafe},
		{"Crime 101 2026 1080p.mkv", old, vKeep},
		{"Classroom of the Elite S01 1080p.mkv", old, vKeep},
		{"Batman Knightfall Part 2 Knightquest 2026 UHD.mkv", old, vSafe},
		{"Batman.Knightfall.Part.1.Knightfall.2026.1080p.mkv", old, vUnknown},
		{"Escape.From.L.A.1996.1080p.mkv", old, vSafe},                        // won't watch
		{"Mushoku Tensei Jobless Reincarnation S02E01 1080p.mkv", old, vKeep}, // skipped season 2
		{"Mushoku Tensei Jobless Reincarnation S03E13 1080p.mkv", old, vSafe},
		{"Mushoku Tensei Jobless Reincarnation S03E14 1080p.mkv", old, vKeep},
		{"Tanya.the.Evil.S02E11.1080p.mkv", old, vKeep},
		{"Lakeview Terrace 2008 1080p.mkv", old, vUnknown},
	} {
		x := judge([]file{f(c.name, c.arrived)}, s.rows, rules{WaitDays: 14, Today: at("2026-12-23")})[0]
		if x.Verdict != c.want {
			t.Errorf("%s: %s (%s; list %q, guess %q), want %s", c.name, x.Verdict, x.Why, x.Listed, x.Guess, c.want)
		}
	}
}

func TestSheetEdit(t *testing.T) {
	b, err := os.ReadFile(seed)
	if err != nil {
		t.Skip(err)
	}
	p := filepath.Join(t.TempDir(), "l.xlsx")
	os.WriteFile(p, b, 0o644)
	s, _ := openSheet(p)
	n := len(s.rows)
	var row int
	for _, e := range s.rows {
		if e.Title == "Crime 101" {
			row = e.Row
		}
	}
	s.set(row, "Status", "Completed")
	s.set(row, "Finished on", "2026-12-23")
	s.set(s.last+1, "Title", `Tom & "Jerry" <3`)
	s.set(s.last+1, "Status", "Completed")
	s.set(s.last+1, "Season", "2")
	if err := s.save(p); err != nil {
		t.Fatal(err)
	}
	s, err = openSheet(p)
	if err != nil || len(s.rows) != n+1 {
		t.Fatal(err, len(s.rows), n)
	}
	l := s.rows[n]
	if l.Title != `Tom & "Jerry" <3` || l.Season != 2 || !done(l.Status) {
		t.Fatalf("%+v", l)
	}
	for _, e := range s.rows {
		if e.Row == row && (e.Status != "Completed" || e.FinishedOn != "2026-12-23" || e.Type != "Movie") {
			t.Fatalf("%+v", e)
		}
	}
	// Other programs must still read it.
	out, err := exec.Command("python3", "-c", `import openpyxl,sys
w=openpyxl.load_workbook(sys.argv[1]); s=w.active; r=s.max_row; print(s.cell(r,1).value, s.cell(r,4).value, s.cell(r,1).font.sz, len(w.sheetnames), s.freeze_panes)`, p).CombinedOutput()
	if string(out) != "Tom & \"Jerry\" <3 2 11.0 2 B2\n" {
		t.Fatal(string(out), err)
	}
	os.WriteFile(filepath.Join(filepath.Dir(p), "~$l.xlsx"), nil, 0o644) // Excel has it open
	if s.save(p) != errListOpen {
		t.Fatal("wrote while Excel had it open")
	}
}

func TestDescribe(t *testing.T) {
	x := judge([]file{f("X.S01E01.mkv", ""), f("X.S01E02.mkv", ""), f("X.S01E04.mkv", ""), f("X.S02E01.mkv", "")}, nil, rules{Today: at("2026-12-23")})
	if len(x) != 1 || x[0].What != "Season 1, episodes 1-2, 4 · Season 2, episode 1" || x[0].Season != 2 {
		t.Fatalf("%+v", x[0])
	}
}
