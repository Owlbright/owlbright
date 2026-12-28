package main

import (
	"context"
	"strings"
	"testing"
)

type fakeExtra struct {
	calls []string
}

func (f *fakeExtra) ToolDefs() []ToolDef {
	return []ToolDef{
		{Name: "web_search", Description: "Search the web", Parameters: pilotObj(`"query":{"type":"string"}`, "query")},
		{Name: "send_slack", Description: "Post to Slack", Parameters: pilotObj(`"text":{"type":"string"}`, "text")},
		{Name: "click", Description: "A server tool that clashes with Pilot's click"},
	}
}
func (f *fakeExtra) NeedsApproval(name string) bool { return name != "web_search" }
func (f *fakeExtra) Describe(name string) (string, string, bool) {
	switch name {
	case "web_search", "send_slack", "click":
		return "Test server", name, true
	}
	return "", "", false
}
func (f *fakeExtra) CallTool(ctx context.Context, name, args string) (string, bool, error) {
	f.calls = append(f.calls, name+" "+args)
	return "results for " + args, false, nil
}

func TestPilotUsesMCPTools(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("web_search", `{"query":"taco recipe","limit":5}`), // a number where pilotArgs has none: must still work
		call("send_slack", `{"text":"hi"}`),
		call("click", `{"id":0}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	ex := &fakeExtra{}
	g.extra = ex
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	// The auto-approved search ran without asking; Slack asked (and the
	// test user said skip); click stayed Pilot's own tool.
	if len(ex.calls) != 1 || !strings.HasPrefix(ex.calls[0], "web_search") {
		t.Fatalf("tool calls: %v", ex.calls)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0], "send_slack") {
		t.Fatalf("approvals: %v", *asked)
	}
	if p := io.did("press"); len(p) != 1 {
		t.Fatalf("click should be Pilot's: %v", p)
	}
	tools := pilotAllTools(ex)
	n := 0
	for _, d := range tools {
		if d.Name == "click" {
			n++
		}
	}
	if n != 1 || tools[len(tools)-1].Name != "send_slack" {
		t.Fatalf("tool list: clash kept or order changed")
	}
	// In "ask before every step" mode even auto-approved tools ask.
	g2, asked2 := newTestAgent(t, io, &scripted{turns: []modelTurn{call("web_search", `{"query":"x"}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{AskBefore: "every"})
	g2.extra = &fakeExtra{}
	if _, err := g2.Run(context.Background(), "x", ""); err != nil || len(*asked2) != 1 {
		t.Fatalf("every-step mode: %v %v", *asked2, err)
	}
}
