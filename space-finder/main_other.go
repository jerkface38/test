//go:build !windows

package main

// A test build for Linux: folders from the environment, and a pretend Recycle Bin.

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func arrived(fi fs.FileInfo) time.Time { return fi.ModTime() }

type testPlat struct{ home string }

func (p testPlat) Drives() []drive {
	return []drive{{filepath.Join(p.home, "D"), 40e9, 2000e9}, {filepath.Join(p.home, "E"), 310e9, 4000e9}}
}
func (p testPlat) Desktop() string                         { return filepath.Join(p.home, "Desktop") }
func (p testPlat) PickFolder(string) (string, bool, error) { return os.Getenv("SF_PICK"), true, nil }
func (p testPlat) PickList(string) (string, bool, error)   { return "", false, nil }
func (p testPlat) Reveal(s string) error                   { return nil }
func (p testPlat) Open(string) error                       { return nil }
func (p testPlat) OpenBin() error                          { return nil }
func (p testPlat) Show()                                   {}
func (p testPlat) Quit()                                   {}
func (p testPlat) Trash(ps []string) error {
	bin := filepath.Join(p.home, "bin")
	_ = os.MkdirAll(bin, 0o755)
	for _, x := range ps {
		if err := os.Rename(x, filepath.Join(bin, filepath.Base(x))); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	h := os.Getenv("SF_HOME")
	a := newApp(filepath.Join(h, "data"), testPlat{h})
	ln, ok := listen()
	if !ok {
		return
	}
	go a.scan()
	fmt.Printf("http://%s/?t=%s\n", ln.Addr(), a.token)
	_ = http.Serve(ln, a.handler())
}
