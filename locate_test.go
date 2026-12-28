package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeDs4(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ds4Binary), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindDs4(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	if d := FindDs4("~/ds4"); d != "" {
		t.Fatalf("found %q in an empty home", d)
	}

	// A common location (the user's real layout).
	makeDs4(t, filepath.Join(home, "research", "ds4"))
	if d := FindDs4("~/ds4"); d != filepath.Join(home, "research", "ds4") {
		t.Fatalf("common location: got %q", d)
	}
	if tildePath(FindDs4("~/ds4")) != "~/research/ds4" {
		t.Fatalf("tildePath: %q", tildePath(FindDs4("~/ds4")))
	}

	// The configured folder wins when it's valid.
	makeDs4(t, filepath.Join(home, "custom", "place"))
	if d := FindDs4("~/custom/place"); d != filepath.Join(home, "custom", "place") {
		t.Fatalf("configured: got %q", d)
	}

	// A non-executable file doesn't count.
	plain := filepath.Join(home, "plain")
	os.MkdirAll(plain, 0o755)
	os.WriteFile(filepath.Join(plain, ds4Binary), []byte("x"), 0o644)
	if isDs4Dir(plain) {
		t.Fatal("non-executable file accepted")
	}
}

func TestFindDs4Walk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	// Unusual place, found by walking; hidden and Library folders are skipped.
	makeDs4(t, filepath.Join(home, ".cache", "ds4"))
	makeDs4(t, filepath.Join(home, "Library", "ds4"))
	if d := FindDs4(""); d != "" {
		t.Fatalf("should skip hidden/Library, got %q", d)
	}
	older := filepath.Join(home, "stuff", "ai", "ds4-old")
	newer := filepath.Join(home, "stuff", "ml", "ds4")
	makeDs4(t, older)
	makeDs4(t, newer)
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(older, ds4Binary), past, past)
	if d := FindDs4(""); d != newer {
		t.Fatalf("walk: got %q want newest %q", d, newer)
	}

	// Protected folders are searched only as a last resort.
	home2 := t.TempDir()
	t.Setenv("HOME", home2)
	makeDs4(t, filepath.Join(home2, "Documents", "tools", "ds4"))
	if d := FindDs4(""); d != filepath.Join(home2, "Documents", "tools", "ds4") {
		t.Fatalf("protected: got %q", d)
	}
}

func TestStartFindsDs4(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	dir := filepath.Join(home, "research", "ds4")
	os.MkdirAll(dir, 0o755)
	// A fake server that exits at once; we only check that it was found and launched.
	os.WriteFile(filepath.Join(dir, ds4Binary), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	var got string
	m := NewServerManager(func(string, any) {}, filepath.Join(home, "log.txt"), ServerConfig{Ds4Dir: "~/ds4", Port: 18999, Ctx: 1024})
	m.OnFound = func(d string) { got = d }
	if err := m.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got != "~/research/ds4" {
		t.Fatalf("OnFound got %q", got)
	}
	time.Sleep(300 * time.Millisecond)
	_ = m.Stop()
}
