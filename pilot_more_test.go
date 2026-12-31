package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------- instant commands ----------

func TestPilotParseInstant(t *testing.T) {
	cases := []struct {
		in, tool, keys string
	}{
		{"scroll down", "scroll", ""},
		{"Please scroll up a bit.", "scroll", ""},
		{"next tab", "press_key", "ctrl+tab"},
		{"previous tab", "press_key", "ctrl+shift+tab"},
		{"new tab", "press_key", "cmd+t"},
		{"close tab", "press_key", "cmd+w"},
		{"zoom in", "press_key", "cmd+="},
		{"go back", "press_key", "cmd+["},
		{"reload", "press_key", "cmd+r"},
		{"copy", "press_key", "cmd+c"},
		{"undo", "press_key", "cmd+z"},
		{"select all", "press_key", "cmd+a"},
		{"press command t", "press_key", "cmd+t"},
		{"press cmd+shift+4", "press_key", "cmd+shift+4"},
		{"hit enter", "press_key", "return"},
		{"type Hello There", "type_text", ""},
	}
	for _, c := range cases {
		a, ok := parseInstant(c.in)
		if !ok || a.tool != c.tool {
			t.Fatalf("%q: got %+v %v", c.in, a, ok)
		}
		if c.keys != "" && a.args["keys"] != c.keys {
			t.Fatalf("%q: keys %v", c.in, a.args["keys"])
		}
	}
	if a, _ := parseInstant("type Hello There"); a.args["text"] != "Hello There" {
		t.Fatalf("type keeps case: %v", a.args["text"])
	}
	if a, _ := parseInstant("scroll down a lot"); a.args["amount"] != 15 {
		t.Fatalf("a lot: %v", a.args)
	}
	if a, ok := parseInstant("a little more"); !ok || !a.more {
		t.Fatalf("more: %+v", a)
	}
	if a, ok := parseInstant("click"); !ok || a.click != "click" {
		t.Fatalf("click: %+v", a)
	}
	if a, ok := parseInstant("switch to background mode"); !ok || !a.setMode || a.mode != modeBackground {
		t.Fatalf("mode: %+v", a)
	}
	for _, no := range []string{"open the report and email it to Sam", "scroll down to the pricing section and click buy", "press the blue button", ""} {
		if a, ok := parseInstant(no); ok {
			t.Fatalf("%q should go to the model, got %+v", no, a)
		}
	}
}

func TestPilotInstantNoModel(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var clocks []PilotClock
	g.stepClock = func(c PilotClock) { clocks = append(clocks, c) }
	sum, err := g.Run(context.Background(), "scroll down", "")
	if err != nil || !strings.HasPrefix(sum, "Done") {
		t.Fatalf("%q %v", sum, err)
	}
	if len(s.seen) != 0 {
		t.Fatal("instant command called the model")
	}
	sc := io.did("scroll")
	if len(sc) != 1 || sc[0]["dy"] != -6 {
		t.Fatalf("scroll: %v", sc)
	}
	if len(clocks) != 1 || !clocks[0].Instant {
		t.Fatalf("clock: %+v", clocks)
	}
	// "more" within 15 s repeats the scroll.
	if _, err := g.Run(context.Background(), "a bit more", ""); err != nil {
		t.Fatal(err)
	}
	sc = io.did("scroll")
	if len(sc) != 2 || sc[1]["dy"] != -3 {
		t.Fatalf("more: %v", sc)
	}
	// Typing goes through the same checks: it lands in the focused field.
	if _, err := g.Run(context.Background(), "type Hi Sam", ""); err != nil {
		t.Fatal(err)
	}
	if len(s.seen) != 0 {
		t.Fatal("model called")
	}
}

func TestPilotInstantGates(t *testing.T) {
	// close tab is risky enough to ask; the test agent answers "skip".
	tr := notesTree()
	tr.App, tr.BundleID = "Safari", "com.apple.Safari"
	io := &fakePilotIO{tree: tr}
	g, asked := newTestAgent(t, io, &scripted{}, PilotConfig{AskBefore: "every"})
	if _, err := g.Run(context.Background(), "close tab", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) == 0 || len(io.did("key")) != 0 {
		t.Fatalf("close tab with ask-every: asked %v, keys %v", *asked, io.did("key"))
	}
	// Never-touch apps refuse instant commands too.
	tr2 := notesTree()
	tr2.App, tr2.BundleID = "1Password", "com.1password.1password"
	io2 := &fakePilotIO{tree: tr2}
	g2, _ := newTestAgent(t, io2, &scripted{}, PilotConfig{NeverApps: []string{"1Password"}})
	if _, err := g2.Run(context.Background(), "paste", ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.did("key")) != 0 || len(io2.did("paste")) != 0 {
		t.Fatal("acted in a never-touch app")
	}
	// Clicking where the pointer is checks the same never list.
	if _, err := g2.Run(context.Background(), "click", ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.did("click")) != 0 {
		t.Fatal("clicked in a never-touch app")
	}
}

// ---------- streaming ----------

func TestPilotCallStreamOrder(t *testing.T) {
	var got []string
	s := newCallStream(func(c oaToolCall) bool { got = append(got, c.Function.Name+c.Function.Arguments); return true })
	d := func(i int, id, name, args string) []toolDelta {
		var td toolDelta
		td.Index, td.ID, td.Function.Name, td.Function.Arguments = i, id, name, args
		return []toolDelta{td}
	}
	s.add(d(0, "a", "click", `{"id":`))
	if len(got) != 0 {
		t.Fatal("fired before the arguments were whole")
	}
	s.add(d(0, "", "", `3}`))
	if len(got) != 1 || got[0] != `click{"id":3}` {
		t.Fatalf("first call: %v", got)
	}
	s.add(d(1, "b", "type_text", `{"text":"hi"`))
	if len(got) != 1 {
		t.Fatalf("ran a call before its arguments were whole: %v", got)
	}
	// A later call starting means the earlier one is finished.
	s.add(d(1, "", "", `}`))
	s.add(d(2, "c", "press_key", `{"keys":"return"}`))
	if len(got) != 3 || !strings.HasPrefix(got[1], "type_text") || !strings.HasPrefix(got[2], "press_key") {
		t.Fatalf("order: %v", got)
	}
	// Halting stops later calls.
	n := 0
	h := newCallStream(func(c oaToolCall) bool { n++; return false })
	h.add(d(0, "a", "click", `{"id":1}`))
	h.add(d(1, "b", "click", `{"id":2}`))
	h.flush(true)
	if n != 1 || !h.halted {
		t.Fatalf("halt: %d %v", n, h.halted)
	}
}

func sseServer(t *testing.T, chunks []string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

func TestPilotStreamTools(t *testing.T) {
	srv := sseServer(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"click","arguments":"{\"id\""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":2}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"done","arguments":"{\"summary\":\"ok\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	})
	defer srv.Close()
	c := NewChatService(func(string, any) {})
	ep := Endpoint{ID: "lm", Kind: "lmstudio", BaseURL: srv.URL}
	var at []time.Duration
	start := time.Now()
	turn, ttft, err := c.streamTools(context.Background(), ep, chatOptions{Model: "m"}, []oaMessage{{Role: "user", Content: "hi"}}, nil, func(oaToolCall) bool {
		at = append(at, time.Since(start))
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Calls) != 2 || turn.Calls[0].Function.Arguments != `{"id":2}` || turn.Calls[1].Function.Name != "done" {
		t.Fatalf("calls: %+v", turn.Calls)
	}
	if ttft <= 0 || len(at) != 2 {
		t.Fatalf("ttft %v, fired %v", ttft, at)
	}
	// A plain JSON reply (no stream support) says so, for the fallback.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"x"}}]}`)
	}))
	defer plain.Close()
	_, _, err = c.streamTools(context.Background(), Endpoint{Kind: "lmstudio", BaseURL: plain.URL}, chatOptions{}, nil, nil, nil)
	if !errors.Is(err, errNoStream) {
		t.Fatalf("plain: %v", err)
	}
}

func TestPilotAgentStreams(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("done", `{"summary":"fallback"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.cfg.Stream = true
	streamed := 0
	g.stream = func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool, onCall func(oaToolCall) bool) (modelTurn, time.Duration, error) {
		streamed++
		calls := []oaToolCall{call("click", `{"id":0}`).Calls[0], call("done", `{"summary":"Made a note"}`).Calls[0]}
		for _, c := range calls {
			if !onCall(c) {
				break
			}
		}
		return modelTurn{Calls: calls}, 10 * time.Millisecond, nil
	}
	var clocks []PilotClock
	g.stepClock = func(c PilotClock) { clocks = append(clocks, c) }
	sum, err := g.Run(context.Background(), "make a note", "")
	if err != nil || sum != "Made a note" {
		t.Fatalf("%q %v", sum, err)
	}
	if streamed != 1 || len(s.seen) != 0 {
		t.Fatalf("streamed %d, model %d", streamed, len(s.seen))
	}
	if len(io.did("press")) != 1 {
		t.Fatalf("press: %v", io.did("press"))
	}
	if len(clocks) == 0 || !clocks[0].Streamed || clocks[0].FirstMs != 10 {
		t.Fatalf("clocks: %+v", clocks)
	}

	// A stream that fails before acting falls back to the plain call.
	io2 := &fakePilotIO{tree: notesTree()}
	s2 := &scripted{turns: []modelTurn{call("done", `{"summary":"fallback"}`)}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	g2.cfg.Stream = true
	g2.stream = func(context.Context, []oaMessage, []ToolDef, bool, func(oaToolCall) bool) (modelTurn, time.Duration, error) {
		return modelTurn{}, 0, errors.New("boom")
	}
	if sum, err := g2.Run(context.Background(), "make a note", ""); err != nil || sum != "fallback" {
		t.Fatalf("fallback: %q %v", sum, err)
	}
}

// ---------- modes ----------

func TestPilotBackgroundMode(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("click_at", `{"x":500,"y":500}`),
		call("open_app", `{"name":"Safari"}`),
		call("click", `{"id":0}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.mode = modeBackground
	// The user is busy the whole time: background mode doesn't pause.
	g.lastActive = func() time.Time { return time.Now() }
	opened := false
	g.openApp = func(string) error { opened = true; return nil }
	if _, err := g.Run(context.Background(), "make a note", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("click")) != 0 || opened {
		t.Fatalf("background moved the pointer or switched apps: click %v, opened %v", io.did("click"), opened)
	}
	if len(io.did("press")) != 1 {
		t.Fatalf("element press should still work: %v", io.did("press"))
	}
	if !strings.Contains(fmt.Sprint(s.seen[1]), "background mode") {
		t.Fatal("model wasn't told why")
	}
}

func TestPilotDryRun(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("click", `{"id":5}`), // Delete: would normally ask
		call("type_text", `{"id":1,"text":"tacos"}`),
		call("done", `{"summary":"Planned it"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	g.mode = modeDryRun
	sum, err := g.Run(context.Background(), "delete the note", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(io.did("press")) != 0 || len(io.did("setText")) != 0 || len(io.did("type")) != 0 || len(*asked) != 0 {
		t.Fatalf("dry run acted: %v asked %v", io.calls, *asked)
	}
	if !strings.Contains(sum, "Planned it") || !strings.Contains(sum, "Delete") || !strings.Contains(sum, "tacos") {
		t.Fatalf("summary: %s", sum)
	}
}

func TestPilotModeNames(t *testing.T) {
	for in, want := range map[string]string{"": "", "drive": "", "Background": modeBackground, "dry run": modeDryRun, "dry-run": modeDryRun, "guide": modeGuide, "nonsense": ""} {
		if got := normalizePilotMode(in); got != want {
			t.Fatalf("%q: %q", in, got)
		}
	}
}

// ---------- extra tools ----------

func TestPilotWindowFrame(t *testing.T) {
	for pos, want := range map[string][4]float64{"left": {0, 0, 0.5, 1}, "top-right": {0.5, 0, 0.5, 0.5}, "full": {0, 0, 1, 1}} {
		x, y, w, h, err := windowFrame(pilotArgs{pilotArgsMore: pilotArgsMore{Position: pos}})
		if err != nil || [4]float64{x, y, w, h} != want {
			t.Fatalf("%s: %v %v %v %v %v", pos, x, y, w, h, err)
		}
	}
	_, _, w, _, err := windowFrame(pilotArgs{pilotArgsMore: pilotArgsMore{Position: "custom", Left: 0.8, Top: 0, Width: 0.5, Height: 0.5}})
	if err != nil || w > 0.2001 {
		t.Fatalf("custom clamps to the screen: %v %v", w, err)
	}
	if _, _, _, _, err := windowFrame(pilotArgs{pilotArgsMore: pilotArgsMore{Position: "sideways"}}); err == nil {
		t.Fatal("bad position accepted")
	}
}

func TestPilotExtraTools(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("press_key", `{"keys":"right","hold_ms":9000}`),
		call("arrange_window", `{"position":"left"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "hold right", ""); err != nil {
		t.Fatal(err)
	}
	h := io.did("keyHold")
	if len(h) != 1 || h[0]["ms"] != 5000 {
		t.Fatalf("hold clamps to 5 s: %v", h)
	}
	ar := io.did("arrange")
	if len(ar) != 1 || ar[0]["w"] != 0.5 || ar[0]["bundleId"] != "com.apple.Notes" {
		t.Fatalf("arrange: %v", ar)
	}
}

func TestPilotDrawAsks(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("look", `{}`),
		call("draw", `{"points":[[100,100],[200,200],[300,100]]}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{AskBefore: "every"})
	if _, err := g.Run(context.Background(), "draw a v", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("draw")) != 0 {
		t.Fatal("draw ran without approval (the test answers skip)")
	}
	io2 := &fakePilotIO{tree: notesTree()}
	s2 := &scripted{turns: []modelTurn{
		call("look", `{}`),
		call("draw", `{"points":[[100,100],[200,200],[300,100]]}`),
		call("done", `{"summary":"ok"}`),
	}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	if _, err := g2.Run(context.Background(), "draw a v", ""); err != nil {
		t.Fatal(err)
	}
	d := io2.did("draw")
	if len(d) != 1 || len(d[0]["points"].([][]float64)) != 3 {
		t.Fatalf("draw: %v", d)
	}
}

func TestPilotWatch(t *testing.T) {
	tr := notesTree()
	io := &fakePilotIO{tree: tr}
	s := &scripted{turns: []modelTurn{
		call("watch", `{"match":"Export finished","every":5,"minutes":1}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var slept []time.Duration
	g.sleepFn = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		io.mu.Lock()
		io.tree.Nodes = append(io.tree.Nodes, pilotNode{ID: 9, Role: "static text", Value: "Export finished"})
		io.mu.Unlock()
		return nil
	}
	if _, err := g.Run(context.Background(), "wait for the export", ""); err != nil {
		t.Fatal(err)
	}
	if len(slept) != 1 || slept[0] != 5*time.Second {
		t.Fatalf("slept %v", slept)
	}
	if !strings.Contains(fmt.Sprint(s.seen[1]), "Export finished") {
		t.Fatal("watch result missing")
	}
}

func TestPilotRemember(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("remember", `{"preference":"Use Apple Mail for email"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var saved []string
	g.remember = func(p string) error { saved = append(saved, p); return nil }
	g.prefs = []string{"Write in British English"}
	if _, err := g.Run(context.Background(), "from now on use Apple Mail", ""); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != "Use Apple Mail for email" {
		t.Fatalf("saved %v", saved)
	}
	if !strings.Contains(fmt.Sprint(s.seen[0][0].Content), "British English") {
		t.Fatal("preferences not in the system prompt")
	}
	// Without a store the tool isn't offered.
	s2 := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, s2, PilotConfig{})
	g2.Run(context.Background(), "x y z", "")
	for _, td := range s2.tools[0] {
		if td.Name == "remember" {
			t.Fatal("remember offered with nowhere to save")
		}
	}
}

func TestPilotCleanPreferences(t *testing.T) {
	in := []string{" a ", "A", "", strings.Repeat("x", 400)}
	for i := 0; i < 60; i++ {
		in = append(in, fmt.Sprintf("p%d", i))
	}
	out := cleanPreferences(in)
	if len(out) != 50 || out[len(out)-1] != "p59" {
		t.Fatalf("%d %v", len(out), out[len(out)-1])
	}
	for _, p := range out {
		if len(p) > 300 || p == "" {
			t.Fatalf("bad %q", p)
		}
	}
}

func TestPilotFinalCheck(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("click", `{"id":0}`), call("click", `{"id":7}`), call("click", `{"id":1}`), call("click", `{"id":2}`),
		call("done", `{"summary":"first"}`),
		call("done", `{"summary":"second"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.finalCheck = true
	sum, err := g.Run(context.Background(), "do four things", "")
	if err != nil || sum != "second" {
		t.Fatalf("%q %v", sum, err)
	}
	// Short tasks end at once.
	s2 := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"quick"}`)}}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, s2, PilotConfig{})
	g2.finalCheck = true
	if sum, _ := g2.Run(context.Background(), "one thing", ""); sum != "quick" {
		t.Fatalf("short: %q", sum)
	}
}

// ---------- step clocks ----------

func TestPilotClockFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	appendClock(p, PilotClock{Task: "a", Step: 1, ModelMs: 900, Tools: []string{"click"}})
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"modelMs":900`) || strings.Count(string(b), "\n") != 1 {
		t.Fatalf("%s", b)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	big := make([]byte, 5<<20+10)
	os.WriteFile(p, big, 0o600)
	appendClock(p, PilotClock{Task: "b", Step: 1})
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatal("not rotated")
	}
	if st, _ := os.Stat(p); st.Size() > 1000 {
		t.Fatalf("new file size %d", st.Size())
	}
	txt := clockText([]PilotClock{{Step: 1, ModelMs: 900, Tools: []string{"click"}}})
	if !strings.Contains(txt, "900") || !strings.Contains(txt, "click") {
		t.Fatal(txt)
	}
}

// ---------- workflows ----------

func TestPilotRecordAndReplay(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("click", `{"id":0}`),
		call("type_text", `{"id":1,"text":"tacos"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "search tacos", ""); err != nil {
		t.Fatal(err)
	}
	if len(g.actions) != 2 || g.actions[0].Target == nil || g.actions[0].Target.Label != "New Note" {
		t.Fatalf("actions: %+v", g.actions)
	}
	if strings.Contains(string(g.actions[1].Args), `"id"`) || g.actions[1].Target.Label != "Search" {
		t.Fatalf("ids kept: %s %+v", g.actions[1].Args, g.actions[1].Target)
	}

	// Replay against a tree where the ids moved, with a placeholder.
	wf := PilotWorkflow{Name: "search", Task: "search tacos", Steps: append([]PilotAction{}, g.actions...)}
	wf.Steps[1].Args = json.RawMessage(`{"text":"{dish}"}`)
	wf.Placeholders = workflowPlaceholders(wf.Steps)
	if len(wf.Placeholders) != 1 || wf.Placeholders[0] != "dish" {
		t.Fatalf("placeholders %v", wf.Placeholders)
	}
	moved := notesTree()
	extra := []pilotNode{{Role: "button", Label: "Back"}, {Role: "button", Label: "Forward"}}
	moved.Nodes = append(extra, moved.Nodes...)
	for i := range moved.Nodes {
		moved.Nodes[i].ID = i
	}
	io2 := &fakePilotIO{tree: moved}
	g2, _ := newTestAgent(t, io2, &scripted{}, PilotConfig{})
	sum, err := g2.replay(context.Background(), wf, map[string]string{"Dish": `pad "thai"`})
	if err != nil || !strings.Contains(sum, "search") {
		t.Fatalf("%q %v", sum, err)
	}
	if p := io2.did("press"); len(p) != 1 || p[0]["id"] != 2 {
		t.Fatalf("press %v", p)
	}
	st := io2.did("setText")
	if len(st) != 1 || st[0]["id"] != 3 || st[0]["text"] != `pad "thai"` {
		t.Fatalf("setText %v", st)
	}

	// A step whose element is gone hands over to the model.
	gone := notesTree()
	gone.Nodes = gone.Nodes[1:]
	io3 := &fakePilotIO{tree: gone}
	g3, _ := newTestAgent(t, io3, &scripted{}, PilotConfig{})
	g3.sleepFn = func(context.Context, time.Duration) error { return nil }
	_, err = g3.replay(context.Background(), wf, map[string]string{"dish": "x"})
	var ho *errReplayHandOver
	if !errors.As(err, &ho) || ho.done != 0 {
		t.Fatalf("hand over: %v", err)
	}
	if task := handOverTask(wf, ho); !strings.Contains(task, "search tacos") || !strings.Contains(task, "click") {
		t.Fatalf("task: %s", task)
	}
}

func TestPilotMatchWorkflow(t *testing.T) {
	list := []PilotWorkflow{{ID: "1", Name: "Weekly report"}, {ID: "2", Name: "invoice"}}
	wf, vals, ok := matchWorkflow("run workflow invoice with client = Acme, amount is 40", list)
	if !ok || wf.ID != "2" || vals["client"] != "Acme" || vals["amount"] != "40" {
		t.Fatalf("%v %v %v", wf, vals, ok)
	}
	if wf, _, ok := matchWorkflow("Run the weekly report workflow", list); !ok || wf.ID != "1" {
		t.Fatalf("%v %v", wf, ok)
	}
	if _, _, ok := matchWorkflow("run to the store", list); ok {
		t.Fatal("matched a plain task")
	}
}

// ---------- MCP ----------

type fakePilotBackend struct {
	fakeBackend
	mu    sync.Mutex
	acted []string
}

func (f *fakePilotBackend) PilotMCPObserve(ctx context.Context, shot bool) (string, []byte, error) {
	if shot {
		return "[0] button \"OK\"", []byte{0xff, 0xd8}, nil
	}
	return "[0] button \"OK\"", nil, nil
}
func (f *fakePilotBackend) PilotMCPRun(text, mode string) (string, error) { return "task1", nil }
func (f *fakePilotBackend) PilotMCPStatus(id string) (string, error)      { return "running: x", nil }
func (f *fakePilotBackend) PilotMCPStop()                                 {}
func (f *fakePilotBackend) PilotMCPAct(ctx context.Context, tool string, args map[string]any) (string, error) {
	f.mu.Lock()
	f.acted = append(f.acted, tool)
	f.mu.Unlock()
	return "Done.", nil
}
func (f *fakePilotBackend) PilotMCPSetMode(string) error { return nil }

func TestPilotMCPTools(t *testing.T) {
	up := upstreamModel(t)
	defer up.Close()
	b := &fakePilotBackend{fakeBackend: fakeBackend{st: Settings{Endpoints: []Endpoint{{ID: "ds4", Name: "ds4", BaseURL: up.URL}}, ActiveEndpoint: "ds4", Pilot: PilotConfig{Enabled: true}}}}
	s := NewAPIServer(b)
	cfg := APIConfig{Enabled: true, Port: 18697, Token: "tok", MCPEnabled: true}
	b.st.API = cfg
	if err := s.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := "http://127.0.0.1:18697/mcp"
	hdr := map[string]string{"Accept": "application/json, text/event-stream"}
	_, body := doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, hdr)
	if strings.Contains(body, "pilot_") {
		t.Fatal("pilot tools listed while off")
	}
	_, body = doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"pilot_act","arguments":{"tool":"click","args":{"id":1}}}}`, hdr)
	if !strings.Contains(body, "isn't available") || len(b.acted) != 0 {
		t.Fatalf("pilot_act while off: %s", body)
	}

	cfg.AllowPilot = true
	b.st.API = cfg
	if err := s.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	_, body = doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, hdr)
	for _, n := range []string{"pilot_observe", "pilot_run_task", "pilot_task_status", "pilot_stop", "pilot_act", "pilot_set_mode"} {
		if !strings.Contains(body, n) {
			t.Fatalf("%s missing: %s", n, body)
		}
	}
	_, body = doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"pilot_observe","arguments":{"screenshot":true}}}`, hdr)
	if !strings.Contains(body, `"type":"image"`) || !strings.Contains(body, "image/jpeg") {
		t.Fatalf("observe: %s", body)
	}
	_, body = doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"pilot_act","arguments":{"tool":"click","args":{"id":1}}}}`, hdr)
	if len(b.acted) != 1 || !strings.Contains(body, "Done.") {
		t.Fatalf("act: %s", body)
	}
	// With Pilot itself off, nothing is offered.
	b.st.Pilot.Enabled = false
	_, body = doReq(t, "POST", base, "tok", `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`, hdr)
	if strings.Contains(body, "pilot_") {
		t.Fatal("listed with Pilot off")
	}
}

func TestPilotMCPActAllowed(t *testing.T) {
	for _, ok := range []string{"click", "type_text", "press_key", "open_app"} {
		if !mcpActAllowed(ok) {
			t.Fatalf("%s refused", ok)
		}
	}
	for _, no := range []string{"done", "ask_user", "remember", "watch", "nonsense"} {
		if mcpActAllowed(no) {
			t.Fatalf("%s allowed", no)
		}
	}
}

// Quick open runs without the model; in dry run and background mode it must
// leave opening to the model so the mode's rules apply (seen live: dry run
// opened TextEdit).
func TestPilotQuickOpenRespectsMode(t *testing.T) {
	for _, mode := range []string{modeDryRun, modeBackground} {
		io := &fakePilotIO{tree: notesTree()}
		s := &scripted{turns: []modelTurn{call("done", `{"summary":"Planned it"}`)}}
		g, _ := newTestAgent(t, io, s, PilotConfig{})
		g.mode = mode
		opened := false
		g.openApp = func(string) error { opened = true; return nil }
		if _, err := g.Run(context.Background(), "open TextEdit", ""); err != nil {
			t.Fatal(err)
		}
		if opened {
			t.Fatalf("%s: quick open opened the app", mode)
		}
	}
}

func TestPilotPointsNeedFreshScreenshot(t *testing.T) {
	g := &pilotAgent{shot: &pilotShot{Display: []int{0, 0, 1000, 800}, Width: 1000, Height: 800}}
	if _, _, err := g.pointOf(nil, 100, 100); err == nil {
		t.Fatal("blind grid point was accepted")
	}
	g.shotFresh = true
	if _, _, err := g.pointOf(nil, 100, 100); err != nil {
		t.Fatal(err)
	}
}

func TestPilotRibbonStylingGoesToFormatCells(t *testing.T) {
	g := &pilotAgent{tree: &pilotTree{App: "Microsoft Excel", BundleID: "com.microsoft.Excel", Nodes: []pilotNode{
		{ID: 0, Role: "check box", Label: "Bold"}, {ID: 1, Role: "menu button", Label: "Font Color"}, {ID: 2, Role: "button", Label: "Save"},
	}}}
	for id, want := range map[int]bool{0: true, 1: true, 2: false} {
		id := id
		got := g.neverRefusal("click", pilotArgs{ID: &id}) != ""
		if got != want {
			t.Fatalf("element %d: refused %v", id, got)
		}
	}
	g.tree.BundleID = "com.apple.TextEdit"
	zero := 0
	if g.neverRefusal("click", pilotArgs{ID: &zero}) != "" {
		t.Fatal("Bold refused outside a spreadsheet")
	}
}

func TestPilotRecheckRefusesChangedTarget(t *testing.T) {
	for answer, wantPress := range map[string]bool{
		`{"gone":true}`:                                              false,
		`{"role":"button","label":"Delete all"}`:                     false,
		`{"role":"button","label":"New Note","frame":[10,10,50,20]}`: true,
	} {
		io := &fakePilotIO{tree: notesTree(), recheck: answer}
		s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
		g, _ := newTestAgent(t, io, s, PilotConfig{})
		if _, err := g.Run(context.Background(), "make a note", ""); err != nil {
			t.Fatal(err)
		}
		if got := len(io.did("press")) > 0; got != wantPress {
			t.Fatalf("%s: pressed %v", answer, got)
		}
	}
}

func TestPilotDoneNeedsProof(t *testing.T) {
	// The click leaves the screen as it was, so the first done is sent back.
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("click", `{"id":0}`),
		call("done", `{"summary":"first"}`),
		call("done", `{"summary":"second"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.doneProof = true
	sum, err := g.Run(context.Background(), "make a note", "")
	if err != nil {
		t.Fatal(err)
	}
	if sum != "second" {
		t.Fatalf("done accepted without a look: %q", sum)
	}
}

func TestPilotHandsBackAfterRefusedTurns(t *testing.T) {
	// Element 4 is a password field: every try is refused.
	io := &fakePilotIO{tree: notesTree()}
	var turns []modelTurn
	for i := 0; i < 3; i++ {
		turns = append(turns, call("type_text", fmt.Sprintf(`{"id":4,"text":"secret%d"}`, i)))
	}
	turns = append(turns, call("done", `{"summary":"gave up"}`))
	s := &scripted{turns: turns}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	_ = asked
	_, _ = g.Run(context.Background(), "log in", "")
	// The test agent answers a hand-back with "it's done", which goes to the
	// model as the user's instruction.
	if !strings.Contains(fmt.Sprint(s.seen), "it's done") {
		t.Fatal("no hand-back after three refused turns")
	}
}

func TestPilotSmallModelChoice(t *testing.T) {
	for _, c := range []struct {
		ram   int64
		kind  string
		model string
	}{
		{8 << 30, "lmstudio", "qwen/qwen3-vl-2b"},
		{128 << 30, "lmstudio", "qwen/qwen3-vl-4b"},
		{8 << 30, "ollama", "qwen3-vl:2b"},
		{32 << 30, "ollama", "qwen3-vl:4b"},
	} {
		if _, m, _ := smallModelFor(c.ram, c.kind); m != c.model {
			t.Fatalf("%d %s: %s", c.ram>>30, c.kind, m)
		}
	}
}

func TestLmsPercent(t *testing.T) {
	if p, ok := lmsPercent("Downloading qwen/qwen3-vl-4b [=====>   ] 45.5% 1.2 GB/2.9 GB"); !ok || p != 45.5 {
		t.Fatal(p, ok)
	}
	if _, ok := lmsPercent("Resolving model"); ok {
		t.Fatal("no percent expected")
	}
}

func TestFirstCallIgnoresTextAfterJSON(t *testing.T) {
	c, ok := firstCall(modelTurn{Content: "{\"name\":\"click\",\"arguments\":{\"id\":3}}\nThat should open it."})
	if !ok || c.Function.Name != "click" || !strings.Contains(c.Function.Arguments, "3") {
		t.Fatal(c, ok)
	}
}

func TestPostChatDropsRejectedField(t *testing.T) {
	var seen []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		seen = append(seen, b)
		if _, ok := b["reasoning_effort"]; ok {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"Unrecognized request argument supplied: reasoning_effort"}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi"}}]}`))
	}))
	defer srv.Close()
	resp, err := postChat(context.Background(), http.DefaultClient, Endpoint{BaseURL: srv.URL}, map[string]any{"model": "m", "reasoning_effort": "none"}, false)
	if err != nil || resp.StatusCode != 200 || len(seen) != 2 {
		t.Fatal(err, len(seen))
	}
	resp.Body.Close()
}
