package main

import (
	"context"
	"errors"
	"strings"
	"time"
)

// App glue for Pilot's modes, streaming, preferences, step timings and
// workflows.

// pilotMore is the extra state in pilotManager.
type pilotMore struct {
	taskID       string
	modeOverride string // the next task's mode, from the MCP server
	hasOverride  bool
	replay       *workflowRun
	timings      []PilotClock
	agent        *pilotAgent // the running task's agent, for its actions
}

// pilotApplyOverride applies a one-task mode and picks show-me for guide.
func (a *App) pilotApplyOverride(cfg PilotConfig, show bool) (PilotConfig, bool) {
	m := &a.pilot
	if m.hasOverride {
		cfg.Mode = normalizePilotMode(m.modeOverride)
		m.hasOverride, m.modeOverride = false, ""
	}
	if cfg.Mode == modeGuide {
		show = true
	}
	m.taskID = newID()
	m.timings = nil
	return cfg, show
}

// pilotSetupAgent fills in the agent's mode, streaming and the rest.
func (a *App) pilotSetupAgent(g *pilotAgent, cfg PilotConfig, h *pilotHelper, ep Endpoint, opt, fastOpt chatOptions, fast string) {
	g.mode = cfg.Mode
	g.prefs = cfg.Preferences
	g.finalCheck = true
	g.doneProof = true
	if ep.Kind == "anthropic" {
		// Claude caches the conversation (claude.go marks the newest turns),
		// so keep history append-only until it gets long; trimming old screens
		// every step would change the prefix and miss the cache each time.
		// Local models stay on trimming: measured faster there.
		g.budget = 60000
	}
	g.remember = a.pilotRemember
	g.setMode = a.PilotSetMode
	m := &a.pilot
	m.mu.Lock()
	id := m.taskID
	m.agent = g
	m.mu.Unlock()
	g.stepClock = func(c PilotClock) {
		c.Task = id
		c.Model = opt.Model
		a.writePilotClock(c)
		m.mu.Lock()
		if len(m.timings) < 500 {
			m.timings = append(m.timings, c)
		}
		m.mu.Unlock()
	}
	g.stream = func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool, onCall func(oaToolCall) bool) (modelTurn, time.Duration, error) {
		o := opt
		if fast != "" && !strong {
			o = fastOpt
		} else if strong && opt.Thinking == "off" {
			o.Thinking, o.MaxTokens = "low", 1200
		}
		return a.chat.streamTools(ctx, ep, o, msgs, tools, onCall)
	}
	if h != nil {
		h.ui("ui.mode", map[string]any{"mode": cfg.Mode, "name": modeName(cfg.Mode)})
	}
}

// pilotRunTask runs the task, or a saved workflow it names.
func (a *App) pilotRunTask(ctx context.Context, g *pilotAgent, task, earlier string) (string, error) {
	m := &a.pilot
	m.mu.Lock()
	run := m.replay
	m.replay = nil
	m.mu.Unlock()
	if run == nil {
		if list, err := a.PilotWorkflows(); err == nil && len(list) > 0 {
			if wf, vals, ok := matchWorkflow(task, list); ok {
				run = &workflowRun{wf: wf, values: vals}
			}
		}
	}
	if run == nil || g.show {
		return g.Run(ctx, task, earlier)
	}
	a.pilotLog(PilotEvent{Kind: "status", Text: "Running the saved workflow \"" + run.wf.Name + "\"."})
	sum, err := g.replay(ctx, run.wf, run.values)
	var ho *errReplayHandOver
	if errors.As(err, &ho) {
		a.pilotLog(PilotEvent{Kind: "status", Text: "Step \"" + ho.step + "\" didn't match the screen (" + ho.why + "), so the model takes over from here."})
		return g.Run(ctx, handOverTask(run.wf, ho), "")
	}
	return sum, err
}

// pilotFinishRecord adds the run's id, actions and timings to its record.
func (a *App) pilotFinishRecord(rec *PilotRun, g *pilotAgent, mode string) {
	m := &a.pilot
	m.mu.Lock()
	if m.taskID != "" {
		rec.ID = m.taskID
	}
	rec.Timings = append([]PilotClock{}, m.timings...)
	m.agent = nil
	m.mu.Unlock()
	if g != nil && mode != modeDryRun && mode != modeGuide {
		rec.Actions = append([]PilotAction{}, g.actions...)
	}
	rec.Mode = mode
}

// pilotRemember saves a lasting preference from the remember tool.
func (a *App) pilotRemember(pref string) error {
	if a.store == nil {
		return errors.New("no settings store")
	}
	_, err := a.updateSettings(func(st *Settings) {
		st.Pilot.Preferences = cleanPreferences(append(append([]string{}, st.Pilot.Preferences...), pref))
	})
	return err
}

// PilotForget removes a remembered preference.
func (a *App) PilotForget(pref string) (Settings, error) {
	return a.updateSettings(func(st *Settings) {
		var keep []string
		for _, p := range st.Pilot.Preferences {
			if p != pref {
				keep = append(keep, p)
			}
		}
		st.Pilot.Preferences = keep
	})
}

// PilotSetMode switches Pilot's mode for the next tasks.
func (a *App) PilotSetMode(mode string) error {
	mode = normalizePilotMode(mode)
	if a.store == nil {
		return errors.New("no settings store")
	}
	if _, err := a.updateSettings(func(st *Settings) { st.Pilot.Mode = mode }); err != nil {
		return err
	}
	a.pilot.mu.Lock()
	h := a.pilot.helper
	a.pilot.mu.Unlock()
	if h != nil {
		h.ui("ui.mode", map[string]any{"mode": mode, "name": modeName(mode)})
	}
	a.pilotChanged()
	return nil
}

// onPilotEventMore handles helper events added with the modes.
func (a *App) onPilotEventMore(ev helperEvent) {
	switch ev.Event {
	case "mode":
		_ = a.PilotSetMode(ev.Mode)
	case "ready":
		a.pilot.mu.Lock()
		h := a.pilot.helper
		a.pilot.mu.Unlock()
		if h != nil {
			mode := a.GetSettings().Pilot.Mode
			h.ui("ui.mode", map[string]any{"mode": mode, "name": modeName(mode)})
		}
	}
}

// PilotTimings returns a run's step timings as text, for copying.
func (a *App) PilotTimings(runID string) (string, error) {
	runs, err := a.PilotHistory()
	if err != nil {
		return "", err
	}
	for _, r := range runs {
		if r.ID == runID {
			if len(r.Timings) == 0 {
				return "", errors.New("no timings were kept for this run")
			}
			return strings.TrimSpace("Task run " + r.ID + " (" + r.Model + ")\n" + clockText(r.Timings)), nil
		}
	}
	return "", errors.New("that run isn't in the history any more")
}
