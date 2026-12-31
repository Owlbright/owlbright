package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Acting on a screen that is still the one the model saw.
//
//   - After each action Pilot waits until the screen stops changing (up to
//     0.9 s, 2.4 s when an app or page opens) instead of a fixed pause, and
//     learns whether the action changed anything.
//   - An action that changed nothing ends the turn: the rest of the turn was
//     planned on the idea that it worked. Repeating it on the same screen is
//     refused, with the likely reason.
//   - An action that changed much of the screen (a new page, a dialog, a
//     menu) also ends the turn: the next calls were planned on the old screen.
//   - Before a click at a point, the helper compares the area around the
//     point with the screenshot the model saw; if it changed, the click waits
//     for a new look.
//   - A click is refused when another app's window covers the spot.
//
// The helper does the pixel work on small grey thumbnails ("settle.mark",
// "settle", "patch"). With an older helper the answers lack "ok" and Pilot
// falls back to the fixed pause.

// settleResult is what the helper saw after an action.
type settleResult struct {
	OK      bool `json:"ok"`
	Changed int  `json:"changed"` // thumbnail cells that differ from before the action
	Total   int  `json:"total"`
	// Fine counts full-size pixels that changed (nil from an older helper,
	// -1 when it couldn't tell). The cells alone missed small changes: a
	// focus ring, a few letters, a tab title.
	Fine *int `json:"fine"`
	Ms   int  `json:"ms"`
}

// bigChange: at least this share of the screen changed.
const bigChangeShare = 0.15

// slowTools open something new, so the screen may take longer to settle.
var slowTools = map[string]bool{"open_app": true, "open_url": true, "open_folder": true, "open_file": true, "save_file": true}

// effectTools are the actions whose effect should show on screen. Others
// (file tools, copy, hover) may rightly change nothing visible.
var effectTools = map[string]bool{"click": true, "click_at": true, "press_key": true, "type_text": true, "scroll": true, "paste_text": true, "paste_table": true, "draw": true}

// quietKeys change nothing visible on purpose.
var quietKeys = map[string]bool{"cmd+c": true, "command+c": true}

type deadAction struct {
	reason string
	screen string
}

// markScreen asks the helper to remember how the screen looks before an action.
func (g *pilotAgent) markScreen(ctx context.Context) bool {
	raw, err := g.io.Call(ctx, "settle.mark", g.privacyArgs(map[string]any{}))
	if err != nil {
		return false
	}
	var v struct {
		OK bool `json:"ok"`
	}
	return json.Unmarshal(raw, &v) == nil && v.OK
}

// settleAfter waits for the screen to stop changing after an action.
func (g *pilotAgent) settleAfter(ctx context.Context, name string) (settleResult, bool) {
	maxMs := 900
	if slowTools[name] {
		maxMs = 2400
	}
	raw, err := g.io.Call(ctx, "settle", g.privacyArgs(map[string]any{"quietMs": 200, "maxMs": maxMs}))
	var r settleResult
	if err != nil || json.Unmarshal(raw, &r) != nil || !r.OK || r.Total == 0 {
		return r, false
	}
	return r, true
}

// fineNoise is how many full-size pixels may change with nothing done: a
// blinking text cursor is a few pixels.
const fineNoise = 6

// smallChange is true when the full-size picture saw a change the cells
// averaged away.
func (r settleResult) smallChange() bool {
	return r.Fine != nil && (*r.Fine > fineNoise || *r.Fine < 0)
}

// noEffectReason says why an action that changed nothing probably failed.
func noEffectReason(name string, a pilotArgs) string {
	switch name {
	case "click", "click_at":
		return "the click hit nothing that reacts: the target may be disabled, covered, or not where you think"
	case "press_key":
		return "the keys did nothing: the app in front may have no window open, or the focus is somewhere that ignores them. Click into the right place first"
	case "type_text", "paste_text", "paste_table":
		return "the text didn't appear: the keyboard focus is probably not in a text field. Click the field first"
	case "scroll":
		return "nothing moved: it may already be at the end, or the pointer isn't over the part that scrolls"
	case "draw":
		return "nothing was drawn: the pointer may not be over the canvas, or a drawing tool isn't selected"
	}
	return "nothing on screen changed"
}

// afterAction waits for the screen to settle and reports what the action
// did. It returns a note for the model and why the rest of the turn should
// be skipped ("" to keep going).
func (g *pilotAgent) afterAction(ctx context.Context, name string, a pilotArgs, sig string, marked bool) (note, halt string) {
	if !marked {
		_ = sleepCtx(ctx, g.settle)
		return "", ""
	}
	r, ok := g.settleAfter(ctx, name)
	if !ok {
		_ = sleepCtx(ctx, g.settle)
		return "", ""
	}
	if r.Changed == 0 && !r.smallChange() && effectTools[name] && !(name == "press_key" && quietKeys[strings.ToLower(string(a.Keys))]) {
		reason := noEffectReason(name, a)
		// The second time the same action does nothing on the same screen,
		// it is refused from then on: once can be a slow app.
		if g.missed == nil {
			g.missed, g.dead = map[string]string{}, map[string]deadAction{}
		}
		if g.missed[sig] == g.screenSig {
			g.dead[sig] = deadAction{reason: reason, screen: g.screenSig}
		}
		g.missed[sig] = g.screenSig
		g.wantShot = g.cfg.Screenshots != "never"
		return " Nothing on the screen changed after this: " + reason + ".", "the previous action had no visible effect, so look again before going on."
	}
	if float64(r.Changed) >= bigChangeShare*float64(r.Total) {
		return "", "the screen changed a lot after the previous action (a new page, window, dialog or menu), and the rest of this turn was planned for the old screen. Look at the new one first."
	}
	return "", ""
}

// deadRefusal refuses an action that already did nothing on this same screen.
func (g *pilotAgent) deadRefusal(sig string) string {
	d, ok := g.dead[sig]
	if !ok || d.screen != g.screenSig {
		return ""
	}
	g.wantShot = g.cfg.Screenshots != "never"
	return "Not done: you already tried exactly this on this same screen and nothing changed (" + d.reason + "). Do something different."
}

// pointOf gives the screen point a positional action aims at.
func (g *pilotAgent) gridPointOf(name string, a pilotArgs) (float64, float64, bool) {
	switch name {
	case "click_at":
		return g.toScreen(a.X, a.Y)
	case "hover":
		if a.ID == nil {
			return g.toScreen(a.X, a.Y)
		}
	case "drag":
		if a.FromID == nil {
			return g.toScreen(a.X1, a.Y1)
		}
	case "draw":
		if len(a.Points) > 0 && len(a.Points[0]) == 2 {
			return g.toScreen(a.Points[0][0], a.Points[0][1])
		}
	}
	return 0, 0, false
}

// patchRefusal refuses a click at a point when the screen around the point
// no longer looks like the screenshot the model chose it on.
func (g *pilotAgent) patchRefusal(ctx context.Context, name string, a pilotArgs) string {
	if g.shot == nil || g.mode == modeDryRun || g.show {
		return ""
	}
	x, y, ok := g.gridPointOf(name, a)
	if !ok {
		return ""
	}
	raw, err := g.io.Call(ctx, "patch", g.privacyArgs(map[string]any{"x": x, "y": y}))
	if err != nil {
		return ""
	}
	var v struct {
		OK   bool `json:"ok"`
		Same bool `json:"same"`
	}
	if json.Unmarshal(raw, &v) != nil || !v.OK || v.Same {
		return ""
	}
	g.wantShot = g.cfg.Screenshots != "never"
	return "Not done: the screen around that point changed since your screenshot, so the point may now be on something else. Look again and choose the point on the new screenshot."
}

// coveredRefusal refuses a click when another app's window sits over the
// spot. It first brings the app in front forward again, since a floating
// window often goes back behind it.
func (g *pilotAgent) coveredRefusal(ctx context.Context, name string, a pilotArgs) string {
	if g.mode == modeDryRun || g.show || g.tree == nil || g.tree.App == "" {
		return ""
	}
	var x, y float64
	var ok bool
	if name == "click" && a.ID != nil {
		x, y, ok = g.targetPoint(name, a)
	} else if name == "click_at" {
		x, y, ok = g.toScreen(a.X, a.Y)
	}
	if !ok {
		return ""
	}
	covered := func() string {
		app, bundle := g.ownerAt(ctx, x, y)
		if app == "" || sameApp(app, bundle, g.tree.App, g.tree.BundleID) || overlayOwner(app, bundle) {
			return ""
		}
		return app
	}
	other := covered()
	if other == "" {
		return ""
	}
	_, _ = g.io.Call(ctx, "activate", map[string]any{"name": g.tree.App})
	_ = sleepCtx(ctx, 300*time.Millisecond)
	if other = covered(); other == "" {
		return ""
	}
	g.wantShot = g.cfg.Screenshots != "never"
	return fmt.Sprintf("Not done: a window of %s covers that spot, so the click would land in %s instead of %s. Close or move that window first (or use ask_user), or work in %s.", other, other, g.tree.App, other)
}

func sameApp(app, bundle, frontApp, frontBundle string) bool {
	if bundle != "" && frontBundle != "" {
		return bundle == frontBundle || strings.HasPrefix(bundle, frontBundle+".") || strings.HasPrefix(frontBundle, bundle+".")
	}
	return strings.EqualFold(app, frontApp)
}

// overlayOwner: system pieces that float but don't take clicks meant for
// the app (the Dock is not one of them: a click there opens apps).
func overlayOwner(app, bundle string) bool {
	switch bundle {
	case "com.apple.WindowManager", "com.apple.screencaptureui":
		return true
	}
	return app == "Window Server"
}

// zoomRefine runs the click finder again on a close-up around a first
// guess, so a small target isn't missed. It returns the refined point on the
// screenshot's 0 to 1000 grid, or ok false to keep the first guess.
func (g *pilotAgent) zoomRefine(ctx context.Context, desc string, gx, gy float64) (float64, float64, bool) {
	if g.ground == nil || g.shot == nil || desc == "" {
		return 0, 0, false
	}
	sx, sy, ok := g.toScreen(gx, gy)
	if !ok {
		return 0, 0, false
	}
	const w, h = 360.0, 270.0
	args := g.privacyArgs(map[string]any{"rect": []float64{sx - w/2, sy - h/2, w, h}, "scale": 2.0})
	raw, err := g.io.Call(ctx, "shotRegion", args)
	if err != nil {
		return 0, 0, false
	}
	var c struct {
		Path   string    `json:"path"`
		Width  int       `json:"width"`
		Height int       `json:"height"`
		Rect   []float64 `json:"rect"` // the area captured, in screen points
	}
	if json.Unmarshal(raw, &c) != nil || c.Path == "" || len(c.Rect) != 4 || c.Rect[2] <= 0 {
		return 0, 0, false
	}
	img, err := os.ReadFile(c.Path)
	_ = os.Remove(c.Path)
	if err != nil {
		return 0, 0, false
	}
	out, err := g.ground(ctx, img, c.Width, c.Height, desc)
	if err != nil {
		return 0, 0, false
	}
	cx, cy, ok := parseGroundPoint(out, c.Width, c.Height)
	if !ok {
		return 0, 0, false
	}
	px := c.Rect[0] + cx/1000*c.Rect[2]
	py := c.Rect[1] + cy/1000*c.Rect[3]
	return g.fromScreen(px, py)
}

// fromScreen turns a screen point into the screenshot's 0 to 1000 grid.
func (g *pilotAgent) fromScreen(x, y float64) (float64, float64, bool) {
	s := g.shot
	if s == nil || len(s.Display) != 4 || s.Display[2] == 0 || s.Display[3] == 0 {
		return 0, 0, false
	}
	gx := (x - float64(s.Display[0])) / float64(s.Display[2]) * 1000
	gy := (y - float64(s.Display[1])) / float64(s.Display[3]) * 1000
	if gx < 0 || gy < 0 || gx > 1000 || gy > 1000 {
		return 0, 0, false
	}
	return gx, gy, true
}
