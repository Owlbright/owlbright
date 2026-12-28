package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// File tools found missing by the test set: the model couldn't open a file
// by its path, count what's in a folder, or get a Save dialog to the right
// folder, and spent minutes clicking. All stay inside the home folder.

func pilotFileToolDefs() []ToolDef {
	return []ToolDef{
		{Name: "open_file", Description: "Open a file in the home folder, like \"~/Desktop/notes.txt\", in its usual app or in the app you name.",
			Parameters: pilotObj(`"path":{"type":"string"},"app":{"type":"string","description":"App to open it in, if the user named one"}`, "path")},
		{Name: "list_folder", Description: "List what's in a folder in the home folder (names only, hidden files left out). Use it to answer questions about files instead of reading Finder.",
			Parameters: pilotObj(`"path":{"type":"string","description":"Like ~/Downloads"}`, "path")},
		{Name: "rename_file", Description: "Rename a file or folder in the home folder, like path \"~/Desktop/draft.txt\" and name \"final.txt\". Never replaces an existing file.",
			Parameters: pilotObj(`"path":{"type":"string"},"name":{"type":"string","description":"The new name only, not a path"}`, "path", "name")},
		{Name: "duplicate_file", Description: "Duplicate a file in the home folder next to itself, like Finder's Duplicate: \"report.txt\" becomes \"report copy.txt\". Never replaces anything.",
			Parameters: pilotObj(`"path":{"type":"string"}`, "path")},
		{Name: "append_note", Description: "Add text as a new line at the end of an existing note in Notes, found by its title. Use it instead of clicking into the note.",
			Parameters: pilotObj(`"title":{"type":"string","description":"The note's title"},"text":{"type":"string"}`, "title", "text")},
		{Name: "save_file", Description: "Save the document in front into a folder under a name, through its Save dialog. Never overwrites a file that's already there.",
			Parameters: pilotObj(`"path":{"type":"string","description":"Folder, like ~/Desktop/Owlbright Test"},"name":{"type":"string","description":"File name, like report"}`, "path", "name")},
	}
}

func (g *pilotAgent) doFiles(ctx context.Context, name string, a pilotArgs) (string, error) {
	switch name {
	case "open_file":
		p, err := homeTarget(a.Path)
		if err != nil {
			return "", err
		}
		fi, err := os.Stat(p)
		if err != nil {
			return "", fmt.Errorf("there's no file at %s", tildePath(p))
		}
		if fi.IsDir() {
			return "", errors.New("that's a folder: use open_folder")
		}
		args := []string{p}
		app := strings.TrimSpace(a.App)
		if app != "" {
			if g.never(app, "") {
				return "", fmt.Errorf("%s is on the user's never-touch list", app)
			}
			path := findApp(app)
			if path == "" {
				return "", fmt.Errorf("can't find an app called %q", app)
			}
			args = []string{"-a", path, p}
		}
		if err := exec.CommandContext(ctx, "open", args...).Run(); err != nil {
			return "", blockedErr(err, p)
		}
		_ = sleepCtx(ctx, 1000*time.Millisecond)
		msg := "Opened " + tildePath(p)
		if app != "" {
			msg += " in " + app
			return msg + "." + g.confirmFront(ctx, app), nil
		}
		return msg + ".", nil

	case "list_folder":
		p, err := homeTarget(a.Path)
		if err != nil {
			return "", err
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("there's no folder at %s", tildePath(p))
			}
			return "", blockedErr(err, p)
		}
		var files, dirs []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if e.IsDir() {
				dirs = append(dirs, e.Name()+"/")
			} else {
				files = append(files, e.Name())
			}
		}
		sort.Strings(files)
		sort.Strings(dirs)
		all := append(dirs, files...)
		more := ""
		if len(all) > 200 {
			more = fmt.Sprintf(" (and %d more)", len(all)-200)
			all = all[:200]
		}
		return fmt.Sprintf("%s holds %d files and %d folders: %s%s.", tildePath(p), len(files), len(dirs), strings.Join(all, ", "), more), nil

	case "save_file":
		return g.saveFile(ctx, a.Path, a.Name)

	case "append_note":
		if g.never("Notes", "com.apple.Notes") {
			return "", errors.New("Notes is on the user's never-touch list")
		}
		raw, err := g.io.Call(ctx, "appendNote", map[string]any{"title": a.Title, "text": a.Text})
		if err != nil {
			return "", err
		}
		var r struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal(raw, &r)
		switch {
		case r.Result == "none":
			return "", fmt.Errorf("there's no note called %q", a.Title)
		case r.Result == "many":
			return "", fmt.Errorf("more than one note is called %q; nothing was changed. Ask the user which one", a.Title)
		case strings.HasPrefix(r.Result, "ok|"):
			return fmt.Sprintf("Added the line to the note %q.", strings.TrimPrefix(r.Result, "ok|")), nil
		}
		return "", fmt.Errorf("Notes didn't confirm the change (%s)", r.Result)

	case "duplicate_file":
		p, err := homePath(a.Path)
		if err != nil {
			return "", err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return "", fmt.Errorf("there's nothing at %s", tildePath(p))
		}
		if !fi.Mode().IsRegular() {
			return "", errors.New("only plain files can be duplicated with this; for folders use Finder")
		}
		ext := filepath.Ext(p)
		base := strings.TrimSuffix(filepath.Base(p), ext)
		var dst string
		for i := 1; i < 100; i++ {
			name := base + " copy" + ext
			if i > 1 {
				name = fmt.Sprintf("%s copy %d%s", base, i, ext)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(p), name)); err != nil {
				dst = filepath.Join(filepath.Dir(p), name)
				break
			}
		}
		if dst == "" {
			return "", errors.New("too many copies already")
		}
		if err := copyNoReplace(p, dst, fi.Mode().Perm()); err != nil {
			return "", blockedErr(err, dst)
		}
		return fmt.Sprintf("Made %s.", tildePath(dst)), nil

	case "rename_file":
		p, err := homePath(a.Path)
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(a.Name)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/:") || strings.HasPrefix(name, ".") {
			return "", errors.New("give a plain new name, like final.txt")
		}
		if _, err := os.Lstat(p); err != nil {
			return "", fmt.Errorf("there's nothing at %s", tildePath(p))
		}
		dst := filepath.Join(filepath.Dir(p), name)
		if dst == p {
			return "It already has that name.", nil
		}
		// Hard links refuse to replace; a case-only change on macOS's
		// case-insensitive disk is the same file, so rename it directly.
		if strings.EqualFold(dst, p) {
			if err := os.Rename(p, dst); err != nil {
				return "", blockedErr(err, p)
			}
		} else if _, err := os.Lstat(dst); err == nil {
			return "", fmt.Errorf("%s already exists; nothing was renamed. Ask the user what to do", tildePath(dst))
		} else if err := renameNoReplace(p, dst); err != nil {
			return "", blockedErr(err, p)
		}
		return fmt.Sprintf("Renamed %s to %s.", tildePath(p), name), nil
	}
	return "", fmt.Errorf("unknown tool %s", name)
}

// homeTarget is a path in the home folder (the home folder itself allowed),
// never in Library or a hidden folder.
func homeTarget(p string) (string, error) {
	home, _ := os.UserHomeDir()
	if t := strings.TrimSpace(p); t == "~" || t == "~/" || t == home {
		return home, nil
	}
	return homePath(p)
}

// saveFile drives the front app's Save dialog. On macOS 27 the dialog's
// fields and buttons have no labels (seen live in TextEdit), so it goes by
// focus and keys: the name field has focus when the sheet opens. Success is
// judged on disk, and a name already in the folder is refused up front, so
// nothing is ever replaced.
func (g *pilotAgent) saveFile(ctx context.Context, folder, name string) (string, error) {
	dir, err := homeTarget(folder)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s isn't a folder; make it first", tildePath(dir))
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "/:") || strings.HasPrefix(name, ".") {
		return "", errors.New("give a plain file name, like report")
	}
	if g.tree != nil && g.never(g.tree.App, g.tree.BundleID) {
		return "", fmt.Errorf("%s is on the user's never-touch list", g.tree.App)
	}
	if f := savedAs(dir, name); f != "" {
		return "", fmt.Errorf("%s is already in %s; nothing was saved or overwritten. Ask the user for another name", f, tildePath(dir))
	}
	key := func(k string) error {
		_, err := g.io.Call(ctx, "key", map[string]any{"keys": k})
		return err
	}
	typ := func(t string) error {
		_, err := g.io.Call(ctx, "type", map[string]any{"text": t})
		return err
	}
	if !g.dialogOpen(ctx) {
		if err := key("cmd+s"); err != nil {
			return "", err
		}
		ok := false
		for i := 0; i < 15 && !ok; i++ {
			_ = sleepCtx(ctx, 200*time.Millisecond)
			ok = g.dialogOpen(ctx)
		}
		if !ok {
			return "", errors.New("no Save dialog came up (the document may be saved already: use File > Duplicate, then save_file)")
		}
		_ = sleepCtx(ctx, 300*time.Millisecond)
	}
	// The name field has focus when the dialog opens.
	if !g.focusedIsTextField(ctx) {
		return "", errors.New("the Save dialog's name field doesn't have focus; click it, then call save_file again")
	}
	if err := key("cmd+a"); err != nil {
		return "", err
	}
	if err := typ(name); err != nil {
		return "", err
	}
	_ = sleepCtx(ctx, 200*time.Millisecond)
	// Then the folder, through "Go to folder"; the name stays.
	if err := key("cmd+shift+g"); err != nil {
		return "", err
	}
	_ = sleepCtx(ctx, 700*time.Millisecond)
	_ = key("cmd+a")
	if err := typ(dir); err != nil {
		return "", err
	}
	_ = sleepCtx(ctx, 400*time.Millisecond)
	if err := key("return"); err != nil {
		return "", err
	}
	_ = sleepCtx(ctx, 900*time.Millisecond)
	if err := key("return"); err != nil {
		return "", err
	}
	for i := 0; i < 15; i++ {
		_ = sleepCtx(ctx, 200*time.Millisecond)
		if f := savedAs(dir, name); f != "" {
			return fmt.Sprintf("Saved %s in %s.", f, tildePath(dir)), nil
		}
	}
	// Not on disk: cancel whatever is still up (a "replace?" alert included).
	if g.dialogOpen(ctx) {
		_ = key("escape")
		_ = sleepCtx(ctx, 300*time.Millisecond)
		if g.dialogOpen(ctx) {
			_ = key("escape")
		}
		return "", errors.New("the save didn't finish, so the dialog was cancelled and nothing was overwritten. Look at the screen to see why")
	}
	return "", fmt.Errorf("the dialog closed but no %s showed up in %s; look at the screen to check where it went", name, tildePath(dir))
}

// savedAs finds a file in dir called name, with or without an extension.
func savedAs(dir, name string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		n := e.Name()
		if strings.EqualFold(n, name) || strings.EqualFold(strings.TrimSuffix(n, filepath.Ext(n)), name) {
			return n
		}
	}
	return ""
}

// dialogOpen: the front app shows a sheet or dialog.
func (g *pilotAgent) dialogOpen(ctx context.Context) bool {
	raw, err := g.io.Call(ctx, "tree", map[string]any{"maxNodes": 40})
	if err != nil {
		return false
	}
	var t pilotTree
	return json.Unmarshal(raw, &t) == nil && (t.Modal != nil || saveFieldIn(&t))
}

func (g *pilotAgent) focusedIsTextField(ctx context.Context) bool {
	raw, err := g.io.Call(ctx, "focused", nil)
	if err != nil {
		return false
	}
	var f struct {
		Role string `json:"role"`
	}
	return json.Unmarshal(raw, &f) == nil && (f.Role == "text field" || f.Role == "combo box")
}

// renameNoReplace renames atomically and fails if dst exists (RENAME_EXCL),
// so a file that appears between the check and the rename isn't replaced.
func renameNoReplace(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_EXCL)
}

// copyNoReplace copies src to a new file dst, failing if dst exists.
func copyNoReplace(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
