package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Instant commands: short requests like "scroll down", "next tab" or
// "press cmd+t" run at once, with no model call, through the same safety
// checks as every other action. Anything else goes to the model.
//
// Phrases are grouped by language so more can be added; each rule turns a
// match into a Pilot tool call.

type instantAction struct {
	tool    string
	args    map[string]any
	click   string // "click", "double" or "right": a click where the pointer is
	mode    string // the mode to switch to, with setMode
	setMode bool
	more    bool   // repeat the last scroll
	scale   string // for more: "little", "lot" or ""
}

type instantRule struct {
	re    *regexp.Regexp
	build func(m []string) (instantAction, bool)
}

func keysRule(pattern, keys string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func([]string) (instantAction, bool) {
		return instantAction{tool: "press_key", args: map[string]any{"keys": keys}}, true
	}}
}

// scrollAmount turns "a bit" or "a lot" into lines.
func scrollAmount(s string) int {
	switch {
	case strings.Contains(s, "lot") || strings.Contains(s, "way") || strings.Contains(s, "page"):
		return 15
	case strings.Contains(s, "bit") || strings.Contains(s, "little") || strings.Contains(s, "tad"):
		return 3
	}
	return 6
}

var instantPhrases = map[string][]instantRule{
	"en": {
		{regexp.MustCompile(`^scroll (up|down|left|right)(?: (a (?:little )?bit|a little|a lot|a tad|way|a page|more))?$`), func(m []string) (instantAction, bool) {
			return instantAction{tool: "scroll", args: map[string]any{"direction": m[1], "amount": scrollAmount(m[2])}}, true
		}},
		{regexp.MustCompile(`^(?:(?:a )?(little|bit|lot)(?: bit)? more|(?:some )?more|again|keep (?:going|scrolling)|a (?:little|bit) (?:further|more)|further)$`), func(m []string) (instantAction, bool) {
			return instantAction{more: true, scale: m[1]}, true
		}},
		keysRule(`(?:go to the )?next tab|tab (?:right|forward)`, "ctrl+tab"),
		keysRule(`(?:go to the )?(?:previous|prev|last) tab|tab (?:left|back)`, "ctrl+shift+tab"),
		keysRule(`(?:open (?:a )?)?new tab`, "cmd+t"),
		keysRule(`close (?:the |this )?tab`, "cmd+w"),
		keysRule(`(?:reopen|restore) (?:the )?(?:closed |last )?tab`, "cmd+shift+t"),
		keysRule(`zoom in|bigger|make it bigger`, "cmd+="),
		keysRule(`zoom out|smaller|make it smaller`, "cmd+-"),
		keysRule(`(?:reset zoom|actual size)`, "cmd+0"),
		keysRule(`(?:go )?back|go back a page`, "cmd+["),
		keysRule(`(?:go )?forward`, "cmd+]"),
		keysRule(`reload|refresh|reload (?:the )?page|refresh (?:the )?page`, "cmd+r"),
		keysRule(`copy(?: (?:it|that|this))?`, "cmd+c"),
		keysRule(`paste(?: (?:it|that|this))?`, "cmd+v"),
		keysRule(`cut(?: (?:it|that|this))?`, "cmd+x"),
		keysRule(`undo(?: (?:it|that))?`, "cmd+z"),
		keysRule(`redo(?: (?:it|that))?`, "cmd+shift+z"),
		keysRule(`select all`, "cmd+a"),
		keysRule(`(?:scroll to (?:the )?top|go to (?:the )?top)`, "cmd+up"),
		keysRule(`(?:scroll to (?:the )?bottom|go to (?:the )?bottom)`, "cmd+down"),
		{regexp.MustCompile(`^(?:press|hit) (.+)$`), func(m []string) (instantAction, bool) {
			k, ok := spokenKeys(m[1])
			if !ok {
				return instantAction{}, false
			}
			return instantAction{tool: "press_key", args: map[string]any{"keys": k}}, true
		}},
		{regexp.MustCompile(`^type (.+)$`), func(m []string) (instantAction, bool) {
			t := strings.Trim(m[1], `"'“”‘’`)
			if t == "" {
				return instantAction{}, false
			}
			return instantAction{tool: "type_text", args: map[string]any{"text": t}}, true
		}},
		{regexp.MustCompile(`^(left |double |right )?click(?: (?:here|there|it))?$`), func(m []string) (instantAction, bool) {
			switch strings.TrimSpace(m[1]) {
			case "double":
				return instantAction{click: "double"}, true
			case "right":
				return instantAction{click: "right"}, true
			}
			return instantAction{click: "click"}, true
		}},
		{regexp.MustCompile(`^(?:switch to |use |go to |turn on )?(drive|background|dry[ -]?run|guide) mode$`), func(m []string) (instantAction, bool) {
			return instantAction{mode: normalizePilotMode(m[1]), setMode: true}, true
		}},
	},
}

// typeRaw keeps the case of the text after "type".
var typeRaw = regexp.MustCompile(`(?i)^\s*(?:please\s+)?type\s+(.+?)\s*$`)

var politeRe = regexp.MustCompile(`^(?:please |can you |could you |ok |okay |now |and |then )+|(?: please| now| for me)+$`)

// parseInstant matches text against the instant phrases.
func parseInstant(text string) (instantAction, bool) {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.TrimRight(s, ".!?")
	s = strings.Join(strings.Fields(s), " ")
	for i := 0; i < 3; i++ {
		s = strings.TrimSpace(politeRe.ReplaceAllString(s, ""))
	}
	if s == "" || len(s) > 80 {
		return instantAction{}, false
	}
	for _, lang := range []string{"en"} {
		for _, r := range instantPhrases[lang] {
			if m := r.re.FindStringSubmatch(s); m != nil {
				act, ok := r.build(m)
				if !ok {
					continue
				}
				if act.tool == "type_text" {
					if m := typeRaw.FindStringSubmatch(strings.TrimRight(strings.TrimSpace(text), ".!?")); m != nil {
						act.args["text"] = strings.Trim(m[1], `"'“”‘’`)
					}
				}
				return act, true
			}
		}
	}
	return instantAction{}, false
}

var spokenKeyWords = map[string]string{
	"command": "cmd", "cmd": "cmd", "control": "ctrl", "ctrl": "ctrl", "option": "alt", "alt": "alt", "opt": "alt",
	"shift": "shift", "enter": "return", "return": "return", "escape": "escape", "esc": "escape", "tab": "tab",
	"space": "space", "spacebar": "space", "delete": "delete", "backspace": "delete", "up": "up", "down": "down",
	"left": "left", "right": "right", "home": "home", "end": "end", "page up": "pageup", "page down": "pagedown",
	"fn": "fn", "plus": "=", "minus": "-",
}

// spokenKeys turns "command t" or "cmd+shift+t" into a key combo.
func spokenKeys(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "page up", "pageup")
	s = strings.ReplaceAll(s, "page down", "pagedown")
	s = strings.NewReplacer("+", " ", "-", " ", " and ", " ").Replace(s)
	var parts []string
	for _, w := range strings.Fields(s) {
		if w == "the" || w == "key" || w == "keys" {
			continue
		}
		if k, ok := spokenKeyWords[w]; ok {
			parts = append(parts, k)
			continue
		}
		if w == "pageup" || w == "pagedown" || len([]rune(w)) == 1 || (len(w) <= 3 && w[0] == 'f' && w[1] >= '1' && w[1] <= '9') {
			parts = append(parts, w)
			continue
		}
		return "", false
	}
	if len(parts) == 0 || len(parts) > 4 {
		return "", false
	}
	return strings.Join(parts, "+"), true
}

// instantScroll remembers the last scroll for "a little more", across tasks.
var instantScroll struct {
	sync.Mutex
	dir string
	amt int
	at  time.Time
}

// tryInstant runs an instant command. ok is false when the text isn't one,
// so the model gets the task.
func (g *pilotAgent) tryInstant(ctx context.Context, task string) (string, bool, error) {
	if g.show {
		return "", false, nil
	}
	act, ok := parseInstant(task)
	if !ok {
		return "", false, nil
	}
	t0 := time.Now()
	if act.setMode {
		if g.setMode == nil {
			return "", false, nil
		}
		if err := g.setMode(act.mode); err != nil {
			return "", true, err
		}
		g.emit("step", "switch to "+modeName(act.mode)+" mode", 1, "mode")
		return "Pilot is in " + modeName(act.mode) + " mode now.", true, nil
	}
	if act.more {
		instantScroll.Lock()
		dir, amt, at := instantScroll.dir, instantScroll.amt, instantScroll.at
		instantScroll.Unlock()
		if dir == "" || time.Since(at) > 15*time.Second {
			return "", false, nil // nothing to repeat: let the model read it
		}
		switch act.scale {
		case "little", "bit":
			amt = 3
		case "lot":
			amt = 15
		}
		act.tool, act.args = "scroll", map[string]any{"direction": dir, "amount": amt}
	}
	obsStart := time.Now()
	if _, err := g.observe(ctx); err != nil {
		if ctx.Err() != nil {
			return "", true, errPilotStopped
		}
		return "", false, nil
	}
	obsMs := time.Since(obsStart).Milliseconds()
	g.lastModelMs = 0
	var res string
	var okAct bool
	var err error
	tool := act.tool
	if act.click != "" {
		tool = "click_here"
		res, okAct, err = g.clickHere(ctx, act.click)
	} else {
		raw, _ := json.Marshal(act.args)
		var fin bool
		res, fin, _, okAct, err = g.act(ctx, 1, oaToolCall{ID: "instant", Type: "function", Function: oaFunction{Name: act.tool, Arguments: string(raw)}})
		_ = fin
	}
	if err != nil {
		return "", true, err
	}
	ms := time.Since(t0).Milliseconds()
	if g.stepClock != nil {
		g.stepClock(PilotClock{Step: 1, Instant: true, ObserveMs: obsMs, ActionMs: obsMs, DoneMs: ms, Tools: []string{tool}})
	}
	if act.tool == "scroll" && okAct {
		instantScroll.Lock()
		instantScroll.dir, _ = act.args["direction"].(string)
		instantScroll.amt, _ = act.args["amount"].(int)
		instantScroll.at = time.Now()
		instantScroll.Unlock()
	}
	g.emit("status", fmt.Sprintf("Done in %d ms, no model needed.", ms), 1, tool)
	if !okAct {
		return strings.TrimSpace(res), true, nil
	}
	if strings.HasPrefix(res, "Dry run:") {
		return g.dryRunSummary("Dry run of an instant command."), true, nil
	}
	if res == "" || res == "Done." {
		return "Done: " + g.lastDescOr(tool) + ".", true, nil
	}
	return res, true, nil
}

func (g *pilotAgent) lastDescOr(tool string) string {
	if g.lastDesc != "" {
		return g.lastDesc
	}
	return tool
}

// clickHere clicks where the pointer is, after the same checks as a click.
func (g *pilotAgent) clickHere(ctx context.Context, kind string) (string, bool, error) {
	desc := map[string]string{"click": "click", "double": "double-click", "right": "right-click"}[kind]
	g.lastDesc = desc + " where the pointer is"
	g.emit("step", g.lastDesc, 1, "click_here")
	if g.mode == modeBackground {
		return "Not done: in background mode Pilot doesn't click with the pointer.", false, nil
	}
	raw, err := g.io.Call(ctx, "pointer", nil)
	if err != nil {
		return "Couldn't find the pointer: " + err.Error(), false, nil
	}
	var p struct{ X, Y float64 }
	_ = json.Unmarshal(raw, &p)
	label := ""
	if raw, err := g.io.Call(ctx, "elementAt", map[string]any{"x": p.X, "y": p.Y}); err == nil {
		var n struct{ Label, Help, Value string }
		_ = json.Unmarshal(raw, &n)
		label = strings.TrimSpace(n.Label + " " + n.Help)
	}
	if g.tree != nil && g.never(g.tree.App, g.tree.BundleID) {
		return fmt.Sprintf("Pilot doesn't work in %s: it's on your never-touch list.", g.tree.App), false, nil
	}
	if g.tree != nil {
		for _, pr := range g.tree.Prompts {
			if permissionPrompts[pr] || securityApp(pr, "") {
				return "Not done: a system or security prompt is on screen. Pilot never clicks those.", false, nil
			}
		}
		if securityApp(g.tree.App, g.tree.BundleID) {
			return securityRefusal, false, nil
		}
	}
	if humanCheckRe.MatchString(label) {
		return "Not done: that's a \"verify you are human\" check. Pilot never solves those.", false, nil
	}
	if g.mode == modeDryRun {
		_, _ = g.io.Call(ctx, "ui.mark", map[string]any{"x": p.X, "y": p.Y, "kind": "point", "label": "Would " + desc})
		_ = sleepCtx(ctx, 700*time.Millisecond)
		_, _ = g.io.Call(context.Background(), "ui.clearMark", nil)
		g.planned = append(g.planned, g.lastDesc)
		return "Dry run: not done.", true, nil
	}
	risky := (label != "" && riskyWords.MatchString(label)) || g.sensitive() || g.cfg.AskBefore == "every" || (g.tree != nil && len(g.tree.Prompts) > 0)
	if risky && !g.allowApps[strings.ToLower(g.frontApp())] {
		q := "Allow: " + desc
		if label != "" {
			q += " “" + clipText(label, 50) + "”"
		}
		q += "?"
		g.emit("ask", q, 1, "click_here")
		ans, err := g.approve(ctx, q, g.frontApp())
		if err != nil || ans == "stop" {
			return "", false, errPilotStopped
		}
		if ans != "allow" && ans != "allow_app" && ans != "allow_all" {
			return "Not done: you said no.", false, nil
		}
	}
	args := map[string]any{"x": p.X, "y": p.Y}
	switch kind {
	case "double":
		args["count"] = 2
	case "right":
		args["button"] = "right"
	}
	if _, err := g.io.Call(ctx, "click", args); err != nil {
		return "That didn't work: " + err.Error(), false, nil
	}
	return "Done.", true, nil
}
