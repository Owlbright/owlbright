package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// More Pilot tools: arrange windows, hold keys, draw with the mouse, watch
// the screen until something happens, and remember lasting preferences.

// pilotArgsMore are the arguments of these tools.
type pilotArgsMore struct {
	HoldMs     int         `json:"hold_ms"`
	Position   string      `json:"position"`
	Left       float64     `json:"left"`
	Top        float64     `json:"top"`
	Width      float64     `json:"width"`
	Height     float64     `json:"height"`
	Points     [][]float64 `json:"points"`
	Target     string      `json:"target"`
	Until      string      `json:"until"`
	Match      string      `json:"match"`
	Every      float64     `json:"every"`
	Preference string      `json:"preference"`
}

func pilotCoreToolDefs() []ToolDef {
	return []ToolDef{
		{Name: "arrange_window", Description: "Move and resize an app's window on its screen: left, right, top or bottom half, a quarter (top-left, top-right, bottom-left, bottom-right), center, full, or custom with left, top, width and height as fractions of the screen (0 to 1).",
			Parameters: pilotObj(`"app":{"type":"string","description":"App name; the app in front if empty"},"position":{"type":"string","enum":["left","right","top","bottom","top-left","top-right","bottom-left","bottom-right","center","full","custom"]},"left":{"type":"number"},"top":{"type":"number"},"width":{"type":"number"},"height":{"type":"number"}`, "position")},
		{Name: "draw", Description: "Draw with the mouse: press at the first point, move through the others and let go at the last. Points are [x, y] on the 0 to 1000 grid over the screenshot. For drawing shapes in a drawing app or signing a canvas.",
			Parameters: pilotObj(`"points":{"type":"array","items":{"type":"array","items":{"type":"number"}}}`, "points")},
		{Name: "watch", Description: "Keep looking at the screen until something is true, for tasks like \"tell me when the build finishes\" or \"keep checking until it says shipped\". Give until (what to wait for) and, if you know it, match (exact text that will appear). It checks every few seconds and returns when it's true, or after the time limit.",
			Parameters: pilotObj(`"until":{"type":"string"},"match":{"type":"string","description":"Text that will appear on screen, optional"},"every":{"type":"number","description":"Seconds between checks, at least 5, default 10"},"minutes":{"type":"integer","description":"Give up after this long, default 10, at most 60"}`, "until")},
		{Name: "remember", Description: "Remember a lasting preference the user states, like \"use Apple Mail for email\" or \"my work calendar is called Acme\", so it applies to future tasks too. Only for things the user says should always hold.",
			Parameters: pilotObj(`"preference":{"type":"string"}`, "preference")},
	}
}

func withoutTool(tools []ToolDef, name string) []ToolDef {
	out := make([]ToolDef, 0, len(tools))
	for _, t := range tools {
		if t.Name != name {
			out = append(out, t)
		}
	}
	return out
}

// prefsNote adds the user's remembered preferences to the instructions.
func prefsNote(prefs []string) string {
	if len(prefs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nThe user asked you to remember these preferences. Follow them unless the task says otherwise:")
	for _, p := range prefs {
		b.WriteString("\n- " + p)
	}
	return b.String()
}

const maxPreferences = 50

// cleanPreferences trims, drops empty and repeated ones and keeps the newest 50.
func cleanPreferences(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" || len(p) > 300 || seen[strings.ToLower(p)] {
			continue
		}
		seen[strings.ToLower(p)] = true
		out = append(out, p)
	}
	if len(out) > maxPreferences {
		out = out[len(out)-maxPreferences:]
	}
	return out
}

func (g *pilotAgent) describeCore(name string, a pilotArgs) string {
	switch name {
	case "arrange_window":
		app := a.App
		if app == "" {
			app = g.frontApp()
		}
		return "put " + orDash(app) + " on the " + strings.ReplaceAll(orDash(a.Position), "-", " ")
	case "draw":
		return fmt.Sprintf("draw a line through %d points", len(a.Points))
	case "watch":
		return "watch until " + clipText(a.Until, 60)
	case "remember":
		return "remember: " + clipText(a.Preference, 60)
	case "press_key":
		if a.HoldMs > 0 {
			return fmt.Sprintf("hold %s for %.1fs", string(a.Keys), float64(min(a.HoldMs, 5000))/1000)
		}
	}
	return ""
}

// actCore runs the tools that don't touch the screen.
func (g *pilotAgent) actCore(ctx context.Context, step int, name string, a pilotArgs) (string, bool, string, bool, error) {
	switch name {
	case "remember":
		p := strings.TrimSpace(a.Preference)
		if p == "" {
			return "Say what to remember.", false, "", false, nil
		}
		if g.remember == nil {
			return "Remembering isn't available right now.", false, "", false, nil
		}
		if err := g.remember(p); err != nil {
			return "Couldn't save it: " + err.Error(), false, "", false, nil
		}
		g.prefs = cleanPreferences(append(g.prefs, p))
		return "Saved. It applies to future tasks too.", false, "", true, nil
	case "watch":
		res, ok, err := g.watch(ctx, a)
		if err != nil {
			return "", false, "", false, err
		}
		return res, false, "", ok, nil
	}
	return "", false, "", false, fmt.Errorf("unknown tool %s", name)
}

// doCore runs the screen tools here. handled is false for other names.
func (g *pilotAgent) doCore(ctx context.Context, name string, a pilotArgs) (string, bool, error) {
	switch name {
	case "arrange_window":
		app, bundle := strings.TrimSpace(a.App), ""
		if app == "" {
			app, bundle = g.frontApp(), g.frontBundle()
		}
		if g.never(app, bundle) {
			return "", true, fmt.Errorf("%s is on the user's never-touch list", app)
		}
		x, y, w, h, err := windowFrame(a)
		if err != nil {
			return "", true, err
		}
		args := map[string]any{"name": app, "x": x, "y": y, "w": w, "h": h}
		if bundle != "" {
			args["bundleId"] = bundle
		}
		if _, err := g.io.Call(ctx, "arrange", args); err != nil {
			return "", true, err
		}
		return "Moved the window.", true, nil
	case "draw":
		if len(a.Points) < 2 {
			return "", true, errors.New("give at least two points")
		}
		if len(a.Points) > 500 {
			return "", true, errors.New("at most 500 points")
		}
		pts := make([][]float64, 0, len(a.Points))
		for _, p := range a.Points {
			if len(p) != 2 {
				return "", true, errors.New("each point is [x, y]")
			}
			x, y, ok := g.toScreen(p[0], p[1])
			if !ok {
				return "", true, errors.New("there is no screenshot to draw on yet. Call look first")
			}
			pts = append(pts, []float64{x, y})
		}
		if _, err := g.io.Call(ctx, "draw", map[string]any{"points": pts}); err != nil {
			return "", true, err
		}
		g.wantShot = g.cfg.Screenshots != "never"
		return "Drew it. Check it in the next look.", true, nil
	}
	return "", false, nil
}

// windowFrame turns a position into fractions of the screen.
func windowFrame(a pilotArgs) (x, y, w, h float64, err error) {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(a.Position), " ", "-")) {
	case "left", "left-half":
		return 0, 0, 0.5, 1, nil
	case "right", "right-half":
		return 0.5, 0, 0.5, 1, nil
	case "top", "top-half":
		return 0, 0, 1, 0.5, nil
	case "bottom", "bottom-half":
		return 0, 0.5, 1, 0.5, nil
	case "top-left":
		return 0, 0, 0.5, 0.5, nil
	case "top-right":
		return 0.5, 0, 0.5, 0.5, nil
	case "bottom-left":
		return 0, 0.5, 0.5, 0.5, nil
	case "bottom-right":
		return 0.5, 0.5, 0.5, 0.5, nil
	case "center", "centre":
		return 0.15, 0.1, 0.7, 0.8, nil
	case "full", "fill", "maximize", "maximise":
		return 0, 0, 1, 1, nil
	case "custom":
		x, y, w, h = clamp01(a.Left), clamp01(a.Top), clamp01(a.Width), clamp01(a.Height)
		if w < 0.05 || h < 0.05 {
			return 0, 0, 0, 0, errors.New("width and height are fractions of the screen, like 0.5")
		}
		if x+w > 1 {
			w = 1 - x
		}
		if y+h > 1 {
			h = 1 - y
		}
		return x, y, w, h, nil
	}
	return 0, 0, 0, 0, errors.New("position must be left, right, top, bottom, a quarter like top-left, center, full or custom")
}

// holdKeys presses keys down, waits and lets go.
func (g *pilotAgent) holdKeys(ctx context.Context, a pilotArgs) (string, error) {
	ms := min(max(a.HoldMs, 50), 5000)
	if _, err := g.io.Call(ctx, "keyHold", map[string]any{"keys": string(a.Keys), "ms": ms}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Held %s for %.1fs.", string(a.Keys), float64(ms)/1000), nil
}

// watch looks at the screen every few seconds until a condition holds.
func (g *pilotAgent) watch(ctx context.Context, a pilotArgs) (string, bool, error) {
	until := strings.TrimSpace(a.Until)
	match := strings.ToLower(strings.TrimSpace(a.Match))
	if until == "" && match == "" {
		return "Say what to wait for (until).", false, nil
	}
	if until == "" {
		until = "the screen shows \"" + a.Match + "\""
	}
	every := time.Duration(max(a.Every, 5) * float64(time.Second))
	if a.Every == 0 {
		every = 10 * time.Second
	}
	limit := a.Minutes
	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 60)
	deadline := time.Now().Add(time.Duration(limit) * time.Minute)
	for n := 1; ; n++ {
		if _, err := g.observe(ctx); err != nil {
			if ctx.Err() != nil {
				return "", false, errPilotStopped
			}
			return "Couldn't read the screen: " + err.Error(), false, nil
		}
		screen := ""
		if g.tree != nil {
			screen = formatTree(g.tree, g.selfID)
		}
		if match != "" && strings.Contains(strings.ToLower(screen), match) {
			return fmt.Sprintf("It's there now: the screen shows %q.", a.Match), true, nil
		}
		if match == "" && g.model != nil && screen != "" {
			yes, err := g.judge(ctx, screen, until)
			if err != nil && ctx.Err() != nil {
				return "", false, errPilotStopped
			}
			if yes {
				return "It's true now: " + until + ".", true, nil
			}
		}
		if g.hasInbox() {
			return "Stopped watching: the user said something.", false, nil
		}
		if time.Now().After(deadline) {
			return fmt.Sprintf("Still not true after %d minutes of checking: %s. Tell the user.", limit, until), false, nil
		}
		g.emit("status", fmt.Sprintf("Watching until %s (checked %d times). Esc stops.", clipText(until, 60), n), 0, "watch")
		if err := g.sleep(ctx, every); err != nil {
			return "", false, errPilotStopped
		}
	}
}

// judge asks the model whether a condition holds on screen, yes or no.
func (g *pilotAgent) judge(ctx context.Context, screen, cond string) (bool, error) {
	msgs := []oaMessage{
		{Role: "system", Content: strp("You check whether something is true on the user's screen. Answer only yes or no.")},
		{Role: "user", Content: strp(clipText(screen, 12000) + "\n\nIs this true now: " + cond + "?")},
	}
	t, err := g.model(ctx, msgs, nil, false)
	if err != nil {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(stripThink(t.Content)))
	return strings.HasPrefix(ans, "yes"), nil
}

// ---- workflows: recording what was done ----

// PilotTarget names an element by what it says, so a saved step can find it
// again on a later run where the numbers differ.
type PilotTarget struct {
	Role  string `json:"role"`
	Label string `json:"label"`
}

// PilotAction is one action done in a task, saved for workflows.
type PilotAction struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Target *PilotTarget    `json:"target,omitempty"`
	From   *PilotTarget    `json:"from,omitempty"`
	To     *PilotTarget    `json:"to,omitempty"`
	App    string          `json:"app,omitempty"`
	Desc   string          `json:"desc"`
	// Expect is text that must be on screen before this step runs.
	Expect string `json:"expect,omitempty"`
}

// replayable are the tools a workflow can repeat.
var replayable = map[string]bool{"click": true, "type_text": true, "press_key": true, "click_at": true, "scroll": true,
	"open_app": true, "open_url": true, "open_folder": true, "open_file": true, "menu_pick": true, "mail_draft": true,
	"new_note": true, "add_reminder": true, "add_event": true, "fill_cells": true, "format_cells": true, "new_folder": true,
	"move_files": true, "drag": true, "hover": true, "paste_table": true, "paste_text": true, "append_note": true,
	"arrange_window": true, "draw": true, "wait": true}

func (g *pilotAgent) targetOf(id *int) *PilotTarget {
	if id == nil {
		return nil
	}
	n, ok := g.node(*id)
	if !ok {
		return nil
	}
	label := n.Label
	if label == "" {
		label = n.Placeholder
	}
	if label == "" && n.Role != "text field" && n.Role != "text area" {
		label = n.Value
	}
	return &PilotTarget{Role: n.Role, Label: strings.TrimSpace(label)}
}

// recordAction keeps an action that worked, with elements named by label.
func (g *pilotAgent) recordAction(name string, a pilotArgs, raw string) {
	if !replayable[name] {
		return
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return
	}
	delete(m, "id")
	delete(m, "from_id")
	delete(m, "to_id")
	b, _ := json.Marshal(m)
	act := PilotAction{Tool: name, Args: b, Target: g.targetOf(a.ID), From: g.targetOf(a.FromID), To: g.targetOf(a.ToID),
		App: g.frontApp(), Desc: g.describe(name, a)}
	g.actions = append(g.actions, act)
	if len(g.actions) > 200 {
		g.actions = g.actions[len(g.actions)-200:]
	}
}
