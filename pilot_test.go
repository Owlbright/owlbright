package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePilotIO struct {
	mu      sync.Mutex
	tree    pilotTree
	shot    string
	calls   []string
	args    []map[string]any
	fail    map[string]string
	front   int
	focus   string // JSON answer for "focused"
	filled  string // answer for "filledCells", like "3|Budget"
	note    string // answer for "appendNote": ok|name, none or many
	recheck string // JSON answer for "recheck"
	// answers gives fixed JSON answers by command (settle, patch, ownerAt...).
	answers map[string]string
}

func (f *fakePilotIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, cmd)
	f.args = append(f.args, args)
	if msg, ok := f.fail[cmd]; ok {
		return nil, errors.New(msg)
	}
	if a, ok := f.answers[cmd]; ok {
		return json.RawMessage(a), nil
	}
	switch cmd {
	case "tree":
		b, _ := json.Marshal(f.tree)
		return b, nil
	case "screenshot":
		p, _ := args["path"].(string)
		_ = os.WriteFile(p, []byte("jpegbytes"), 0o600)
		return json.Marshal(pilotShot{Path: p, Width: 1280, Height: 831, Display: []int{0, 0, 1512, 982}})
	case "focused":
		if f.focus != "" {
			return json.RawMessage(f.focus), nil
		}
	case "elementAt":
		return json.RawMessage(`{"label":"Send"}`), nil
	case "recheck":
		if f.recheck != "" {
			return json.RawMessage(f.recheck), nil
		}
	case "filledCells":
		b, _ := json.Marshal(map[string]string{"result": f.filled})
		return b, nil
	case "appendNote":
		b, _ := json.Marshal(map[string]string{"result": f.note})
		return b, nil
	case "frontmost":
		f.front++
		return json.RawMessage(fmt.Sprintf(`{"bundleId":"x","pid":%d}`, f.front)), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakePilotIO) did(cmd string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for i, c := range f.calls {
		if c == cmd {
			out = append(out, f.args[i])
		}
	}
	return out
}

func call(name, args string) modelTurn {
	return modelTurn{Calls: []oaToolCall{{ID: "c" + name, Type: "function", Function: oaFunction{Name: name, Arguments: args}}}}
}

// scripted returns the turns in order and records what the model was sent.
type scripted struct {
	turns  []modelTurn
	seen   [][]oaMessage
	strong []bool
	tools  [][]ToolDef
	before func(i int) // runs before answering turn i
}

func (s *scripted) model(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool) (modelTurn, error) {
	cp := make([]oaMessage, len(msgs))
	copy(cp, msgs)
	s.seen = append(s.seen, cp)
	s.strong = append(s.strong, strong)
	s.tools = append(s.tools, tools)
	if s.before != nil {
		s.before(len(s.seen) - 1)
	}
	if len(s.seen) > len(s.turns) {
		return modelTurn{}, errors.New("script ran out")
	}
	return s.turns[len(s.seen)-1], nil
}

func newTestAgent(t *testing.T, io pilotIO, s *scripted, cfg PilotConfig) (*pilotAgent, *[]string) {
	t.Helper()
	var asked []string
	g := &pilotAgent{
		io: io, cfg: normalizePilot(cfg), model: s.model,
		approve: func(ctx context.Context, q, app string) (string, error) { asked = append(asked, q); return "skip", nil },
		askUser: func(ctx context.Context, q string) (string, error) { return "it's done", nil },
		openApp: func(string) error { return nil }, openURL: func(string) error { return nil },
		shotPath: filepath.Join(t.TempDir(), "s.jpg"), settle: time.Millisecond, selfID: selfBundleID,
	}
	return g, &asked
}

func notesTree() pilotTree {
	return pilotTree{App: "Notes", BundleID: "com.apple.Notes", Window: "Notes", Nodes: []pilotNode{
		{ID: 0, Role: "button", Label: "New Note"}, {ID: 1, Role: "search field", Placeholder: "Search"},
		{ID: 2, Role: "text area", Value: "hello"}, {ID: 3, Role: "button", Label: "Share"},
		{ID: 4, Role: "password field", Secure: true}, {ID: 5, Role: "button", Label: "Delete"},
		{ID: 6, Role: "static text", Value: "Today"}, {ID: 7, Role: "button", Label: "Bold"},
	}}
}

func TestPilotClickThenDone(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"Made a note"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	sum, err := g.Run(context.Background(), "make a note", "")
	if err != nil || sum != "Made a note" {
		t.Fatalf("got %q, %v", sum, err)
	}
	if p := io.did("press"); len(p) != 1 || p[0]["id"] != 0 {
		t.Fatalf("press calls: %v", p)
	}
	if len(*asked) != 0 {
		t.Fatalf("asked for a safe click: %v", *asked)
	}
	first := s.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(first, "Task: make a note") || !strings.Contains(first, `[0] button "New Note"`) {
		t.Fatalf("first observation: %s", first)
	}
	// With a full element list, no screenshot is needed (auto mode).
	if n := len(s.seen[0][1].Content.([]any)); n != 1 {
		t.Fatalf("first observation parts = %d, want text only", n)
	}
	last := s.seen[1][len(s.seen[1])-1].Content.([]any)
	if len(last) != 1 {
		t.Fatalf("second observation should have no screenshot")
	}
	// The screen didn't change, so the second look is one line and the
	// first, full element list stays as the one it refers to.
	if !isFullObservation(s.seen[1][1].Content.([]any)) {
		t.Fatalf("the full element list was dropped: %#v", s.seen[1][1].Content)
	}
	if text := last[0].(map[string]any)["text"].(string); !strings.Contains(text, "hasn't changed") {
		t.Fatalf("unchanged screen resent: %s", text)
	}
}

func TestPilotAsksBeforeRiskyAndRespectsSkip(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click", `{"id":5}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0], "Delete") {
		t.Fatalf("asked: %v", *asked)
	}
	if len(io.did("press")) != 0 {
		t.Fatal("pressed Delete after the user skipped it")
	}
	toolMsg := s.seen[1][len(s.seen[1])-2]
	if toolMsg.Role != "tool" || !strings.Contains(toolMsg.Content.(string), "said no") {
		t.Fatalf("tool result: %#v", toolMsg)
	}
}

func TestPilotNeverTypesPasswords(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("type_text", `{"id":4,"text":"hunter2"}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{AskBefore: "every"})
	if _, err := g.Run(context.Background(), "log in", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("setText"))+len(io.did("type")) != 0 {
		t.Fatal("typed into a password field")
	}
	if len(*asked) != 0 {
		t.Fatal("offered to approve typing a password")
	}
	// Typing where the cursor is, while a password field has focus, is refused too.
	tr := notesTree()
	four := 4
	tr.Focused = &four
	io2 := &fakePilotIO{tree: tr}
	s2 := &scripted{turns: []modelTurn{call("type_text", `{"text":"hunter2"}`), call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	_, _ = g2.Run(context.Background(), "log in", "")
	if len(io2.did("type")) != 0 {
		t.Fatal("typed into a focused password field")
	}
}

func TestPilotRiskRules(t *testing.T) {
	g := &pilotAgent{cfg: normalizePilot(PilotConfig{}), tree: &pilotTree{App: "Messages", Nodes: notesTree().Nodes}}
	id := func(i int) *int { return &i }
	cases := []struct {
		name string
		a    pilotArgs
		want bool
	}{
		{"click", pilotArgs{ID: id(0)}, true}, // Messages asks before every click
		{"click", pilotArgs{ID: id(3)}, true}, // Share
		{"type_text", pilotArgs{Text: "hi", Submit: true}, true},
		{"type_text", pilotArgs{Text: "hi"}, true},
		{"press_key", pilotArgs{Keys: "Return"}, true},
		{"press_key", pilotArgs{Keys: "Command+Delete"}, true},
		{"press_key", pilotArgs{Keys: "cmd+n"}, true},
		{"open_app", pilotArgs{Name: "Mail"}, false},
		{"look", pilotArgs{}, false},
	}
	for _, c := range cases {
		if got := g.needsApproval(c.name, c.a); got != c.want {
			t.Errorf("%s %+v: got %v", c.name, c.a, got)
		}
	}
	g.tree.App = "Notes"
	if g.needsApproval("press_key", pilotArgs{Keys: "return"}) || g.needsApproval("click", pilotArgs{ID: id(0)}) ||
		g.needsApproval("press_key", pilotArgs{Keys: "cmd+n"}) || g.needsApproval("type_text", pilotArgs{Text: "hi"}) {
		t.Error("ordinary actions in Notes shouldn't ask")
	}
	if !g.needsApproval("click", pilotArgs{ID: id(3)}) {
		t.Error("Share in Notes should ask")
	}
	g.tree.App, g.tree.Window = "Safari", "Chase Online Banking"
	if !g.needsApproval("click", pilotArgs{ID: id(0)}) {
		t.Error("banking pages should ask before every click")
	}
	if g.needsApproval("scroll", pilotArgs{Direction: "down"}) {
		t.Error("scrolling a bank page shouldn't ask")
	}
	g.tree.Window = "Notes"
	g.cfg.AskBefore = "every"
	if !g.needsApproval("click", pilotArgs{ID: id(0)}) || g.needsApproval("done", pilotArgs{}) {
		t.Error("every mode")
	}
}

func TestPilotClickAtGrid(t *testing.T) {
	io := &fakePilotIO{tree: pilotTree{App: "Figma"}}
	s := &scripted{turns: []modelTurn{call("click_at", `{"x":500,"y":250}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	// elementAt says "Send", so it asked and the fake answered skip.
	if len(*asked) != 1 {
		t.Fatalf("asked %v", *asked)
	}
	g.shot = &pilotShot{Width: 1280, Height: 831, Display: []int{100, 50, 1512, 982}}
	x, y, ok := g.toScreen(500, 250)
	if !ok || x != 100+756 || y != 50+245.5 {
		t.Fatalf("grid: %v %v", x, y)
	}
	// Pixel answers (over 1000) are read as screenshot pixels.
	x, _, _ = g.toScreen(1280, 10)
	if x != 100+1512 {
		t.Fatalf("pixels: %v", x)
	}
	io2 := &fakePilotIO{tree: pilotTree{App: "Figma"}}
	io2.fail = map[string]string{"elementAt": "nothing"}
	s2 := &scripted{turns: []modelTurn{call("click_at", `{"x":10,"y":10,"double":true}`), call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	_, _ = g2.Run(context.Background(), "x", "")
	c := io2.did("click")
	if len(c) != 1 || c[0]["count"] != 2 {
		t.Fatalf("click: %v", c)
	}
}

func TestPilotReadsCallsWrittenAsText(t *testing.T) {
	cases := map[string]string{
		`<think>hmm</think><tool_call>{"name":"done","arguments":{"summary":"ok"}}</tool_call>`: "done",
		"```json\n{\"name\":\"click\",\"arguments\":{\"id\":3}}\n```":                           "click",
		`{"tool":"press_key","args":{"keys":"cmd+n"}}`:                                          "press_key",
		`{"name":"look","arguments":"{}"}`:                                                      "look",
	}
	for text, want := range cases {
		c, ok := firstCall(modelTurn{Content: text})
		if !ok || c.Function.Name != want || !json.Valid([]byte(c.Function.Arguments)) {
			t.Errorf("%q: %v %+v", text, ok, c)
		}
	}
	if _, ok := firstCall(modelTurn{Content: "I will click the button."}); ok {
		t.Error("read plain text as a call")
	}
}

func TestPilotNudgesThenGivesUp(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{{Content: "hello"}, {Content: "still talking"}, {Content: "All set."}}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	sum, err := g.Run(context.Background(), "x", "")
	if err != nil || sum != "All set." {
		t.Fatalf("%q %v", sum, err)
	}
}

func TestPilotStopsWhenCancelled(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	ctx, cancel := context.WithCancel(context.Background())
	s := &scripted{}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.model = func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool) (modelTurn, error) {
		cancel()
		return call("wait", `{"seconds":5}`), nil
	}
	start := time.Now()
	_, err := g.Run(ctx, "x", "")
	if !errors.Is(err, errPilotStopped) || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestPilotStepLimitAndRepeats(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	var turns []modelTurn
	for i := 0; i < 5; i++ {
		turns = append(turns, call("press_key", `{"keys":"down"}`))
	}
	s := &scripted{turns: turns}
	g, _ := newTestAgent(t, io, s, PilotConfig{MaxSteps: 4})
	_, err := g.Run(context.Background(), "x", "")
	if err == nil || !strings.Contains(err.Error(), "4 steps") {
		t.Fatalf("err %v", err)
	}
	last := s.seen[3]
	tool := last[len(last)-2]
	if !strings.Contains(tool.Content.(string), "more than once") {
		t.Fatalf("no repeat warning: %v", tool.Content)
	}
}

func TestPilotAccessibilityMissing(t *testing.T) {
	io := &fakePilotIO{fail: map[string]string{"tree": "Owlbright doesn't have Accessibility permission. Turn it on"}}
	g, _ := newTestAgent(t, io, &scripted{}, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err == nil || !strings.Contains(err.Error(), "Accessibility") {
		t.Fatalf("err %v", err)
	}
}

func TestPilotOpenURLOnlyWeb(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	var opened []string
	s := &scripted{turns: []modelTurn{call("open_url", `{"url":"file:///etc/passwd"}`), call("open_url", `{"url":"example.com"}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.openURL = func(u string) error { opened = append(opened, u); return nil }
	_, _ = g.Run(context.Background(), "x", "")
	if len(opened) != 1 || opened[0] != "https://example.com" {
		t.Fatalf("opened %v", opened)
	}
}

func TestCompleteToolsParsesCalls(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		fmt.Fprint(w, `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"x","type":"function","function":{"name":"click","arguments":"{\"id\":2}"}}]}}]}`)
	}))
	defer srv.Close()
	c := NewChatService(func(string, any) {})
	turn, err := c.completeTools(context.Background(), Endpoint{BaseURL: srv.URL}, chatOptions{Model: "m", Thinking: "off", Kind: "lmstudio"},
		[]oaMessage{{Role: "user", Content: strp("hi")}}, pilotToolDefs())
	if err != nil || len(turn.Calls) != 1 || turn.Calls[0].Function.Name != "click" {
		t.Fatalf("%+v %v", turn, err)
	}
	tools, _ := body["tools"].([]any)
	if len(tools) != len(pilotToolDefs()) || body["reasoning_effort"] != "none" {
		t.Fatalf("body: tools=%d effort=%v", len(tools), body["reasoning_effort"])
	}
	for _, d := range pilotToolDefs() {
		if !json.Valid(d.Parameters) {
			t.Errorf("%s parameters aren't valid JSON", d.Name)
		}
	}
}

func TestPilotHelperProtocol(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "helper.sh")
	// A stand-in helper: announces itself, answers ping, fails "bad", and
	// sends a submit event when asked.
	_ = os.WriteFile(script, []byte(`#!/bin/sh
echo '{"event":"ready"}'
while IFS= read -r line; do
  id=$(echo "$line" | sed 's/.*"id":\([0-9]*\).*/\1/')
  case "$line" in
    *'"cmd":"bad"'*) echo "{\"id\":$id,\"ok\":false,\"error\":\"nope\"}" ;;
    *'"cmd":"emit"'*) echo '{"event":"submit","text":"open notes"}'; echo "{\"id\":$id,\"ok\":true,\"result\":{}}" ;;
    *'"cmd":"slow"'*) sleep 5 ;;
    *) echo "{\"id\":$id,\"ok\":true,\"result\":{\"accessibility\":true}}" ;;
  esac
done
`), 0o755)
	events := make(chan helperEvent, 4)
	h, err := startPilotHelper(script, "", "en", func(e helperEvent) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	raw, err := h.Call(context.Background(), "ping", nil)
	if err != nil || !strings.Contains(string(raw), "accessibility") {
		t.Fatalf("%s %v", raw, err)
	}
	if _, err := h.Call(context.Background(), "bad", nil); err == nil || err.Error() != "nope" {
		t.Fatalf("bad: %v", err)
	}
	if _, err := h.Call(context.Background(), "emit", nil); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		select {
		case e := <-events:
			got[e.Event] = e.Text
		case <-time.After(3 * time.Second):
			t.Fatal("no event")
		}
	}
	if _, ok := got["ready"]; !ok || got["submit"] != "open notes" {
		t.Fatalf("events %v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := h.Call(ctx, "slow", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow: %v", err)
	}
	h.Close()
	if _, err := h.Call(context.Background(), "ping", nil); err == nil {
		t.Fatal("call after close worked")
	}
}

func TestPilotDefaults(t *testing.T) {
	p := normalizePilot(PilotConfig{})
	if p.MaxSteps != 200 || p.Screenshots != "auto" || p.AskBefore != "risky" || p.Thinking != "off" {
		t.Fatalf("%+v", p)
	}
	st := normalizeSettings(Settings{Version: 4})
	if st.Pilot.MaxSteps != 200 || !st.Pilot.Enabled || !st.Pilot.HandsFree || !st.Pilot.ShowMarker || st.Pilot.FastModel != "auto" {
		t.Fatalf("old settings didn't get Pilot defaults: %+v", st.Pilot)
	}
	d := DefaultSettings()
	if !d.Pilot.Enabled || !d.Pilot.HandsFree {
		t.Fatalf("defaults: %+v", d.Pilot)
	}
	// Turning things off sticks after the upgrade.
	st.Pilot.HandsFree = false
	if normalizeSettings(st).Pilot.HandsFree {
		t.Fatal("hands-free came back on")
	}
}

func calls(cs ...[2]string) modelTurn {
	var t modelTurn
	for i, c := range cs {
		t.Calls = append(t.Calls, oaToolCall{ID: fmt.Sprintf("b%d", i), Type: "function", Function: oaFunction{Name: c[0], Arguments: c[1]}})
	}
	return t
}

func TestPilotRunsSeveralActionsPerTurn(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		calls([2]string{"click", `{"id":1}`}, [2]string{"type_text", `{"text":"tacos","submit":true}`}),
		call("done", `{"summary":"searched"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("press")) != 1 || len(io.did("type")) != 1 || len(io.did("key")) != 1 {
		t.Fatalf("calls: %v", io.calls)
	}
	// Each call gets its own tool answer.
	m := s.seen[1]
	if m[len(m)-2].Role != "tool" || m[len(m)-3].Role != "tool" || m[len(m)-4].Role != "assistant" || len(m[len(m)-4].ToolCalls) != 2 {
		t.Fatalf("history: %+v", m[len(m)-4:])
	}
}

func TestPilotBatchStopsAfterAFailure(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		calls([2]string{"click", `{"id":99}`}, [2]string{"type_text", `{"text":"x"}`}),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{FastModel: "small"})
	_, _ = g.Run(context.Background(), "x", "")
	if len(io.did("type")) != 0 {
		t.Fatal("kept going after a failed action")
	}
	if s.strong[0] || !s.strong[1] {
		t.Fatalf("strong model use: %v (want fast first, strong after the mistake)", s.strong)
	}
}

func TestPilotTakesInstructionsMidTask(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	var inbox []string
	s := &scripted{turns: []modelTurn{call("press_key", `{"keys":"cmd+n"}`), call("done", `{"summary":"ok"}`)}}
	s.before = func(i int) {
		if i == 0 {
			inbox = append(inbox, "use Safari instead")
		}
	}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.inbox = func() []string { out := inbox; inbox = nil; return out }
	// The message arrives while the model is thinking, so its first plan is
	// thrown away and the next observation carries the new instruction.
	s.turns = []modelTurn{call("press_key", `{"keys":"cmd+n"}`), call("done", `{"summary":"ok"}`)}
	if _, err := g.Run(context.Background(), "make a note", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("key")) != 0 {
		t.Fatal("acted on a plan made before the user's new instruction")
	}
	last := s.seen[1][len(s.seen[1])-1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(last, "The user just told you: use Safari instead") || !strings.Contains(last, "Task: make a note") {
		t.Fatalf("observation: %s", last)
	}
}

func TestPilotStepsAsideWhenUserActs(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	var active time.Time
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	s.before = func(i int) {
		if i == 0 {
			active = time.Now() // the user clicks while the model thinks
		}
	}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.quiet = 50 * time.Millisecond
	g.lastActive = func() time.Time { return active }
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(io.did("press")); n != 1 {
		t.Fatalf("pressed %d times, want once (the plan made during the user's click is dropped)", n)
	}
	if len(s.seen) != 3 {
		t.Fatalf("model calls %d", len(s.seen))
	}
}

func TestPilotShowsMarkerAndAllowAll(t *testing.T) {
	tr := notesTree()
	tr.Nodes[5].Frame = []int{100, 200, 40, 20}
	tr.Nodes[3].Frame = []int{10, 10, 20, 20}
	io := &fakePilotIO{tree: tr}
	s := &scripted{turns: []modelTurn{call("click", `{"id":5}`), call("click", `{"id":3}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{ShowMarker: true})
	g.approve = func(ctx context.Context, q, app string) (string, error) {
		*asked = append(*asked, q)
		return "allow_all", nil
	}
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 {
		t.Fatalf("asked %d times after allow all", len(*asked))
	}
	if len(io.did("press")) != 2 {
		t.Fatal("didn't press both")
	}
	marks := io.did("ui.mark")
	if len(marks) < 2 || marks[0]["x"] != 120.0 || marks[0]["y"] != 210.0 {
		t.Fatalf("marks: %v", marks)
	}
	if len(io.did("ui.clearMark")) == 0 {
		t.Fatal("marker never cleared")
	}
}

func TestPilotShowMeMode(t *testing.T) {
	if !isShowMe("Show me how to make a folder") || !isShowMe("how do I turn on dark mode") || isShowMe("open notes") {
		t.Fatal("isShowMe")
	}
	tr := notesTree()
	tr.Nodes[0].Frame = []int{0, 0, 10, 10}
	io := &fakePilotIO{tree: tr}
	var active atomic.Int64
	s := &scripted{turns: []modelTurn{call("point", `{"id":0,"note":"Click New Note"}`), call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{ShowMarker: true})
	g.show = true
	g.quiet = 30 * time.Millisecond
	g.lastActive = func() time.Time { return time.Unix(0, active.Load()) }
	go func() { time.Sleep(150 * time.Millisecond); active.Store(time.Now().UnixNano()) }()
	if _, err := g.Run(context.Background(), "show me", ""); err != nil {
		t.Fatal(err)
	}
	for _, d := range s.tools[0] {
		if d.Name == "click" || d.Name == "type_text" {
			t.Fatal("show-me mode offered actions")
		}
	}
	if len(io.did("press")) != 0 {
		t.Fatal("clicked in show-me mode")
	}
	if m := io.did("ui.mark"); len(m) != 1 || m[0]["kind"] != "point" || m[0]["label"] != "Click New Note" {
		t.Fatalf("marks %v", m)
	}
}

func TestPilotFollowUpContext(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "now send it to Sam", "the user asked \"make a note\" and you finished with: Made Taco night")
	first := s.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(first, "Earlier: the user asked") || !strings.Contains(first, "Task: now send it to Sam") {
		t.Fatalf("%s", first)
	}
}

func TestPilotVoicePhrases(t *testing.T) {
	for _, s := range []string{"Yes", "yeah go ahead", "OK.", "do it"} {
		if !yesRe.MatchString(s) {
			t.Errorf("yes: %q", s)
		}
	}
	for _, s := range []string{"no", "skip that", "Don't"} {
		if !noRe.MatchString(s) {
			t.Errorf("no: %q", s)
		}
	}
	for _, s := range []string{"stop", "Cancel.", "never mind"} {
		if !stopRe.MatchString(s) {
			t.Errorf("stop: %q", s)
		}
	}
	if stopRe.MatchString("stop the music in Spotify") {
		t.Error("a task starting with stop was read as Stop")
	}
	if !allRe.MatchString("yes, allow all") {
		t.Error("allow all")
	}
}

func TestLMStudioVisionPick(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"models":[
		 {"type":"llm","key":"qwen/qwen3.8-27b","size_bytes":16000000000,"capabilities":{"vision":true},"loaded_instances":[]},
		 {"type":"llm","key":"text-only-70b","size_bytes":40000000000,"capabilities":{"vision":false},"loaded_instances":[]},
		 {"type":"llm","key":"tiny-vl","size_bytes":3000000000,"capabilities":{"vision":true},"loaded_instances":[]},
		 {"type":"llm","key":"mid-vl","size_bytes":9000000000,"capabilities":{"vision":true},"loaded_instances":[]},
		 {"type":"embedding","key":"embed","size_bytes":100}
		]}`)
	}))
	defer srv.Close()
	strong, small, err := lmStudioVisionModels(context.Background(), Endpoint{BaseURL: srv.URL + "/v1"})
	if err != nil || strong != "qwen/qwen3.8-27b" || small != "tiny-vl" {
		t.Fatalf("%q %q %v", strong, small, err)
	}
}

func TestFindApp(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Google Chrome.app", "Notes.app", "System Settings.app", "Visual Studio Code.app", "Chrome Remote Desktop Host.app"} {
		_ = os.MkdirAll(filepath.Join(dir, n), 0o755)
	}
	old := appDirs
	appDirs = func() []string { return []string{dir} }
	defer func() { appDirs = old }()
	cases := map[string]string{
		"Chrome": "Google Chrome.app", "chrome browser": "Google Chrome.app", "notes": "Notes.app",
		"Settings": "System Settings.app", "VS Code": "Visual Studio Code.app", "Google Chrome.app": "Google Chrome.app",
		"Photoshop": "",
	}
	for in, want := range cases {
		got := findApp(in)
		if want == "" && got != "" || want != "" && filepath.Base(got) != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestPilotToolSchemasAreStrict(t *testing.T) {
	for _, set := range [][]ToolDef{pilotToolDefs(), pilotShowToolDefs()} {
		for _, d := range set {
			var v struct {
				Type       string         `json:"type"`
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			raw := map[string]json.RawMessage{}
			if err := json.Unmarshal(d.Parameters, &raw); err != nil || json.Unmarshal(d.Parameters, &v) != nil {
				t.Fatalf("%s: bad JSON", d.Name)
			}
			if string(raw["required"]) == "null" || v.Required == nil || v.Properties == nil || v.Type != "object" {
				t.Errorf("%s: %s", d.Name, d.Parameters)
			}
		}
	}
}

func TestPilotQuickOpen(t *testing.T) {
	cases := []struct {
		in, target, rest string
		url, ok          bool
	}{
		{"open Google Chrome", "Google Chrome", "", false, true},
		{"Open chrome and search for tacos", "chrome", "search for tacos", false, true},
		{"go to github.com", "github.com", "", true, true},
		{"launch Notes, then make a shopping list", "Notes", "make a shopping list", false, true},
		{"open a new tab in chrome with my email and calendar side by side", "", "", false, false},
		{"make a note", "", "", false, false},
		{"Open example.com in Safari", "example.com in Safari", "", true, true},
		{"open https://apple.com in a new tab in Safari", "https://apple.com in Safari", "", true, true},
	}
	for _, c := range cases {
		target, rest, url, ok := quickOpen(c.in)
		if ok != c.ok || (ok && (target != c.target || rest != c.rest || url != c.url)) {
			t.Errorf("%q: %q %q %v %v", c.in, target, rest, url, ok)
		}
	}
	// "open X" alone finishes without a model call.
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var opened []string
	g.openApp = func(n string) error { opened = append(opened, n); return nil }
	sum, err := g.Run(context.Background(), "open Google Chrome", "")
	if err != nil || len(s.seen) != 0 || len(opened) != 1 || opened[0] != "Google Chrome" {
		t.Fatalf("%q %v model calls %d opened %v", sum, err, len(s.seen), opened)
	}
	// With more to do, the model is told the app is already open.
	s2 := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, io, s2, PilotConfig{})
	_, _ = g2.Run(context.Background(), "open Notes and make a list", "")
	first := s2.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(first, "Notes is already open") {
		t.Fatalf("%s", first)
	}
	// Not an app: falls through to the model with no error.
	s3 := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g3, _ := newTestAgent(t, io, s3, PilotConfig{})
	g3.openApp = func(string) error { return errors.New("no app") }
	if _, err := g3.Run(context.Background(), "open the downloads folder", ""); err != nil || len(s3.seen) != 1 {
		t.Fatalf("fallthrough: %v %d", err, len(s3.seen))
	}
}

func TestPilotOldStepLimitRaised(t *testing.T) {
	st := normalizeSettings(Settings{Version: 5, Pilot: PilotConfig{Enabled: true, MaxSteps: 30}})
	if st.Pilot.MaxSteps != 200 {
		t.Fatalf("old default not raised: %d", st.Pilot.MaxSteps)
	}
	st = normalizeSettings(Settings{Version: 5, Pilot: PilotConfig{Enabled: true, MaxSteps: 60}})
	if st.Pilot.MaxSteps != 60 {
		t.Fatalf("a chosen limit changed: %d", st.Pilot.MaxSteps)
	}
}

func TestPilotHandsBackWhenStuck(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()} // the screen never changes
	var turns []modelTurn
	for i := 0; i < 4; i++ {
		turns = append(turns, call("click", fmt.Sprintf(`{"id":%d}`, i%2)))
	}
	turns = append(turns, call("done", `{"summary":"ok"}`))
	s := &scripted{turns: turns}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var asked []string
	g.askUser = func(ctx context.Context, q string) (string, error) {
		asked = append(asked, q)
		return "try the File menu", nil
	}
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], "stuck") {
		t.Fatalf("asked %v", asked)
	}
	last := s.seen[4][len(s.seen[4])-1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(last, "The user just told you: try the File menu") || !s.strong[4] {
		t.Fatalf("instruction not passed on or no strong model: %v %s", s.strong, last)
	}
	// Saying stop ends the task.
	s2 := &scripted{turns: turns}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, s2, PilotConfig{})
	g2.askUser = func(ctx context.Context, q string) (string, error) { return "stop", nil }
	if _, err := g2.Run(context.Background(), "x", ""); !errors.Is(err, errPilotStopped) {
		t.Fatalf("err %v", err)
	}
}

func TestPilotAsksToContinueAtLimit(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	var turns []modelTurn
	for i := 0; i < 3; i++ {
		turns = append(turns, call("look", `{}`))
	}
	turns = append(turns, call("done", `{"summary":"finished"}`))
	s := &scripted{turns: turns}
	g, _ := newTestAgent(t, io, s, PilotConfig{MaxSteps: 2})
	var asked []string
	g.askUser = func(ctx context.Context, q string) (string, error) {
		asked = append(asked, q)
		return "keep going", nil
	}
	sum, err := g.Run(context.Background(), "x", "")
	if err != nil || sum != "finished" || len(asked) != 1 || !strings.Contains(asked[0], "Keep going?") {
		t.Fatalf("%q %v %v", sum, err, asked)
	}
}

func TestPilotAppOverSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "p.sock")
	old := pilotRun
	defer func() { pilotRun = old }()
	var opened []string
	pilotRun = func(name string, args ...string) (string, error) {
		opened = append([]string{name}, args...)
		// Stand in for the app: connect to the socket and answer like the helper.
		path := args[len(args)-1]
		go func() {
			c, err := net.Dial("unix", path)
			if err != nil {
				return
			}
			defer c.Close()
			fmt.Fprintln(c, `{"event":"ready"}`)
			sc := bufio.NewScanner(c)
			for sc.Scan() {
				var req struct {
					ID int `json:"id"`
				}
				_ = json.Unmarshal(sc.Bytes(), &req)
				fmt.Fprintf(c, "{\"id\":%d,\"ok\":true,\"result\":{\"accessibility\":true}}\n", req.ID)
			}
		}()
		return "", nil
	}
	events := make(chan helperEvent, 2)
	h, err := startPilotApp("/Applications/Owlbright Pilot.app", sock, "en", func(e helperEvent) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	if opened[0] != "open" || opened[3] != "-a" || opened[len(opened)-2] != "--connect" {
		t.Fatalf("launch: %v", opened)
	}
	raw, err := h.Call(context.Background(), "ping", nil)
	if err != nil || !strings.Contains(string(raw), "accessibility") {
		t.Fatalf("%s %v", raw, err)
	}
	select {
	case e := <-events:
		if e.Event != "ready" {
			t.Fatalf("event %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no ready event")
	}
	h.Close()
	if h.alive() {
		t.Fatal("still alive after close")
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatal("socket file left behind")
	}
}

func TestInstallPilotAppOnlyWhenChanged(t *testing.T) {
	dir := t.TempDir()
	bundled := filepath.Join(dir, "Owlbright.app", "Contents", "Resources", "Owlbright Pilot.app")
	installed := filepath.Join(dir, "Applications", "Owlbright Pilot.app")
	write := func(app, ver string) {
		_ = os.MkdirAll(filepath.Join(app, "Contents"), 0o755)
		_ = os.WriteFile(filepath.Join(app, "Contents", "Info.plist"),
			[]byte("<key>CFBundleVersion</key>\n\t<string>"+ver+"</string>"), 0o644)
	}
	write(bundled, "abc123")
	oldPaths, oldRun := pilotAppPaths, pilotRun
	defer func() { pilotAppPaths, pilotRun = oldPaths, oldRun }()
	pilotAppPaths = func() (string, string) { return bundled, installed }
	var ran []string
	pilotRun = func(name string, args ...string) (string, error) {
		ran = append(ran, name)
		switch name {
		case "ditto":
			out, err := exec.Command("cp", "-R", args[0], args[1]).CombinedOutput()
			return string(out), err
		case "codesign":
			return "Signature=adhoc", nil
		}
		return "", nil
	}
	got, err := installPilotApp()
	if err != nil || got != installed || appBundleVersion(installed) != "abc123" {
		t.Fatalf("%q %v", got, err)
	}
	if strings.Join(ran, ",") != "ditto,codesign,tccutil" {
		t.Fatalf("first install ran %v", ran)
	}
	// Same version: nothing is copied and permissions are left alone.
	ran = nil
	if got, _ := installPilotApp(); got != installed || len(ran) != 0 {
		t.Fatalf("reinstalled an unchanged helper: %v", ran)
	}
	// New version: copied again.
	write(bundled, "def456")
	ran = nil
	_, _ = installPilotApp()
	if appBundleVersion(installed) != "def456" || len(ran) == 0 {
		t.Fatalf("didn't update: %v", ran)
	}
	// No bundled helper (development build): use the old way.
	pilotAppPaths = func() (string, string) { return filepath.Join(dir, "none.app"), installed }
	if got, err := installPilotApp(); got != "" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
}
