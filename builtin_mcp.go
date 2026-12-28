package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Built-in MCP servers that ship with the app: web search and page fetching,
// so local models can look things up. Both run through uvx (from uv), which
// downloads and caches the Python packages on first use.
const (
	builtinSearchID = "builtin-web-search"
	builtinFetchID  = "builtin-fetch"
)

func builtinMCPServers() []MCPServer {
	return []MCPServer{
		{
			ID: builtinSearchID, Name: "Web search", Enabled: true, Transport: "stdio",
			Command: "uvx", Args: []string{"duckduckgo-mcp-server"},
			Env: map[string]string{}, Headers: map[string]string{},
			AllowedTools: []string{}, DisabledTools: []string{},
		},
		{
			// Pinned to Python 3.12 so uv uses a prebuilt cryptography wheel
			// instead of compiling it with Rust on first run.
			ID: builtinFetchID, Name: "Fetch web pages", Enabled: true, Transport: "stdio",
			Command: "uvx", Args: []string{"--python", "3.12", "mcp-server-fetch"},
			Env: map[string]string{}, Headers: map[string]string{},
			AllowedTools: []string{}, DisabledTools: []string{},
		},
	}
}

// addMissingBuiltins adds each built-in server unless the list already has it,
// by ID or by the same package (for people who added it by hand before).
func addMissingBuiltins(list []MCPServer) []MCPServer {
	if !ddgEdition {
		// The release build doesn't offer DuckDuckGo search (see
		// edition_release.go) and drops the built-in entry if present.
		kept := list[:0]
		for _, s := range list {
			if s.ID != builtinSearchID {
				kept = append(kept, s)
			}
		}
		list = kept
	}
	for _, b := range builtinMCPServers() {
		if b.ID == builtinSearchID && !ddgEdition {
			continue
		}
		pkg := b.Args[len(b.Args)-1]
		have := false
		for _, s := range list {
			if s.ID == b.ID || strings.Contains(strings.Join(s.Args, " ")+" "+s.Command, pkg) {
				have = true
				break
			}
		}
		if !have {
			list = append(list, b)
		}
	}
	return list
}

// Apps opened from Finder get a short PATH (/usr/bin:/bin:/usr/sbin:/sbin),
// so tools installed by Homebrew, uv, cargo, npm and friends aren't found.
// These folders are searched too, and added to the PATH of servers we start.
func extraBinDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{
		"/opt/homebrew/bin",
		"/usr/local/bin",
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".volta", "bin"),
		"/opt/homebrew/sbin",
	}
}

// resolveCommand turns a bare command like "uvx" into a full path, looking in
// PATH and then in the usual install folders.
func resolveCommand(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if strings.Contains(cmd, "/") {
		return expandHome(cmd), nil
	}
	if p, err := exec.LookPath(cmd); err == nil {
		return p, nil
	}
	for _, d := range extraBinDirs() {
		p := filepath.Join(d, cmd)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// pathWithExtras returns a PATH value that also includes extraBinDirs.
func pathWithExtras() string {
	parts := filepath.SplitList(os.Getenv("PATH"))
	seen := map[string]bool{}
	for _, p := range parts {
		seen[p] = true
	}
	for _, d := range extraBinDirs() {
		if !seen[d] {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

func notFoundError(cmd string) error {
	if cmd == "uvx" || cmd == "uv" {
		return errors.New("uv isn't installed. The built-in web tools need it. Click Install uv, or run: brew install uv")
	}
	return fmt.Errorf("%q was not found. Install it, or use its full path", cmd)
}

// HasUV reports whether uvx can be found.
func (a *App) HasUV() bool {
	_, err := resolveCommand("uvx")
	return err == nil
}

// InstallUV installs uv with its official installer into ~/.local/bin, without
// editing shell profiles, then reconnects the servers that use it.
func (a *App) InstallUV() (string, error) {
	if a.HasUV() {
		go a.reconnectUVServers()
		return "uv is already installed.", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if brew, err := resolveCommand("brew"); err == nil && strings.HasPrefix(brew, "/opt/homebrew/") {
		cmd = exec.CommandContext(ctx, brew, "install", "uv")
		cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1", "PATH="+pathWithExtras())
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", "curl -LsSf https://astral.sh/uv/install.sh | sh")
		cmd.Env = append(os.Environ(), "UV_NO_MODIFY_PATH=1", "PATH="+pathWithExtras())
	}
	out, err := cmd.CombinedOutput()
	tail := strings.TrimSpace(string(out))
	if len(tail) > 2000 {
		tail = "…" + tail[len(tail)-2000:]
	}
	if err != nil {
		return tail, fmt.Errorf("installing uv failed: %v", err)
	}
	if !a.HasUV() {
		return tail, errors.New("the installer finished but uvx still can't be found")
	}
	go a.reconnectUVServers()
	return tail, nil
}

func (a *App) reconnectUVServers() {
	a.settingsMu.Lock()
	servers := append([]MCPServer{}, a.settings.MCPServers...)
	a.settingsMu.Unlock()
	for _, s := range servers {
		if s.Enabled && s.Transport == "stdio" && (s.Command == "uvx" || strings.HasSuffix(s.Command, "/uvx")) {
			_ = a.mcp.Reconnect(s.ID)
		}
	}
}
