package main

// Updating without a download button: the app looks in a few folders (its own, Downloads,
// Desktop) for a newer ScreenRecorder-<version>.zip / .exe / folder. "Update now" copies the
// new program over the running one (a running .exe can be renamed but not overwritten, so the
// old one is renamed to .old), starts it, and the new copy asks the old one to close
// (see listen() in server.go).

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Update struct {
	Version string `json:"version"`
	Path    string `json:"path"`
	Where   string `json:"where"`
	Kind    string `json:"kind"` // zip | exe | folder
}

// "ScreenRecorder-1.2.0.zip", "Screen Recorder 1.2.0 (1).exe", "ScreenRecorder-v1.2.0" (a folder).
// "ScreenRecorder-1.0.0-source.zip" does not match: that is the code, not the program.
var updateName = regexp.MustCompile(`(?i)^screen[ _-]?recorder[ _-]v?(\d+\.\d+\.\d+)(?: ?\(\d+\))?(\.zip|\.exe)?$`)
var exeName = regexp.MustCompile(`(?i)^screen[ _-]?recorder.*\.exe$`)

func findExeIn(dir string) string {
	for depth := 0; depth < 2; depth++ {
		var subs []string
		es, err := os.ReadDir(dir)
		if err != nil {
			return ""
		}
		for _, e := range es {
			if e.IsDir() {
				subs = append(subs, filepath.Join(dir, e.Name()))
			} else if exeName.MatchString(e.Name()) {
				return filepath.Join(dir, e.Name())
			}
		}
		if len(subs) != 1 { // a zip unpacked into one folder: look one level down
			return ""
		}
		dir = subs[0]
	}
	return ""
}

// findUpdate returns the newest version above current found in dirs, or nil.
func findUpdate(dirs []string, current string) *Update {
	var best *Update
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || seen[strings.ToLower(dir)] {
			continue
		}
		seen[strings.ToLower(dir)] = true
		es, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range es {
			m := updateName.FindStringSubmatch(e.Name())
			if m == nil || !versionLess(current, m[1]) {
				continue
			}
			if best != nil && !versionLess(best.Version, m[1]) {
				continue
			}
			full := filepath.Join(dir, e.Name())
			u := &Update{Version: m[1], Path: full, Where: dir}
			switch {
			case e.IsDir():
				exe := findExeIn(full)
				if exe == "" {
					continue
				}
				u.Kind, u.Path = "folder", exe
			case strings.EqualFold(m[2], ".zip"):
				u.Kind = "zip"
			case strings.EqualFold(m[2], ".exe"):
				u.Kind = "exe"
			default:
				continue
			}
			if st, err := os.Stat(u.Path); err != nil || st.Size() < 1<<20 && u.Kind != "zip" {
				continue
			}
			best = u
		}
	}
	return best
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// stageUpdate puts the new program in the app's own data folder and checks that it is a
// program that starts and says it is the version it should be.
func stageUpdate(u *Update, dataDir string) (string, error) {
	dir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "ScreenRecorder-"+u.Version+".exe")
	switch u.Kind {
	case "zip":
		zr, err := zip.OpenReader(u.Path)
		if err != nil {
			return "", fmt.Errorf("can't open %s: %v (is the download finished?)", filepath.Base(u.Path), err)
		}
		defer zr.Close()
		var found *zip.File
		for _, f := range zr.File {
			if !f.FileInfo().IsDir() && exeName.MatchString(filepath.Base(f.Name)) {
				found = f
				break
			}
		}
		if found == nil {
			return "", errors.New("there's no Screen Recorder program inside " + filepath.Base(u.Path))
		}
		if found.UncompressedSize64 > 200<<20 {
			return "", errors.New("the program in the zip is too big to be right")
		}
		rc, err := found.Open()
		if err != nil {
			return "", err
		}
		tmp := out + ".part"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(f, io.LimitReader(rc, 200<<20))
		rc.Close()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(tmp)
			return "", err
		}
		if err := os.Rename(tmp, out); err != nil {
			return "", err
		}
	default:
		if err := copyFile(u.Path, out); err != nil {
			return "", err
		}
	}
	head := make([]byte, 2)
	f, err := os.Open(out)
	if err != nil {
		return "", err
	}
	_, _ = io.ReadFull(f, head)
	f.Close()
	if !bytes.Equal(head, []byte("MZ")) && !bytes.Equal(head, []byte{0x7f, 'E'}) { // Windows or (test) Linux program
		return "", errors.New("that file isn't a program")
	}
	// Ask it for its version: it writes it to a file and exits without opening a window.
	vf := filepath.Join(dir, "version.txt")
	os.Remove(vf)
	cmd := exec.Command(out, "--version-file", vf)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("the new program won't start on this PC: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		return "", errors.New("the new program didn't answer")
	}
	b, _ := os.ReadFile(vf)
	if got := strings.TrimSpace(string(b)); got != u.Version {
		return "", fmt.Errorf("the file is named %s but says it is %q", u.Version, got)
	}
	return out, nil
}

// installOver replaces the program at target with newExe. A running .exe can be renamed
// but not overwritten, so the old one is kept as target+".old" until the next start.
func installOver(target, newExe string) error {
	old := target + ".old"
	os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		return fmt.Errorf("can't replace %s: %v", target, err)
	}
	if err := copyFile(newExe, target); err != nil {
		os.Rename(old, target)
		return fmt.Errorf("can't write %s: %v", target, err)
	}
	return nil
}

// cleanupOld removes the .old copy a previous update left. The old program may still be
// closing, so it tries for a while.
func cleanupOld() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	go func() {
		for i := 0; i < 30; i++ {
			if err := os.Remove(exe + ".old"); err == nil || os.IsNotExist(err) {
				return
			}
			time.Sleep(time.Second)
		}
	}()
}

// handleCLI: "--version-file <path>" writes the version and exits (used to check an update).
func handleCLI() bool {
	if len(os.Args) >= 3 && os.Args[1] == "--version-file" {
		_ = os.WriteFile(os.Args[2], []byte(AppVersion), 0o644)
		return true
	}
	return false
}

// updateFor: update files are named for Screen Recorder, so the phone program ignores them.
func updateFor(dirs []string) *Update {
	if appMode != "" {
		return nil
	}
	return findUpdate(dirs, AppVersion)
}
