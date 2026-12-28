package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListFolderAndOpenFileStayInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Desktop", "T")
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	for _, f := range []string{"a.txt", "b.txt", ".hidden"} {
		_ = os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)
	}
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	out, err := g.doFiles(context.Background(), "list_folder", pilotArgs{Path: "~/Desktop/T"})
	if err != nil || !strings.Contains(out, "2 files and 1 folders") || strings.Contains(out, "hidden") {
		t.Fatalf("list: %q %v", out, err)
	}
	for _, bad := range []string{"/etc/hosts", "~/Library/Preferences/x.plist", "~/.ssh/id_rsa"} {
		if _, err := g.doFiles(context.Background(), "open_file", pilotArgs{Path: bad}); err == nil {
			t.Errorf("opened %s", bad)
		}
	}
	if _, err := g.doFiles(context.Background(), "open_file", pilotArgs{Path: "~/Desktop/T/nope.txt"}); err == nil || !strings.Contains(err.Error(), "no file") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := g.doFiles(context.Background(), "list_folder", pilotArgs{Path: "~/Library"}); err == nil {
		t.Error("listed Library")
	}
}

// saveIO plays a macOS 27 Save sheet: no labels, the name field focused.
// The second Return saves into whatever folder was typed last.
type saveIO struct {
	*fakePilotIO
	open    bool
	returns int
	typed   []string
	noSave  bool
}

func (s *saveIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	switch cmd {
	case "key":
		switch args["keys"] {
		case "cmd+s":
			s.open = true
		case "escape":
			s.open = false
		case "return":
			s.returns++
			if s.returns == 2 && !s.noSave && len(s.typed) >= 2 {
				_ = os.WriteFile(filepath.Join(s.typed[len(s.typed)-1], s.typed[0]+".rtf"), []byte("x"), 0o600)
				s.open = false
			}
		}
	case "type":
		s.typed = append(s.typed, args["text"].(string))
	case "focused":
		return json.RawMessage(`{"role":"text field","value":"Untitled"}`), nil
	case "tree":
		t := pilotTree{App: "TextEdit"}
		if s.open {
			t.Modal = &struct {
				Kind  string `json:"kind"`
				Title string `json:"title"`
			}{"sheet", "Untitled"}
		}
		b, _ := json.Marshal(t)
		return b, nil
	}
	return s.fakePilotIO.Call(ctx, cmd, args)
}

func TestSaveFileGoesToFolderAndNeverReplaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Desktop", "T")
	_ = os.MkdirAll(dir, 0o755)
	io := &saveIO{fakePilotIO: &fakePilotIO{}}
	g, _ := newTestAgent(t, io, &scripted{}, PilotConfig{})
	out, err := g.saveFile(context.Background(), "~/Desktop/T", "report")
	if err != nil || !strings.Contains(out, "Saved report.rtf") {
		t.Fatalf("%q %v", out, err)
	}
	if len(io.typed) != 2 || io.typed[0] != "report" || io.typed[1] != dir {
		t.Errorf("typed %v", io.typed)
	}
	// report.rtf is there now: the same name is refused before any key.
	io2 := &saveIO{fakePilotIO: &fakePilotIO{}}
	g2, _ := newTestAgent(t, io2, &scripted{}, PilotConfig{})
	if _, err := g2.saveFile(context.Background(), "~/Desktop/T", "report"); err == nil || !strings.Contains(err.Error(), "nothing was saved or overwritten") {
		t.Fatalf("same name: %v", err)
	}
	if len(io2.did("key")) != 0 {
		t.Error("pressed keys for a name that exists")
	}
	// The save doesn't land: the sheet is cancelled.
	io3 := &saveIO{fakePilotIO: &fakePilotIO{}, noSave: true}
	g3, _ := newTestAgent(t, io3, &scripted{}, PilotConfig{})
	if _, err := g3.saveFile(context.Background(), "~/Desktop/T", "other"); err == nil || !strings.Contains(err.Error(), "cancelled") || io3.open {
		t.Fatalf("not cancelled: %v open=%v", err, io3.open)
	}
	if _, err := g3.saveFile(context.Background(), "~/Desktop/Missing", "r"); err == nil {
		t.Error("saved into a missing folder")
	}
	if _, err := g3.saveFile(context.Background(), "~/Desktop/T", "a/b"); err == nil {
		t.Error("name with a slash")
	}
}

func TestRenameFileNeverReplaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Desktop", "T")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("d"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("k"), 0o600)
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	ctx := context.Background()
	if _, err := g.doFiles(ctx, "rename_file", pilotArgs{Path: "~/Desktop/T/draft.txt", Name: "keep.txt"}); err == nil {
		t.Fatal("replaced keep.txt")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(b) != "k" {
		t.Fatal("keep.txt changed")
	}
	for _, bad := range []string{"../x", ".hidden", "a/b", ""} {
		if _, err := g.doFiles(ctx, "rename_file", pilotArgs{Path: "~/Desktop/T/draft.txt", Name: bad}); err == nil {
			t.Errorf("accepted name %q", bad)
		}
	}
	if _, err := g.doFiles(ctx, "rename_file", pilotArgs{Path: "~/Desktop/T/draft.txt", Name: "final.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "final.txt")); err != nil {
		t.Fatal("not renamed")
	}
	if err := renameNoReplace(filepath.Join(dir, "final.txt"), filepath.Join(dir, "keep.txt")); err == nil {
		t.Fatal("RENAME_EXCL didn't refuse")
	}
}

func TestCmdSPointsAtSaveFile(t *testing.T) {
	io := &saveIO{fakePilotIO: &fakePilotIO{}}
	g, _ := newTestAgent(t, io, &scripted{}, PilotConfig{})
	out, err := g.do(context.Background(), "press_key", pilotArgs{Keys: "cmd+s"})
	if err != nil || !strings.Contains(out, "save_file") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDuplicateFileMakesACopyAndKeepsBoth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Desktop", "T")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "copy-me.txt"), []byte("hi"), 0o600)
	g, _ := newTestAgent(t, &fakePilotIO{}, &scripted{}, PilotConfig{})
	for _, want := range []string{"copy-me copy.txt", "copy-me copy 2.txt"} {
		if _, err := g.doFiles(context.Background(), "duplicate_file", pilotArgs{Path: "~/Desktop/T/copy-me.txt"}); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, want)); err != nil || string(b) != "hi" {
			t.Fatalf("%s: %q %v", want, b, err)
		}
	}
}

func TestAppendNote(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ answer, want string }{
		{"ok|Owlbright test edit", "Added the line"}, {"none", "no note"}, {"many", "more than one"},
	} {
		io := &fakePilotIO{note: c.answer}
		g, _ := newTestAgent(t, io, &scripted{}, PilotConfig{})
		out, err := g.doFiles(ctx, "append_note", pilotArgs{Title: "Owlbright test edit", Text: "second line"})
		got := out
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.answer, got)
		}
	}
	g, _ := newTestAgent(t, &fakePilotIO{note: "ok|x"}, &scripted{}, PilotConfig{NeverApps: []string{"Notes"}})
	if _, err := g.doFiles(ctx, "append_note", pilotArgs{Title: "x", Text: "y"}); err == nil {
		t.Error("touched Notes on the never-touch list")
	}
}

func TestSaveDialogSendsToSaveFile(t *testing.T) {
	g, _ := newTestAgent(t, &fakePilotIO{}, &scripted{}, PilotConfig{})
	g.tree = &pilotTree{App: "Microsoft Excel", Nodes: []pilotNode{{ID: 1, Role: "button", Label: "Save"}, {ID: 2, Role: "button", Label: "Cancel"}, {ID: 4, Role: "text field"}}}
	g.tree.Modal = &struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
	}{"sheet", "Book8"}
	one, two, four := 1, 2, 4
	if g.saveDialogRefusal("type_text", pilotArgs{ID: &four, Text: "grocery"}) == "" || g.saveDialogRefusal("click", pilotArgs{ID: &one}) == "" {
		t.Error("typing or clicking Save in the dialog wasn't sent to save_file")
	}
	if g.saveDialogRefusal("click", pilotArgs{ID: &two}) != "" || g.saveDialogRefusal("press_key", pilotArgs{Keys: "escape"}) != "" {
		t.Error("Cancel or escape refused")
	}
	g.tree.Modal = nil
	if g.saveDialogRefusal("type_text", pilotArgs{Text: "x"}) != "" {
		t.Error("refused with no dialog")
	}
}
