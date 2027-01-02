package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// appVersion can be set at build time with
// -ldflags "-X main.appVersion=1.2.3". When it isn't, the version comes from
// the app bundle's Info.plist, which Wails fills from wails.json.
var appVersion = ""

const (
	releasesURL   = "https://api.github.com/repos/Owlbright/owlbright/releases/latest"
	updateCommand = "brew upgrade --cask owlbright"
	// downloadURL always serves the newest DMG: every release names its DMG
	// the same, and GitHub redirects "latest/download" to it.
	downloadURL    = "https://github.com/Owlbright/owlbright/releases/latest/download/Owlbright.dmg"
	updateInterval = 24 * time.Hour
)

// UpdateInfo is the result of an update check, shown by the UI.
type UpdateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	URL       string `json:"url"`
	Command   string `json:"command"` // empty when the app wasn't installed with Homebrew
	Download  string `json:"download,omitempty"`
	Error     string `json:"error,omitempty"`
}

var plistVersionRe = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]*)</string>`)

// currentVersion is the running app's version, or "dev" when it can't tell.
func currentVersion() string {
	if appVersion != "" {
		return appVersion
	}
	exe, err := os.Executable()
	if err != nil {
		return "dev"
	}
	// .../Owlbright.app/Contents/MacOS/Owlbright -> .../Contents/Info.plist
	b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), "Info.plist"))
	if err != nil {
		return "dev"
	}
	if m := plistVersionRe.FindSubmatch(b); m != nil && strings.TrimSpace(string(m[1])) != "" {
		return strings.TrimSpace(string(m[1]))
	}
	return "dev"
}

// AppVersion returns the running version for the About and Settings screens.
func (a *App) AppVersion() string { return currentVersion() }

// parseVersion reads "v1.2.3" or "1.2.3-beta" into numbers and a pre-release
// tag. ok is false for anything that isn't a version.
func parseVersion(s string) (nums [3]int, pre string, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		if s[i] == '-' {
			pre = s[i+1:]
			if j := strings.IndexByte(pre, '+'); j >= 0 {
				pre = pre[:j]
			}
		}
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return nums, "", false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nums, "", false
		}
		nums[i] = n
	}
	return nums, pre, true
}

// newerVersion reports whether latest is a later version than current. A
// version with a pre-release tag (1.2.0-test) comes before the same version
// without one. Anything unreadable never counts as newer.
func newerVersion(latest, current string) bool {
	l, lp, ok1 := parseVersion(latest)
	c, cp, ok2 := parseVersion(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	switch {
	case lp == cp:
		return false
	case lp == "":
		return true // 1.2.0 is after 1.2.0-test
	case cp == "":
		return false
	default:
		return lp > cp
	}
}

// fetchLatestRelease asks GitHub for the newest published release. It sends
// nothing about the user: only a User-Agent with the app version.
func fetchLatestRelease(ctx context.Context, url, current string) (tag, page string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Owlbright/"+current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", "", errors.New("no release has been published yet")
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var r struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return "", "", err
	}
	return r.TagName, r.HTMLURL, nil
}

func checkUpdate(ctx context.Context, url string) UpdateInfo {
	cur := currentVersion()
	info := UpdateInfo{Current: cur}
	if installedWithBrew() {
		info.Command = updateCommand
	} else {
		info.Download = downloadURL
	}
	tag, page, err := fetchLatestRelease(ctx, url, cur)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Latest = strings.TrimPrefix(tag, "v")
	info.URL = page
	info.Available = newerVersion(tag, cur)
	return info
}

// CheckForUpdate checks GitHub for a newer release now (the "Check now"
// button). It works even when automatic checks are off.
func (a *App) CheckForUpdate() UpdateInfo {
	info := checkUpdate(context.Background(), releasesURL)
	if info.Error == "" {
		a.noteUpdateChecked()
	}
	if info.Available {
		a.emit("update:available", info)
	}
	return info
}

func (a *App) updateStampPath() string {
	if a.store == nil {
		return ""
	}
	return filepath.Join(a.store.Dir(), "update-check")
}

func (a *App) noteUpdateChecked() {
	if p := a.updateStampPath(); p != "" {
		_ = os.WriteFile(p, []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
	}
}

// updateDue is true when the last check was more than a day ago.
func (a *App) updateDue(now time.Time) bool {
	p := a.updateStampPath()
	if p == "" {
		return false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return true
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return err != nil || now.Sub(t) >= updateInterval
}

// autoUpdateCheck runs once at startup: at most one check a day, never for
// development builds, and never when the user turned checks off.
func (a *App) autoUpdateCheck(ctx context.Context) {
	if a.GetSettings().NoUpdateCheck || currentVersion() == "dev" || !a.updateDue(time.Now()) {
		return
	}
	// Let startup finish first.
	select {
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
	}
	info := checkUpdate(ctx, releasesURL)
	if info.Error != "" {
		return
	}
	a.noteUpdateChecked()
	if info.Available {
		a.emit("update:available", info)
	}
}

// brewCaskrooms are where Homebrew keeps installed casks (Apple silicon, Intel).
var brewCaskrooms = []string{"/opt/homebrew/Caskroom/owlbright", "/usr/local/Caskroom/owlbright"}

// installedWithBrew tells whether Homebrew manages this copy, so the update
// notice can say "brew upgrade" instead of pointing at the DMG.
func installedWithBrew() bool {
	for _, d := range brewCaskrooms {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// OpenUpdatePage opens a release or download link in the browser. Only
// Owlbright's own pages are accepted.
func (a *App) OpenUpdatePage(u string) error {
	if !strings.HasPrefix(u, "https://github.com/Owlbright/owlbright/") && !strings.HasPrefix(u, "https://owlbright.io/") {
		return fmt.Errorf("not an Owlbright page")
	}
	return exec.Command("open", u).Run()
}
