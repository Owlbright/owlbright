package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Pilot on the MCP server: other agents (coding agents, desktop assistants)
// can look at the screen, start Pilot tasks and run single Pilot actions.
// Everything goes through Pilot's own safety rules and on-screen approvals.
// Off unless the user turns on Settings > Other apps > "Let other apps use
// Pilot".

// pilotBackend is what the Pilot tools need from the app.
type pilotBackend interface {
	PilotMCPObserve(ctx context.Context, shot bool) (string, []byte, error)
	PilotMCPRun(text, mode string) (string, error)
	PilotMCPStatus(id string) (string, error)
	PilotMCPStop()
	PilotMCPAct(ctx context.Context, tool string, args map[string]any) (string, error)
	PilotMCPSetMode(mode string) error
}

func (s *APIServer) pilotAllowed() (pilotBackend, bool) {
	s.mu.Lock()
	allow := s.cfg.AllowPilot
	s.mu.Unlock()
	pb, ok := s.b.(pilotBackend)
	if !allow || !ok || !s.b.Settings().Pilot.Enabled {
		return nil, false
	}
	return pb, true
}

func mcpSchema(props map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var pilotModeEnum = map[string]any{"type": "string", "enum": []string{"drive", "background", "dryrun", "guide"},
	"description": "drive uses the real mouse and keyboard; background only presses and fills elements and never moves the pointer; dryrun shows what it would do; guide only points"}

// pilotTools are the Pilot tools offered over MCP, when allowed.
func (s *APIServer) pilotTools() []map[string]any {
	if _, ok := s.pilotAllowed(); !ok {
		return nil
	}
	return []map[string]any{
		{"name": "pilot_observe", "title": "See the screen",
			"description": "Read the app in front on the user's Mac: its window and a numbered list of its buttons, fields and text. Set screenshot to also get a picture of the screen.",
			"inputSchema": mcpSchema(map[string]any{"screenshot": map[string]any{"type": "boolean"}})},
		{"name": "pilot_run_task", "title": "Start a Pilot task",
			"description": "Ask Pilot to do a task on the user's Mac, like \"make a note called Groceries with eggs and milk\". Pilot uses its own model and asks the user on screen before risky steps. Returns a task id; follow it with pilot_task_status.",
			"inputSchema": mcpSchema(map[string]any{"text": map[string]any{"type": "string"}, "mode": pilotModeEnum}, "text")},
		{"name": "pilot_task_status", "title": "Pilot task status",
			"description": "How a Pilot task is going: running, done, stopped or failed, with its recent steps and result.",
			"inputSchema": mcpSchema(map[string]any{"id": map[string]any{"type": "string"}}, "id")},
		{"name": "pilot_stop", "title": "Stop Pilot",
			"description": "Stop the Pilot task that is running.",
			"inputSchema": mcpSchema(map[string]any{})},
		{"name": "pilot_act", "title": "Do one Pilot action",
			"description": "Run one Pilot action on the app in front, like {\"tool\":\"click\",\"args\":{\"id\":12}} with an element number from pilot_observe, or press_key, type_text, scroll, open_app, open_url, menu_pick. It passes through Pilot's safety rules: risky actions wait for the user's OK on screen, password fields and the never-touch apps are refused.",
			"inputSchema": mcpSchema(map[string]any{"tool": map[string]any{"type": "string"}, "args": map[string]any{"type": "object"}}, "tool")},
		{"name": "pilot_set_mode", "title": "Set Pilot's mode",
			"description": "Switch Pilot between drive, background, dryrun and guide for the next tasks.",
			"inputSchema": mcpSchema(map[string]any{"mode": pilotModeEnum}, "mode")},
	}
}

// callPilotTool runs a pilot_ tool. ok is false for other tool names.
func (s *APIServer) callPilotTool(ctx context.Context, name string, args map[string]any) (map[string]any, bool) {
	if !strings.HasPrefix(name, "pilot_") {
		return nil, false
	}
	text := func(t string, isErr bool) map[string]any {
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": t}}, "isError": isErr}
	}
	pb, ok := s.pilotAllowed()
	if !ok {
		return text("Pilot isn't available to other apps. The user can turn it on in Owlbright > Settings > Other apps.", true), true
	}
	str := func(k string) string { v, _ := args[k].(string); return strings.TrimSpace(v) }
	switch name {
	case "pilot_observe":
		shot, _ := args["screenshot"].(bool)
		t, img, err := pb.PilotMCPObserve(ctx, shot)
		if err != nil {
			return text("Error: "+err.Error(), true), true
		}
		content := []any{map[string]any{"type": "text", "text": t}}
		if len(img) > 0 {
			content = append(content, map[string]any{"type": "image", "mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(img)})
		}
		return map[string]any{"content": content, "isError": false}, true
	case "pilot_run_task":
		if str("text") == "" {
			return text("text is required", true), true
		}
		id, err := pb.PilotMCPRun(str("text"), str("mode"))
		if err != nil {
			return text("Error: "+err.Error(), true), true
		}
		return text("Started. Task id: "+id+". Check it with pilot_task_status.", false), true
	case "pilot_task_status":
		st, err := pb.PilotMCPStatus(str("id"))
		if err != nil {
			return text("Error: "+err.Error(), true), true
		}
		return text(st, false), true
	case "pilot_stop":
		pb.PilotMCPStop()
		return text("Stopped.", false), true
	case "pilot_act":
		a, _ := args["args"].(map[string]any)
		res, err := pb.PilotMCPAct(ctx, str("tool"), a)
		if err != nil {
			return text("Error: "+err.Error(), true), true
		}
		return text(res, false), true
	case "pilot_set_mode":
		if err := pb.PilotMCPSetMode(str("mode")); err != nil {
			return text("Error: "+err.Error(), true), true
		}
		return text("Pilot is in "+modeName(normalizePilotMode(str("mode")))+" mode.", false), true
	}
	return text("unknown tool "+name, true), true
}

// ---- the app's side ----

func (b apiBridge) PilotMCPObserve(ctx context.Context, shot bool) (string, []byte, error) {
	return b.a.pilotObserveForMCP(ctx, shot)
}
func (b apiBridge) PilotMCPRun(text, mode string) (string, error) {
	return b.a.pilotRunForMCP(text, mode)
}
func (b apiBridge) PilotMCPStatus(id string) (string, error) { return b.a.pilotStatusForMCP(id) }
func (b apiBridge) PilotMCPStop()                            { b.a.PilotStop() }
func (b apiBridge) PilotMCPAct(ctx context.Context, tool string, args map[string]any) (string, error) {
	return b.a.pilotActForMCP(ctx, tool, args)
}
func (b apiBridge) PilotMCPSetMode(mode string) error { return b.a.PilotSetMode(mode) }

// pilotBareAgent is an agent with no model, for single actions.
func (a *App) pilotBareAgent(cfg PilotConfig, h *pilotHelper, shot string) *pilotAgent {
	m := &a.pilot
	g := &pilotAgent{
		io: h, cfg: cfg, show: cfg.Mode == modeGuide, report: a.pilotLog,
		approve: func(ctx context.Context, q, app string) (string, error) { return a.pilotApprove(ctx, q, app) },
		askUser: func(ctx context.Context, q string) (string, error) { return a.pilotWait(ctx, "question", q) },
		inbox: func() []string {
			m.mu.Lock()
			defer m.mu.Unlock()
			out := m.inbox
			m.inbox = nil
			return out
		},
		lastActive: func() time.Time {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.lastActive
		},
		openApp: openMacApp,
		openURL: func(u string) error { return exec.Command("open", u).Run() },
		openURLIn: func(u, app string) error {
			p := findApp(app)
			if p == "" {
				return fmt.Errorf("can't find an app called %q", app)
			}
			return exec.Command("open", "-a", p, u).Run()
		},
		selfID: selfBundleID, shotPath: shot, settle: 150 * time.Millisecond, quiet: 1200 * time.Millisecond,
	}
	g.mode = cfg.Mode
	return g
}

func (a *App) pilotObserveForMCP(ctx context.Context, shot bool) (string, []byte, error) {
	cfg := a.GetSettings().Pilot
	h, err := a.pilotHelper()
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(os.TempDir(), fmt.Sprintf("owlbright-pilot-mcp-%d.jpg", os.Getpid()))
	defer os.Remove(path)
	if shot && cfg.Screenshots == "auto" {
		cfg.Screenshots = "always"
	}
	g := a.pilotBareAgent(cfg, h, path)
	g.wantShot = shot
	if _, err := g.observe(ctx); err != nil {
		return "", nil, err
	}
	text := "(Couldn't read the screen's elements.)"
	if g.tree != nil {
		text = formatTree(g.tree, g.selfID)
	}
	var img []byte
	if g.shot != nil {
		img, _ = os.ReadFile(g.shot.Path)
	}
	return text, img, nil
}

func (a *App) pilotRunForMCP(text, mode string) (string, error) {
	m := &a.pilot
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return "", errors.New("Pilot is already working on a task")
	}
	if strings.TrimSpace(mode) != "" {
		m.modeOverride, m.hasOverride = mode, true
	}
	m.mu.Unlock()
	if err := a.startPilot(text, false, isShowMe(text)); err != nil {
		m.mu.Lock()
		m.hasOverride, m.modeOverride = false, ""
		m.mu.Unlock()
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.taskID, nil
}

func (a *App) pilotStatusForMCP(id string) (string, error) {
	m := &a.pilot
	m.mu.Lock()
	if id == m.taskID && m.running {
		var b strings.Builder
		b.WriteString("running: " + m.task + "\n")
		if m.waiting != "" {
			b.WriteString("Waiting for the user: " + m.prompt + "\n")
		}
		log := m.log
		if len(log) > 12 {
			log = log[len(log)-12:]
		}
		for _, ev := range log {
			if ev.Kind == "step" || ev.Kind == "status" || ev.Kind == "question" {
				b.WriteString("- " + ev.Text + "\n")
			}
		}
		m.mu.Unlock()
		return strings.TrimSpace(b.String()), nil
	}
	m.mu.Unlock()
	runs, err := a.PilotHistory()
	if err != nil {
		return "", err
	}
	for _, r := range runs {
		if r.ID == id {
			var b strings.Builder
			fmt.Fprintf(&b, "%s: %s\n%s\n", r.Outcome, r.Task, r.Result)
			for _, s := range r.Steps {
				b.WriteString("- " + s.Text + "\n")
			}
			return strings.TrimSpace(b.String()), nil
		}
	}
	return "", errors.New("no task with that id")
}

// mcpActTools are the tools pilot_act may run.
func mcpActAllowed(tool string) bool {
	switch tool {
	case "done", "ask_user", "look", "remember", "watch", "point", "wait":
		return false
	}
	for _, d := range pilotToolDefs() {
		if d.Name == tool {
			return true
		}
	}
	return false
}

func (a *App) pilotActForMCP(ctx context.Context, tool string, args map[string]any) (string, error) {
	cfg := a.GetSettings().Pilot
	if !cfg.Enabled {
		return "", errors.New("Pilot is off")
	}
	if !mcpActAllowed(tool) {
		return "", fmt.Errorf("pilot_act can't run %q", tool)
	}
	h, err := a.pilotHelper()
	if err != nil {
		return "", err
	}
	m := &a.pilot
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return "", errors.New("Pilot is busy with a task")
	}
	ctx, cancel := context.WithCancel(ctx)
	m.running, m.task, m.cancel, m.err = true, "Another app: "+tool, cancel, ""
	m.answers = make(chan string, 1)
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		m.running, m.cancel, m.waiting, m.prompt = false, nil, "", ""
		m.mu.Unlock()
		h.ui("ui.clearMark", nil)
		a.pilotChanged()
	}()
	a.pilotChanged()
	path := filepath.Join(os.TempDir(), fmt.Sprintf("owlbright-pilot-mcp-%d.jpg", os.Getpid()))
	defer os.Remove(path)
	g := a.pilotBareAgent(cfg, h, path)
	g.io = &terminalGate{inner: h, g: g}
	if tool == "click_at" || tool == "draw" {
		g.wantShot = true
		if cfg.Screenshots == "auto" {
			g.cfg.Screenshots = "always"
		}
	}
	if _, err := g.observe(ctx); err != nil {
		return "", err
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, _ := json.Marshal(args)
	res, _, _, ok, err := g.act(ctx, 0, oaToolCall{ID: "mcp", Type: "function", Function: oaFunction{Name: tool, Arguments: string(raw)}})
	if err != nil {
		if errors.Is(err, errPilotStopped) {
			return "", errors.New("stopped by the user")
		}
		return "", err
	}
	if res == "" {
		res = "Done."
	}
	if !ok {
		return "Not done as planned: " + res, nil
	}
	return res, nil
}
