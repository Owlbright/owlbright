package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHomePathSafety(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ok := map[string]string{"~/Desktop/Receipts": filepath.Join(home, "Desktop/Receipts"), "Documents/x": filepath.Join(home, "Documents/x")}
	for in, want := range ok {
		if got, err := homePath(in); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"/etc", "~/../x", "~", "~/Library/Keychains", "~/.ssh", "~/Desktop/.hidden", "/Users/someone-else/x", ""} {
		if _, err := homePath(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestMoveFilesNeverOverwrites(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	desk := filepath.Join(home, "Desktop")
	os.MkdirAll(filepath.Join(desk, "Shots"), 0o755)
	for _, n := range []string{"Screenshot 1.png", "Screenshot 2.png", "notes.txt"} {
		os.WriteFile(filepath.Join(desk, n), []byte(n), 0o644)
	}
	os.WriteFile(filepath.Join(desk, "Shots", "Screenshot 2.png"), []byte("keep me"), 0o644)
	g := &pilotAgent{}
	out, handled, err := g.doMore(context.Background(), "move_files", pilotArgs{From: []string{"~/Desktop/Screenshot*.png"}, To: "~/Desktop/Shots"})
	if !handled || err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Moved 1") || !strings.Contains(out, "already there") {
		t.Fatalf("result: %s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(desk, "Shots", "Screenshot 2.png")); string(b) != "keep me" {
		t.Fatal("overwrote an existing file")
	}
	if _, err := os.Stat(filepath.Join(desk, "notes.txt")); err != nil {
		t.Fatal("moved a file that didn't match")
	}
	if _, _, err := g.doMore(context.Background(), "move_files", pilotArgs{From: []string{"~/Desktop/notes.txt"}, To: "~/Desktop/missing"}); err == nil {
		t.Fatal("moved into a folder that doesn't exist")
	}
	if _, _, err := g.doMore(context.Background(), "move_files", pilotArgs{From: []string{"~/Library/*"}, To: "~/Desktop/Shots"}); err == nil {
		t.Fatal("moved files out of Library")
	}
	if out, _, err := g.doMore(context.Background(), "new_folder", pilotArgs{Path: "~/Desktop/Receipts"}); err != nil || !strings.Contains(out, "~/Desktop/Receipts") {
		t.Fatalf("new_folder: %s %v", out, err)
	}
}

func TestAddEventAndReadPage(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("add_event", `{"title":"Dentist","start":"2026-12-28 15:30","minutes":45}`),
		call("add_event", `{"title":"Bad","start":"next tuesday"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.clock = func() time.Time { return time.Date(2026, 12, 26, 19, 0, 0, 0, time.Local) }
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	ev := io.did("addEvent")
	if len(ev) != 1 || ev[0]["year"] != 2026 || ev[0]["month"] != 12 || ev[0]["day"] != 28 || ev[0]["hour"] != 15 || ev[0]["minute"] != 30 || ev[0]["minutes"] != 45 {
		t.Fatalf("addEvent calls %v", ev)
	}
	first := s.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(first, "Now: Saturday 26 December 2026, 19:00") {
		t.Fatalf("the model isn't told the date: %s", first[:200])
	}
	if _, err := parseLocalTime("2026-12-28T09:05"); err != nil {
		t.Fatal(err)
	}
	// The never-touch list covers these tools too.
	g.cfg.NeverApps = []string{"Calendar"}
	if _, _, err := g.doMore(context.Background(), "add_event", pilotArgs{Title: "x", Start: "2026-12-28 10:00"}); err == nil {
		t.Fatal("add_event in a never-touch app")
	}
}

func TestKeyComboForms(t *testing.T) {
	for in, want := range map[string]string{`"cmd+n"`: "cmd+n", `["cmd","n"]`: "cmd+n", `"[\"cmd\", \"shift\", \"4\"]"`: "cmd+shift+4", `"return"`: "return"} {
		var k keyCombo
		if err := k.UnmarshalJSON([]byte(in)); err != nil || normalizeKeys(string(k)) != want {
			t.Errorf("%s: %q %v", in, k, err)
		}
	}
}

func TestBlockedFileChangeIsExplained(t *testing.T) {
	err := blockedErr(&os.PathError{Op: "mkdir", Path: "/x", Err: syscall.EPERM}, "/Users/x/Desktop/A")
	if !strings.Contains(err.Error(), "Bitdefender") || !strings.Contains(err.Error(), "Finder") {
		t.Errorf("not explained: %v", err)
	}
	other := errors.New("disk full")
	if blockedErr(other, "/x") != other {
		t.Error("other errors should pass through")
	}
}
