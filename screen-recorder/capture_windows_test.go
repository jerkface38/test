//go:build windows

package main

import (
	"syscall"
	"testing"
	"unsafe"
)

// Runs on Windows, or under Wine (which has no Windows.Graphics.Capture: tests the fallback).
func TestWindowCapture(t *testing.T) {
	comInit()
	class, _ := syscall.UTF16PtrFromString("Static")
	title, _ := syscall.UTF16PtrFromString("capture test")
	h, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		0x10CF0000, 50, 50, 640, 480, 0, 0, 0, 0)
	if h == 0 {
		t.Skip("no desktop")
	}
	defer user32.NewProc("DestroyWindow").Call(h)
	if w, err := newWGCWindow(h); err != nil {
		t.Logf("graphics card way: %v", err)
	} else {
		w.close()
	}
	c := newWindowCapturer(h)
	defer c.close()
	f, err := c.grab()
	t.Logf("%s: %d x %d, %v", c.kind(), f.w, f.h, err)
	if err != nil || f.w < 100 || f.h < 100 {
		t.Fatal("no picture")
	}
}

func TestTakenShortcut(t *testing.T) {
	a := startHotkeys(map[rune]func(){'R': func() {}})
	b := startHotkeys(map[rune]func(){'R': func() {}})
	if a['R'] != "R" || b['R'] != "E" {
		t.Fatal(a, b)
	}
}
