package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Pilot's modes decide how it acts:
//   drive       real mouse and keyboard (the default, "")
//   background  only through Accessibility: presses buttons and sets text in
//               the app in front, never moves the pointer and keeps going
//               while you use the mouse and keyboard
//   dryrun      plans and shows where it would act; does nothing
//   guide       points and explains; you do every click (show-me mode)

const (
	modeDrive      = ""
	modeBackground = "background"
	modeDryRun     = "dryrun"
	modeGuide      = "guide"
)

func normalizePilotMode(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "background", "bg":
		return modeBackground
	case "dryrun", "dry run", "dry-run", "preview":
		return modeDryRun
	case "guide", "show", "show me":
		return modeGuide
	}
	return modeDrive
}

// modeName is the mode as shown to the user.
func modeName(m string) string {
	switch m {
	case modeBackground:
		return "Background"
	case modeDryRun:
		return "Dry run"
	case modeGuide:
		return "Guide"
	}
	return "Drive"
}

// pilotExtras holds the agent state added for modes, streaming, workflows,
// preferences and step timings.
type pilotExtras struct {
	mode string
	// sleepFn waits between checks in watch and replay; tests replace it.
	sleepFn func(ctx context.Context, d time.Duration) error
	// stream asks the model and calls onCall for each tool call as soon as
	// it is written; nil uses model only.
	stream func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool, onCall func(oaToolCall) bool) (modelTurn, time.Duration, error)
	// remember saves a lasting preference; nil turns the tool off.
	remember func(pref string) error
	// setMode switches the mode for later tasks (spoken "background mode").
	setMode func(mode string) error
	// clock receives each step's timings.
	stepClock func(PilotClock)
	// prefs are the user's remembered preferences, added to the instructions.
	prefs []string
	// finalCheck takes one more look before accepting done on longer tasks.
	finalCheck bool
	finalDone  bool
	// doneProof refuses one done that came right after an action, or after
	// an action that left the screen unchanged, and asks for a look first.
	doneProof  bool
	proofAsked bool
	turnActed  bool // an action ran in this model turn
	lastStill  bool // the last acting step left the screen unchanged
	// dead holds actions that changed nothing, refused again on the same
	// screen; turnHalt makes the rest of a turn wait for a new look.
	dead         map[string]deadAction
	turnHalt     string
	missed       map[string]string // action -> the screen it last did nothing on
	refusedTurns int               // turns in a row in which every action was refused
	actCount     int
	// actions are the actions done so far, for saving as a workflow.
	actions []PilotAction
	planned []string // dry run: what would have been done
}

// watchesUser: in background mode Pilot keeps working while the user uses
// the mouse and keyboard.
func (g *pilotAgent) watchesUser() bool { return g.mode != modeBackground }

// readOnlyTools never change anything, so every mode allows them.
var readOnlyTools = map[string]bool{"look": true, "wait": true, "ask_user": true, "done": true, "point": true,
	"read_page": true, "list_folder": true, "remember": true, "watch": true}

// acting reports whether a tool changes something.
func (g *pilotAgent) acting(name string) bool {
	return !readOnlyTools[name] && !g.isExtra(name)
}

// pointerTools move the real pointer.
var pointerTools = map[string]bool{"click_at": true, "drag": true, "hover": true, "draw": true}

// keyTools send keys to whichever app is in front.
var keyTools = map[string]bool{"press_key": true, "paste_text": true, "paste_table": true}

// modeRefusal explains why the current mode doesn't allow an action.
func (g *pilotAgent) modeRefusal(ctx context.Context, name string, a pilotArgs) string {
	if g.mode != modeBackground {
		return ""
	}
	if pointerTools[name] {
		return "Not done: Pilot is in background mode and never moves your pointer. Use an element from the list by its number (click, type_text with id) instead."
	}
	switch name {
	case "open_app", "open_url", "open_folder", "open_file":
		return "Not done: in background mode Pilot doesn't bring apps or windows to the front. Work in the app that's in front, use a one-step tool (mail_draft, new_note, add_reminder, add_event), or ask the user to switch."
	}
	if keyTools[name] || (name == "type_text" && a.ID == nil) || (name == "type_text" && spreadsheetApps[g.frontBundle()]) {
		// Keys go to whatever is in front. Only send them if that is still
		// the app Pilot read.
		if g.tree != nil && g.tree.BundleID != "" {
			if now := g.frontmost(ctx); now != "" && !strings.HasPrefix(now, g.tree.BundleID+"/") {
				return "Not done: the user switched to another app, and in background mode Pilot only types into the app it is working in. Look again."
			}
		}
	}
	return ""
}

// dryRun shows where an action would land and records it instead of doing it.
func (g *pilotAgent) dryRun(ctx context.Context, name string, a pilotArgs, desc string) string {
	if x, y, ok := g.targetPoint(name, a); ok {
		_, _ = g.io.Call(ctx, "ui.mark", map[string]any{"x": x, "y": y, "kind": "point", "label": "Would " + desc})
		_ = sleepCtx(ctx, 700*time.Millisecond)
		_, _ = g.io.Call(context.Background(), "ui.clearMark", nil)
	}
	g.planned = append(g.planned, desc)
	return "Dry run: not done, so the screen won't change. Carry on planning as if it had worked. When every step is planned, call done with a summary of the plan."
}

// dryRunSummary adds the planned steps to the model's summary.
func (g *pilotAgent) dryRunSummary(sum string) string {
	if g.mode != modeDryRun || len(g.planned) == 0 {
		return sum
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(sum))
	b.WriteString("\n\nDry run, nothing was done. Planned steps:")
	for i, p := range g.planned {
		fmt.Fprintf(&b, "\n%d. %s", i+1, p)
	}
	return strings.TrimSpace(b.String())
}

// modeNote is added to the instructions for modes that change what works.
func modeNote(mode string) string {
	switch mode {
	case modeBackground:
		return "\n\nYou are in background mode: the user keeps working while you act. You can't move the pointer (no click_at, drag, hover or draw) or bring apps to the front. Use elements by number: click, type_text with id, menu_pick, and the one-step tools."
	case modeDryRun:
		return "\n\nThis is a dry run: nothing you do is carried out and the screen won't change. Call the tools you would use, in order, then call done with a summary of the plan."
	}
	return ""
}

func (g *pilotAgent) sleep(ctx context.Context, d time.Duration) error {
	if g.sleepFn != nil {
		return g.sleepFn(ctx, d)
	}
	return sleepCtx(ctx, d)
}
