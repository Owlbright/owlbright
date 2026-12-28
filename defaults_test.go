package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuiltinMCPOnNewAndUpgrade(t *testing.T) {
	st := normalizeSettings(DefaultSettings())
	if len(st.MCPServers) != 2 || st.MCPServers[0].ID != builtinSearchID || st.MCPServers[1].ID != builtinFetchID {
		t.Fatalf("new install should have the two built-ins, got %+v", st.MCPServers)
	}

	// Someone who added the same servers by hand before gets no duplicates.
	old := DefaultSettings()
	old.Version = 2
	old.AutoTitle = false
	old.MCPServers = []MCPServer{
		{ID: "mcp-a", Name: "ddg-search", Enabled: true, Transport: "stdio", Command: "/opt/homebrew/bin/uvx", Args: []string{"duckduckgo-mcp-server"}},
		{ID: "mcp-b", Name: "fetch", Enabled: true, Transport: "stdio", Command: "/opt/homebrew/bin/uvx", Args: []string{"--python", "3.12", "mcp-server-fetch"}},
	}
	up := normalizeSettings(old)
	if len(up.MCPServers) != 2 {
		t.Fatalf("expected no duplicates, got %d servers", len(up.MCPServers))
	}
	if up.AutoTitle {
		t.Fatal("upgrading from v2 must not turn auto titles back on")
	}

	// Someone with other servers gets both added once.
	old.MCPServers = []MCPServer{{ID: "mcp-c", Name: "fs", Transport: "stdio", Command: "npx", Args: []string{"x"}}}
	up = normalizeSettings(old)
	want := 3
	if !ddgEdition {
		want = 2 // the release build has no DuckDuckGo server
	}
	if len(up.MCPServers) != want {
		t.Fatalf("expected %d servers, got %d", want, len(up.MCPServers))
	}

	// Removing a built-in after the upgrade sticks.
	up.MCPServers = up.MCPServers[:1]
	again := normalizeSettings(up)
	if len(again.MCPServers) != 1 {
		t.Fatalf("a removed built-in came back: %+v", again.MCPServers)
	}
}

func TestEncryptionOnByDefault(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir, &memKeys{})
	if _, err := s.SaveSettings(DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableByDefault(); err != nil {
		t.Fatal(err)
	}
	if !s.Encrypted() {
		t.Fatal("encryption should be on by default")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if !isEncrypted(raw) {
		t.Fatal("existing settings should have been encrypted")
	}

	// A user who turned it off keeps it off.
	if err := s.SetEncryption(false); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableByDefault(); err != nil {
		t.Fatal(err)
	}
	if s.Encrypted() {
		t.Fatal("turning encryption off must be respected")
	}
}

func TestResolveCommandFindsExtraDirs(t *testing.T) {
	if p, err := resolveCommand("sh"); err != nil || p == "" {
		t.Fatalf("sh should resolve: %v", err)
	}
	if _, err := resolveCommand("definitely-not-a-real-command-xyz"); err == nil {
		t.Fatal("expected not found")
	}
	if err := notFoundError("uvx"); err == nil || err.Error()[:17] != "uv isn't installe" {
		t.Fatalf("unexpected uvx message: %v", err)
	}
}

func TestThemeDefaultsToDark(t *testing.T) {
	if st := normalizeSettings(DefaultSettings()); st.Theme != "dark" {
		t.Fatalf("new install theme = %q, want dark", st.Theme)
	}
	old := DefaultSettings()
	old.Version, old.Theme = 6, ""
	if st := normalizeSettings(old); st.Theme != "dark" || st.Version != settingsVersion {
		t.Fatalf("upgrade from v6: theme %q version %d", st.Theme, st.Version)
	}
	for _, keep := range []string{"light", "auto", "dark"} {
		s := DefaultSettings()
		s.Theme = keep
		if got := normalizeSettings(s).Theme; got != keep {
			t.Fatalf("user choice %q changed to %q", keep, got)
		}
	}
	bad := DefaultSettings()
	bad.Theme = "neon"
	if got := normalizeSettings(bad).Theme; got != "dark" {
		t.Fatalf("unknown theme should fall back to dark, got %q", got)
	}
}
