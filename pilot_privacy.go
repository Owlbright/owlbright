package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Privacy settings for Pilot.
//
// HiddenApps are left out of screenshots and text recognition, their
// elements are never read, and Pilot doesn't act in them. Private mode
// (PrivateApp) is the reverse: Pilot sees and works only in that one app,
// and everything else is masked out of the screen.

// appInList reports whether an app, by name or bundle ID, is in a list of
// names and bundle IDs (case and ".app" ignored).
func appInList(list []string, app, bundle string) bool {
	app = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(app)), ".app")
	bundle = strings.ToLower(strings.TrimSpace(bundle))
	for _, n := range list {
		n = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(n)), ".app")
		if n == "" {
			continue
		}
		if (bundle != "" && n == bundle) || (app != "" && n == app) {
			return true
		}
	}
	return false
}

// hiddenApp reports whether Pilot must stay out of an app: it is on the
// hidden list, or private mode is on for another app.
func (g *pilotAgent) hiddenApp(app, bundle string) bool {
	if app == "" && bundle == "" {
		return false
	}
	if appInList(g.cfg.HiddenApps, app, bundle) {
		return true
	}
	if p := strings.TrimSpace(g.cfg.PrivateApp); p != "" {
		return !appInList([]string{p}, app, bundle) && !sameAppName(app, p)
	}
	return false
}

// privacyArgs go with every tree, screenshot and text recognition request,
// so the helper itself leaves hidden apps out.
func (g *pilotAgent) privacyArgs(args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if len(g.cfg.HiddenApps) > 0 {
		args["hideApps"] = g.cfg.HiddenApps
	}
	if p := strings.TrimSpace(g.cfg.PrivateApp); p != "" {
		args["onlyApp"] = p
	}
	return args
}

func (g *pilotAgent) privacyOn() bool {
	return len(g.cfg.HiddenApps) > 0 || strings.TrimSpace(g.cfg.PrivateApp) != ""
}

// hiddenNote replaces the element list when the app in front is hidden.
func (g *pilotAgent) hiddenNote(t *pilotTree) string {
	var b strings.Builder
	fmt.Fprintf(&b, "App in front: %s\n", orDash(t.App))
	if p := strings.TrimSpace(g.cfg.PrivateApp); p != "" {
		fmt.Fprintf(&b, "Private mode is on: you can only see and work in %s. Nothing in this app is read and you can't act in it. Open %s with open_app, or call done and say why.\n", p, p)
	} else {
		b.WriteString("The user hid this app from Pilot in their privacy settings: nothing in it is read and you can't act in it. Work in another app, or call done and say why.\n")
	}
	b.WriteString("Elements:\n(hidden)\n")
	return b.String()
}

// appTools are tools that work in one particular app whatever is in front.
var appTools = map[string][2]string{
	"mail_draft":   {"Mail", "com.apple.mail"},
	"new_note":     {"Notes", "com.apple.Notes"},
	"append_note":  {"Notes", "com.apple.Notes"},
	"add_reminder": {"Reminders", "com.apple.reminders"},
	"add_event":    {"Calendar", "com.apple.iCal"},
}

// fileTools work on files directly, outside any app's window.
var fileTools = map[string]bool{"open_folder": true, "open_file": true, "list_folder": true, "rename_file": true,
	"duplicate_file": true, "new_folder": true, "move_files": true}

// privacyRefusal says why an action isn't allowed under the privacy
// settings, or "" when it is.
func (g *pilotAgent) privacyRefusal(ctx context.Context, name string, a pilotArgs) string {
	if !g.privacyOn() {
		return ""
	}
	private := strings.TrimSpace(g.cfg.PrivateApp)
	switch name {
	case "look", "wait", "ask_user", "done", "point":
		return ""
	case "open_app":
		if g.hiddenApp(a.Name, "") {
			if private != "" {
				return fmt.Sprintf("Private mode is on: Pilot only works in %s, so it won't open %s.", private, a.Name)
			}
			return fmt.Sprintf("%s is hidden from Pilot in the privacy settings, so Pilot won't open it.", a.Name)
		}
		return ""
	case "open_url":
		if private != "" && (a.App == "" || g.hiddenApp(a.App, "")) {
			return fmt.Sprintf("Private mode is on: open web pages only in %s (open_url with app %q).", private, private)
		}
		if a.App != "" && g.hiddenApp(a.App, "") {
			return fmt.Sprintf("%s is hidden from Pilot in the privacy settings.", a.App)
		}
		return ""
	}
	if app, ok := appTools[name]; ok {
		if g.hiddenApp(app[0], app[1]) {
			return fmt.Sprintf("%s is outside what Pilot may use under the privacy settings.", app[0])
		}
		return ""
	}
	if fileTools[name] {
		if private != "" && !sameAppName("Finder", private) {
			return fmt.Sprintf("Private mode is on: Pilot only works in %s, not with files elsewhere.", private)
		}
		return ""
	}
	// Everything else acts on the app in front.
	if g.tree == nil {
		if private != "" {
			return "Private mode is on and Pilot couldn't tell which app is in front. Look again first."
		}
		return ""
	}
	if g.tree.Hidden || g.hiddenApp(g.tree.App, g.tree.BundleID) {
		if private != "" {
			return fmt.Sprintf("Private mode is on: Pilot only works in %s, and %s is in front. Open %s first.", private, orDash(g.tree.App), private)
		}
		return fmt.Sprintf("%s is hidden from Pilot in the privacy settings, so Pilot can't act in it.", orDash(g.tree.App))
	}
	// A click by position could land on a hidden app's window that sits
	// beside or under the app in front.
	if x, y, ok := g.privacyPoint(name, a); ok {
		if app, bundle := g.ownerAt(ctx, x, y); g.hiddenApp(app, bundle) {
			return fmt.Sprintf("That point is on %s, which Pilot can't use under the privacy settings.", orDash(app))
		}
	}
	return ""
}

// privacyPoint is the screen point a positional action lands on.
func (g *pilotAgent) privacyPoint(name string, a pilotArgs) (float64, float64, bool) {
	switch name {
	case "click_at", "hover":
		return g.toScreen(a.X, a.Y)
	case "drag":
		if a.ToID == nil {
			return g.toScreen(a.X2, a.Y2)
		}
	}
	return 0, 0, false
}

// ownerAt asks the helper which app owns the window under a point.
func (g *pilotAgent) ownerAt(ctx context.Context, x, y float64) (string, string) {
	raw, err := g.io.Call(ctx, "ownerAt", map[string]any{"x": x, "y": y})
	if err != nil {
		return "", ""
	}
	var v struct {
		App      string `json:"app"`
		BundleID string `json:"bundleId"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.App, v.BundleID
}
