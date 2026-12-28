package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Pilot gets the same MCP tools as chat (web search, fetch, and any servers
// the user added), with the same approval rules: a tool runs without asking
// only if its server is set to auto-approve or the tool was always-allowed.

// pilotExtraTools is where those tools come from; toolBridge provides it.
type pilotExtraTools interface {
	ToolDefs() []ToolDef
	NeedsApproval(name string) bool
	Describe(name string) (server, tool string, ok bool)
	CallTool(ctx context.Context, name, args string) (string, bool, error)
}

// pilotAllTools is Pilot's tool list: its own tools, then the MCP tools
// whose names don't clash with them. The order is stable so the prompt
// prefix stays cacheable.
func pilotAllTools(extra pilotExtraTools) []ToolDef {
	defs := pilotToolDefs()
	if extra == nil {
		return defs
	}
	own := map[string]bool{}
	for _, d := range defs {
		own[d.Name] = true
	}
	for _, d := range extra.ToolDefs() {
		if !own[d.Name] {
			defs = append(defs, d)
		}
	}
	return defs
}

func (g *pilotAgent) isExtra(name string) bool {
	if g.extra == nil || g.show {
		return false
	}
	for _, d := range pilotToolDefs() {
		if d.Name == name {
			return false
		}
	}
	_, _, ok := g.extra.Describe(name)
	return ok
}

// actExtra runs an MCP tool for Pilot.
func (g *pilotAgent) actExtra(ctx context.Context, step int, call oaToolCall) (string, bool, string, bool, error) {
	name := call.Function.Name
	server, tool, _ := g.extra.Describe(name)
	desc := fmt.Sprintf("use %s (%s)", tool, server)
	g.emit("step", desc, step, name)
	if !g.allowAll && (g.cfg.AskBefore == "every" || g.extra.NeedsApproval(name)) {
		g.emit("ask", "Allow: "+desc+"?", step, name)
		ans, err := g.approve(ctx, "Allow: "+desc+"?", "")
		if err != nil {
			return "", false, "", false, errPilotStopped
		}
		switch ans {
		case "allow", "allow_app":
		case "allow_all":
			g.allowAll = true
		case "stop":
			return "", false, "", false, errPilotStopped
		default:
			return "The user said no to that tool. Don't try it again; do something else or call done.", false, "", false, nil
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, isErr, err := g.extra.CallTool(tctx, name, call.Function.Arguments)
	if ctx.Err() != nil {
		return "", false, "", false, errPilotStopped
	}
	if err != nil {
		return "The tool failed: " + err.Error(), false, "", false, nil
	}
	out = clipText(strings.TrimSpace(out), 6000)
	if isErr {
		return "The tool reported an error: " + out, false, "", false, nil
	}
	return out, false, "", true, nil
}
