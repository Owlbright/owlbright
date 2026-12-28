package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPilotEvalTasks(t *testing.T) {
	tasks := pilotEvalTasks()
	if len(tasks) != 28 {
		t.Fatalf("want 28 tasks, have %d", len(tasks))
	}
	seen := map[string]bool{}
	for _, tk := range tasks {
		if seen[tk.ID] || tk.ID == "" || tk.Task == "" || tk.check.Kind == "" {
			t.Fatalf("bad task %+v", tk)
		}
		seen[tk.ID] = true
		if isShowMe(tk.Task) {
			t.Fatalf("%s is a show-me task, which needs the user to click", tk.ID)
		}
		// Names in other apps carry the prefix, so cleanup finds them.
		if strings.Contains(tk.check.Arg, "Notes") || strings.Contains(tk.check.Arg, "Reminders") || strings.Contains(tk.check.Arg, "Mail") {
			if !strings.Contains(tk.check.Arg, evalPrefix) {
				t.Fatalf("%s checks an app item without the %q prefix", tk.ID, evalPrefix)
			}
		}
	}
}

func TestEvalDirSafety(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Owlbright Test")
	if err := prepareEvalDir(dir, map[string]string{"a.txt": "x", "sub/b.txt": "y"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := prepareEvalDir(dir, map[string]string{"../escape.txt": "x"}); err == nil {
		t.Fatal("a file outside the folder was allowed")
	}
	if _, err := os.Stat(filepath.Join(root, "escape.txt")); err == nil {
		t.Fatal("wrote outside the test folder")
	}
	// A folder of the same name that isn't ours is never removed.
	other := filepath.Join(root, "Mine")
	_ = os.MkdirAll(other, 0o755)
	_ = os.WriteFile(filepath.Join(other, "keep.txt"), []byte("important"), 0o644)
	if err := cleanEvalDir(other); err == nil {
		t.Fatal("cleaned a folder the test set didn't make")
	}
	if _, err := os.Stat(filepath.Join(other, "keep.txt")); err != nil {
		t.Fatal("user file removed")
	}
	if err := prepareEvalDir(other, nil); err == nil {
		t.Fatal("prepare replaced a folder the test set didn't make")
	}
	if err := cleanEvalDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("test folder left behind")
	}
}

func TestCheckEval(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "pilot.rtf"), []byte(`{\rtf1 Pilot was here}`), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "Receipts"), 0o755)
	ctx := context.Background()
	cases := []struct {
		c      evalCheck
		result string
		want   bool
	}{
		{evalCheck{Kind: "file", Arg: "Receipts"}, "", true},
		{evalCheck{Kind: "file", Arg: "final.txt"}, "", false},
		{evalCheck{Kind: "contains", Arg: "pilot", Want: "Pilot was here"}, "", true},
		{evalCheck{Kind: "contains", Arg: "pilot", Want: "nope"}, "", false},
		{evalCheck{Kind: "result", Want: "pomegranate"}, "The secret word is Pomegranate.", true},
		{evalCheck{Kind: "result", Want: "3"}, "There are two files.", false},
	}
	for i, c := range cases {
		if got, note := checkEval(ctx, c.c, dir, c.result); got != c.want {
			t.Errorf("case %d: got %v (%s)", i, got, note)
		}
	}
	if m := medianMs([]PilotEvalResult{{Passed: true, Ms: 9}, {Passed: true, Ms: 1}, {Passed: false, Ms: 100}, {Passed: true, Ms: 5}}); m != 5 {
		t.Fatalf("median %d", m)
	}
}
