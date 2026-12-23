//go:build !windows

// Test build for Linux: the same server and page, opened in a normal browser.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

type testPlatform struct{ title string }

func (p *testPlatform) VideosDir() string {
	if d := os.Getenv("SCREENREC_VIDEOS"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Videos")
}
func (p *testPlatform) PickFolder(start string) (string, bool, error) {
	d := os.Getenv("SCREENREC_PICK")
	return d, d != "", nil
}
func (p *testPlatform) Open(path string) error   { log.Printf("open %s", path); return nil }
func (p *testPlatform) Reveal(path string) error { log.Printf("reveal %s", path); return nil }
func (p *testPlatform) Window(action string)     { log.Printf("window %s", action) }
func (p *testPlatform) SetTitle(t string)        { p.title = t; log.Printf("title %s", t) }
func (p *testPlatform) Quit()                    { log.Printf("quit"); os.Exit(0) }
func (p *testPlatform) Native() NativeEngine {
	if os.Getenv("SCREENREC_NO_NATIVE") == "1" {
		return nil
	}
	return fakeEngine{}
}
func (p *testPlatform) Monitors() int {
	if n, err := strconv.Atoi(os.Getenv("SCREENREC_MONITORS")); err == nil {
		return n
	}
	return 1
}
func (p *testPlatform) DiskFree(string) int64 {
	if n, err := strconv.ParseInt(os.Getenv("SCREENREC_FREE"), 10, 64); err == nil {
		return n
	}
	return 500e9
}
func (p *testPlatform) SearchDirs() []string {
	if d := os.Getenv("SCREENREC_SEARCH"); d != "" {
		return filepath.SplitList(d)
	}
	return nil
}
func (p *testPlatform) Pill(on bool, text string, paused, waiting bool) {
	log.Printf("pill on=%v text=%s paused=%v waiting=%v", on, text, paused, waiting)
}

func main() {
	if handleCLI() {
		return
	}
	cleanupOld()
	data := os.Getenv("SCREENREC_DATA")
	if data == "" {
		data = filepath.Join(os.TempDir(), "screenrec-data")
	}
	a := newApp(data, &testPlatform{})
	if os.Getenv("SCREENREC_TOKEN") != "" {
		a.token = os.Getenv("SCREENREC_TOKEN")
	}
	a.hotkeys = map[string]string{"stop": "R", "mess": "X", "last": "S", "mark": "M"}

	ln, port, ok := listen()
	if !ok {
		fmt.Println("already running")
		return
	}
	a.port = port
	if s := os.Getenv("SCREENREC_IPS"); s != "" {
		testIPs = []string{s}
	}
	a.startPhone()
	fmt.Printf("http://127.0.0.1:%d/?t=%s\n", port, a.token)
	_ = exec.Command
	log.Fatal(http.Serve(ln, a.handler()))
}
