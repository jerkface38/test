package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SCREENREC_NEXTBIN is a program built with -X main.AppVersion=1.2.0.
func nextBin(t *testing.T) []byte {
	p := os.Getenv("SCREENREC_NEXTBIN")
	if p == "" {
		t.Skip("SCREENREC_NEXTBIN not set")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeZip(t *testing.T, path, inner string, data []byte) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(inner)
	w.Write(data)
	zw.Close()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindAndStage(t *testing.T) {
	bin := nextBin(t)
	dl, data := t.TempDir(), t.TempDir()
	// things that must NOT count as an update
	os.WriteFile(filepath.Join(dl, "ScreenRecorder-9.9.9-source.zip"), []byte("code"), 0o644)
	writeZip(t, filepath.Join(dl, "ScreenRecorder-0.9.0.zip"), "ScreenRecorder.exe", bin)
	writeZip(t, filepath.Join(dl, "ScreenRecorder-1.1.0.zip"), "ScreenRecorder.exe", bin)
	os.WriteFile(filepath.Join(dl, "notes.zip"), []byte("x"), 0o644)
	if u := findUpdate([]string{dl}, "1.1.0"); u != nil {
		t.Fatalf("found %+v, want nothing", u)
	}
	// the real one, with a browser's duplicate suffix, in a folder with a space
	writeZip(t, filepath.Join(dl, "ScreenRecorder-1.2.0 (1).zip"), "ScreenRecorder/Screen Recorder.exe", bin)
	u := findUpdate([]string{t.TempDir(), dl}, "1.1.0")
	if u == nil || u.Version != "1.2.0" || u.Kind != "zip" {
		t.Fatalf("got %+v", u)
	}
	out, err := stageUpdate(u, data)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, bin) {
		t.Fatal("staged program differs")
	}
	// a name that lies about its version is refused
	writeZip(t, filepath.Join(dl, "ScreenRecorder-1.9.0.zip"), "ScreenRecorder.exe", bin)
	u = findUpdate([]string{dl}, "1.1.0")
	if u.Version != "1.9.0" {
		t.Fatalf("got %+v", u)
	}
	if _, err := stageUpdate(u, data); err == nil || !strings.Contains(err.Error(), "says") {
		t.Fatalf("want a version mismatch error, got %v", err)
	}
	// a half-downloaded zip is refused with a clear message
	os.WriteFile(filepath.Join(dl, "ScreenRecorder-2.0.0.zip"), []byte("PK\x03\x04 broken"), 0o644)
	u = findUpdate([]string{dl}, "1.1.0")
	if _, err := stageUpdate(u, data); err == nil || !strings.Contains(err.Error(), "finished") {
		t.Fatalf("want a not-finished error, got %v", err)
	}
	// an unpacked folder and a bare .exe
	d2 := t.TempDir()
	os.MkdirAll(filepath.Join(d2, "ScreenRecorder-1.2.0", "ScreenRecorder-1.2.0"), 0o755)
	os.WriteFile(filepath.Join(d2, "ScreenRecorder-1.2.0", "ScreenRecorder-1.2.0", "ScreenRecorder.exe"), bin, 0o755)
	u = findUpdate([]string{d2}, "1.1.0")
	if u == nil || u.Kind != "folder" {
		t.Fatalf("folder: %+v", u)
	}
	if _, err := stageUpdate(u, data); err != nil {
		t.Fatal(err)
	}
	d3 := t.TempDir()
	os.WriteFile(filepath.Join(d3, "Screen Recorder 1.2.0.exe"), bin, 0o755)
	u = findUpdate([]string{d3}, "1.1.0")
	if u == nil || u.Kind != "exe" {
		t.Fatalf("exe: %+v", u)
	}
	if _, err := stageUpdate(u, data); err != nil {
		t.Fatal(err)
	}
}

func TestInstallOver(t *testing.T) {
	d := t.TempDir()
	target, fresh := filepath.Join(d, "app"), filepath.Join(d, "new")
	os.WriteFile(target, []byte("old"), 0o755)
	os.WriteFile(fresh, []byte("new"), 0o755)
	if err := installOver(target, fresh); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("target is %q", b)
	}
	if b, _ := os.ReadFile(target + ".old"); string(b) != "old" {
		t.Fatalf(".old is %q", b)
	}
	// a failed copy puts the old program back
	if err := installOver(target, filepath.Join(d, "missing")); err == nil {
		t.Fatal("want an error")
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("after failure target is %q", b)
	}
}

func TestVersionLess(t *testing.T) {
	for _, c := range [][3]string{{"1.2.10", "1.10.0", "less"}, {"1.1.0", "1.1.0", "same"}, {"2.0.0", "1.9.9", "more"}} {
		less := versionLess(c[0], c[1])
		if less != (c[2] == "less") {
			t.Errorf("%v: got %v", c, less)
		}
	}
}
