package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const ds4Binary = "ds4-server"

// isDs4Dir reports whether dir holds an executable ds4-server file.
func isDs4Dir(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, ds4Binary))
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// macOS asks the user for permission before an app reads these folders, so
// they are searched last and only when nothing turned up elsewhere.
var protectedDirs = map[string]bool{"Desktop": true, "Documents": true, "Downloads": true}

// Folders under home that never hold a ds4 checkout and are slow or noisy to walk.
var skipDirs = map[string]bool{
	"Library": true, "Applications": true, "Music": true, "Movies": true, "Pictures": true,
	"Public": true, "node_modules": true, "vendor": true, "venv": true, "build": true,
	"dist": true, "target": true, "go": true, "anaconda3": true, "miniconda3": true,
}

// FindDs4 looks for the folder that contains ds4-server. It tries, in order:
// the configured folder, PATH, common checkout locations, then a bounded walk
// of the home folder. It returns "" when nothing is found.
func FindDs4(configured string) string {
	if d := expandHome(configured); isDs4Dir(d) {
		return d
	}
	if p, err := exec.LookPath(ds4Binary); err == nil {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		if d := filepath.Dir(p); isDs4Dir(d) {
			return d
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, rel := range []string{
		"ds4", "research/ds4", "Projects/ds4", "projects/ds4", "src/ds4", "code/ds4", "Code/ds4",
		"dev/ds4", "Developer/ds4", "git/ds4", "github/ds4", "GitHub/ds4", "repos/ds4", "workspace/ds4",
		"ds4/build", "research/ds4/build",
	} {
		if d := filepath.Join(home, rel); isDs4Dir(d) {
			return d
		}
	}
	for _, d := range []string{"/opt/ds4", "/usr/local/ds4", "/opt/homebrew/bin", "/usr/local/bin"} {
		if isDs4Dir(d) {
			return d
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	if d := walkForDs4(home, 4, deadline, false); d != "" {
		return d
	}
	for name := range protectedDirs {
		if d := walkForDs4(filepath.Join(home, name), 3, deadline.Add(3*time.Second), true); d != "" {
			return d
		}
	}
	return ""
}

// walkForDs4 does a breadth-first search under root, at most maxDepth levels
// deep, until the deadline. Hidden folders and skipDirs are ignored. When
// several copies exist it returns the one built most recently.
func walkForDs4(root string, maxDepth int, deadline time.Time, inProtected bool) string {
	type item struct {
		dir   string
		depth int
	}
	queue := []item{{root, 0}}
	best, bestTime := "", time.Time{}
	visited := 0
	for len(queue) > 0 && time.Now().Before(deadline) && visited < 20000 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		entries, err := os.ReadDir(cur.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() {
				if name == ds4Binary && isDs4Dir(cur.dir) {
					if fi, err := os.Stat(filepath.Join(cur.dir, name)); err == nil && fi.ModTime().After(bestTime) {
						best, bestTime = cur.dir, fi.ModTime()
					}
				}
				continue
			}
			if cur.depth+1 > maxDepth || strings.HasPrefix(name, ".") || skipDirs[name] {
				continue
			}
			if cur.depth == 0 && !inProtected && protectedDirs[name] {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			queue = append(queue, item{filepath.Join(cur.dir, name), cur.depth + 1})
		}
	}
	return best
}

// tildePath shows a path under home as ~/..., which is how Settings shows it.
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && (p == home || strings.HasPrefix(p, home+string(os.PathSeparator))) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
