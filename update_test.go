package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v0.2.0", "0.1.0", true},
		{"0.1.0", "0.1.0", false},
		{"v0.1.0", "0.2.0", false},
		{"v1.0.0", "0.9.9", true},
		{"v0.10.0", "0.9.0", true},
		{"v0.2.0", "0.2.0-test", true},
		{"v0.2.0-test", "0.2.0", false},
		{"v0.2.1", "0.2", true},
		{"garbage", "0.1.0", false},
		{"v0.2.0", "dev", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.latest, c.current); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestCheckUpdate(t *testing.T) {
	appVersion = "0.1.0"
	defer func() { appVersion = "" }()
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"tag_name":"v0.3.0","html_url":"https://example.test/r"}`))
	}))
	defer srv.Close()
	// Installed from the DMG: a download link, no brew command.
	dir := t.TempDir()
	old := brewCaskrooms
	defer func() { brewCaskrooms = old }()
	brewCaskrooms = []string{dir + "/none"}
	info := checkUpdate(context.Background(), srv.URL)
	if !info.Available || info.Latest != "0.3.0" || info.Error != "" || info.Command != "" || info.Download != downloadURL {
		t.Fatalf("unexpected %+v", info)
	}
	// Installed with Homebrew: the brew command.
	brewCaskrooms = []string{dir}
	if info = checkUpdate(context.Background(), srv.URL); info.Command != updateCommand || info.Download != "" {
		t.Fatalf("brew install: %+v", info)
	}
	if ua != "Owlbright/0.1.0" {
		t.Fatalf("User-Agent %q", ua)
	}

	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	if info := checkUpdate(context.Background(), missing.URL); info.Available || !strings.Contains(info.Error, "no release") {
		t.Fatalf("404: %+v", info)
	}
}

func TestUpdateDue(t *testing.T) {
	dir := t.TempDir()
	a := &App{store: &Store{dir: dir}}
	if !a.updateDue(time.Now()) {
		t.Fatal("first check should be due")
	}
	a.noteUpdateChecked()
	if a.updateDue(time.Now()) {
		t.Fatal("not due right after a check")
	}
	if !a.updateDue(time.Now().Add(25 * time.Hour)) {
		t.Fatal("due after a day")
	}
}

func TestOpenUpdatePageOnlyOwlbright(t *testing.T) {
	a := &App{}
	for _, u := range []string{"https://evil.example/x", "file:///etc/passwd", "https://github.com/other/repo", "https://owlbright.io.evil.example/"} {
		if err := a.OpenUpdatePage(u); err == nil {
			t.Fatalf("opened %q", u)
		}
	}
}
