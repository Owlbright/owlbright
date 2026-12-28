package main

// Runs Python or Go snippets from answers inside a macOS sandbox
// (sandbox-exec): no network, no writes outside a scratch folder, and no
// reading the home folder except that scratch folder.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	runTimeout   = 30 * time.Second
	runOutputCap = 200 * 1024
)

type RunResult struct {
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	ExitCode   int      `json:"exitCode"`
	DurationMs int64    `json:"durationMs"`
	TimedOut   bool     `json:"timedOut"`
	Truncated  bool     `json:"truncated"`
	Files      []string `json:"files"` // files the code wrote in its scratch folder
	Folder     string   `json:"folder"`
}

// sandboxExec is the sandbox launcher. Tests replace it.
var sandboxExec = "/usr/bin/sandbox-exec"

// toolRoot returns the install folder of a tool if it lives in the home
// folder (pyenv, a Go SDK in ~/sdk), so the sandbox can still read it.
func toolRoot(bin, home string) string {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		real = bin
	}
	if !within(home, real) {
		return ""
	}
	// .../bin/python3 -> ...
	return filepath.Dir(filepath.Dir(real))
}

// sandboxProfile builds the SBPL rules. Later rules win.
func sandboxProfile(scratch, home string, readable []string) string {
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny network*)\n")
	b.WriteString("(deny file-write*)\n")
	b.WriteString("(allow file-write* (subpath " + q(scratch) + ") (literal \"/dev/null\") (literal \"/dev/tty\") (regex #\"^/dev/fd/\"))\n")
	b.WriteString("(deny file-read* (subpath " + q(home) + "))\n")
	b.WriteString("(allow file-read-metadata (subpath " + q(home) + "))\n")
	b.WriteString("(allow file-read* (subpath " + q(scratch) + "))\n")
	for _, r := range readable {
		b.WriteString("(allow file-read* (subpath " + q(r) + "))\n")
	}
	return b.String()
}

func findPython() string {
	if p, err := exec.LookPath("python3"); err == nil {
		return p
	}
	return firstExisting("/opt/homebrew/bin/python3", "/usr/local/bin/python3", "/usr/bin/python3")
}

func findGo() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return firstExisting("/usr/local/go/bin/go", "/opt/homebrew/bin/go")
}

// RunCode runs a snippet. lang is python or go. The UI asks the user first.
func (a *App) RunCode(lang, code string) (RunResult, error) {
	return runSandboxed(filepath.Join(a.store.Dir(), "sandbox"), lang, code)
}

func runSandboxed(root, lang, code string) (RunResult, error) {
	if _, err := os.Stat(sandboxExec); err != nil {
		return RunResult{}, errors.New("macOS sandbox (sandbox-exec) isn't available, so code won't be run")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return RunResult{}, err
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return RunResult{}, err
	}
	pruneRuns(root, 10)
	scratch, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return RunResult{}, err
	}
	if real, err := filepath.EvalSymlinks(scratch); err == nil {
		scratch = real
	}
	var bin string
	var args []string
	var readable []string
	env := []string{"HOME=" + scratch, "TMPDIR=" + scratch, "LANG=en_US.UTF-8", "PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin"}
	switch lang {
	case "python", "py", "python3":
		bin = findPython()
		if bin == "" {
			return RunResult{}, errors.New("python3 isn't installed")
		}
		if err := os.WriteFile(filepath.Join(scratch, "main.py"), []byte(code), 0o600); err != nil {
			return RunResult{}, err
		}
		args = []string{"-I", "main.py"}
		env = append(env, "PYTHONDONTWRITEBYTECODE=1", "MPLBACKEND=Agg")
	case "go", "golang":
		bin = findGo()
		if bin == "" {
			return RunResult{}, errors.New("Go isn't installed")
		}
		if err := os.WriteFile(filepath.Join(scratch, "main.go"), []byte(code), 0o600); err != nil {
			return RunResult{}, err
		}
		if err := os.WriteFile(filepath.Join(scratch, "go.mod"), []byte("module snippet\n\ngo 1.21\n"), 0o600); err != nil {
			return RunResult{}, err
		}
		args = []string{"run", "main.go"}
		cache := filepath.Join(root, "gocache") // shared so repeat runs are fast
		_ = os.MkdirAll(cache, 0o700)
		if real, err := filepath.EvalSymlinks(cache); err == nil {
			cache = real
		}
		readable = append(readable, cache)
		env = append(env, "GOCACHE="+cache, "GOPATH="+filepath.Join(scratch, "gopath"), "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=mod")
		if gr, err := exec.Command(bin, "env", "GOROOT").Output(); err == nil {
			if r := strings.TrimSpace(string(gr)); within(home, r) {
				readable = append(readable, r)
			}
		}
	default:
		return RunResult{}, fmt.Errorf("can't run %s code", lang)
	}
	if r := toolRoot(bin, home); r != "" {
		readable = append(readable, r)
	}
	profile := sandboxProfile(scratch, home, readable)
	// The Go cache must be writable too.
	for _, r := range readable {
		if strings.HasSuffix(r, "gocache") {
			profile += fmt.Sprintf("(allow file-write* (subpath %q))\n", r)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sandboxExec, append([]string{"-p", profile, bin}, args...)...)
	cmd.Dir = scratch
	cmd.Env = env
	var stdout, stderr capBuffer
	stdout.max, stderr.max = runOutputCap, runOutputCap
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err = cmd.Run()
	res := RunResult{Stdout: stdout.String(), Stderr: stderr.String(), DurationMs: time.Since(start).Milliseconds(),
		Truncated: stdout.cut || stderr.cut, Folder: scratch, Files: []string{}}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = -1
	} else if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		res.ExitCode = ee.ExitCode()
	} else if err != nil {
		return res, err
	}
	entries, _ := os.ReadDir(scratch)
	for _, e := range entries {
		if n := e.Name(); n != "main.py" && n != "main.go" && n != "go.mod" && n != "gopath" && !strings.HasPrefix(n, ".") {
			res.Files = append(res.Files, n)
		}
	}
	return res, nil
}

// pruneRuns keeps only the newest n run folders.
func pruneRuns(root string, n int) {
	dirs, _ := filepath.Glob(filepath.Join(root, "run-*"))
	if len(dirs) <= n {
		return
	}
	sort.Slice(dirs, func(i, j int) bool {
		fi, _ := os.Stat(dirs[i])
		fj, _ := os.Stat(dirs[j])
		if fi == nil || fj == nil {
			return dirs[i] < dirs[j]
		}
		return fi.ModTime().Before(fj.ModTime())
	})
	for _, d := range dirs[:len(dirs)-n] {
		_ = os.RemoveAll(d)
	}
}

type capBuffer struct {
	bytes.Buffer
	max int
	cut bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room < len(p) {
		if room > 0 {
			c.Buffer.Write(p[:room])
		}
		c.cut = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}
