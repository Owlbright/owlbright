package main

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// lastToolResult is the text Pilot sent back for the most recent tool call.
func toolResults(s *scripted) []string {
	var out []string
	if len(s.seen) == 0 {
		return out
	}
	for _, m := range s.seen[len(s.seen)-1] {
		if m.Role == "tool" {
			if t, ok := m.Content.(string); ok {
				out = append(out, t)
			}
		}
	}
	return out
}

func TestPilotNeverTouch(t *testing.T) {
	tr := notesTree()
	tr.App, tr.BundleID = "1Password", "com.1password.1password"
	io := &fakePilotIO{tree: tr}
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"couldn't"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{NeverApps: []string{"1password"}})
	if _, err := g.Run(context.Background(), "copy my password", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(io.did("press")); n != 0 {
		t.Fatalf("pressed %d times in a never-touch app", n)
	}
	res := strings.Join(toolResults(s), "\n")
	if !strings.Contains(res, "never-touch") {
		t.Fatalf("model wasn't told why: %q", res)
	}

	// Opening a never-touch app is refused too, by name or bundle ID.
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{NeverApps: []string{"Keychain Access", "com.bank.app"}})
	if !g2.never("keychain access.app", "") || !g2.never("My Bank", "com.bank.app") || g2.never("Notes", "com.apple.Notes") {
		t.Fatalf("never() matching is wrong: %v %v %v %v", g2.cfg.NeverApps, g2.never("keychain access.app", ""), g2.never("My Bank", "com.bank.app"), g2.never("Notes", "com.apple.Notes"))
	}
	opened := false
	g2.openApp = func(string) error { opened = true; return nil }
	if _, err := g2.do(context.Background(), "open_app", pilotArgs{Name: "Keychain Access"}); err == nil || opened {
		t.Fatalf("opened a never-touch app: err %v opened %v", err, opened)
	}
}

func TestPilotAllowInApp(t *testing.T) {
	tr := notesTree()
	io := &fakePilotIO{tree: tr}
	// Two risky clicks (Delete, Share) in Notes: allowing the app once covers the second.
	s := &scripted{turns: []modelTurn{call("click", `{"id":5}`), call("click", `{"id":3}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	var apps []string
	g.approve = func(ctx context.Context, q, app string) (string, error) {
		*asked = append(*asked, q)
		apps = append(apps, app)
		return "allow_app", nil
	}
	if _, err := g.Run(context.Background(), "tidy notes", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || apps[0] != "Notes" {
		t.Fatalf("asked %d times, apps %v", len(*asked), apps)
	}
	if n := len(io.did("press")); n != 2 {
		t.Fatalf("pressed %d, want 2", n)
	}
	// Another app still asks.
	g.tree = &pilotTree{App: "Mail"}
	if !g.needsApproval("press_key", pilotArgs{Keys: "cmd+delete"}) {
		t.Fatal("allowing Notes shouldn't allow Mail")
	}
}

func TestPilotCheckTyped(t *testing.T) {
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree(), focus: `{"role":"text field","value":"hello world"}`}, &scripted{}, PilotConfig{})
	if msg := g.checkTyped(context.Background(), "world"); msg != "" {
		t.Fatalf("text landed but got %q", msg)
	}
	if msg := g.checkTyped(context.Background(), "tacos"); !strings.Contains(msg, "doesn't show") {
		t.Fatalf("missing text not caught: %q", msg)
	}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree(), focus: `{"role":"text field","secure":true}`}, &scripted{}, PilotConfig{})
	if msg := g2.checkTyped(context.Background(), "x"); msg != "" {
		t.Fatalf("secure field should not be checked: %q", msg)
	}
	g3, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	if msg := g3.checkTyped(context.Background(), "x"); msg != "" {
		t.Fatalf("field without a value should not be checked: %q", msg)
	}
}

func TestPilotNewTools(t *testing.T) {
	if got := menuPath(" File > Export as PDF… "); len(got) != 2 || got[0] != "File" || got[1] != "Export as PDF…" {
		t.Fatalf("menuPath %q", got)
	}
	if got := menuPath("Format → Font → Bold"); len(got) != 3 {
		t.Fatalf("arrow path %q", got)
	}
	if got := menuPath("View > Show/Hide Sidebar"); len(got) != 2 || got[1] != "Show/Hide Sidebar" {
		t.Fatalf("slash kept in names: %q", got)
	}
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{
		call("menu_pick", `{"path":"File > Export as PDF"}`),
		call("new_note", `{"title":"Tacos","body":"tortillas\nsalsa"}`),
		call("add_reminder", `{"title":"Buy limes"}`),
		call("mail_draft", `{"to":"dana@example.com","subject":"Thursday","body":"Moved to 3pm"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if m := io.did("menuPick"); len(m) != 1 {
		t.Fatalf("menuPick calls %v", m)
	} else if p, _ := m[0]["path"].([]string); len(p) != 2 || p[1] != "Export as PDF" {
		t.Fatalf("menu path sent %v", m[0]["path"])
	}
	if len(io.did("newNote")) != 1 || len(io.did("addReminder")) != 1 || len(io.did("mailDraft")) != 1 {
		t.Fatalf("calls %v", io.calls)
	}
	if len(*asked) != 0 {
		t.Fatalf("safe tools shouldn't ask: %v", *asked)
	}
	// Risky menu commands ask first; so does anything in Mail.
	if !g.needsApproval("menu_pick", pilotArgs{Path: "Edit > Delete"}) || !g.needsApproval("menu_pick", pilotArgs{Path: "Notes > Quit Notes"}) {
		t.Fatal("risky menu commands must ask")
	}
	g.tree = &pilotTree{App: "Mail"}
	if !g.needsApproval("menu_pick", pilotArgs{Path: "View > Show Sidebar"}) {
		t.Fatal("menu commands in Mail must ask")
	}
	// The never-touch list covers the scripted apps too.
	g.cfg.NeverApps = []string{"Notes"}
	if _, err := g.do(context.Background(), "new_note", pilotArgs{Title: "x"}); err == nil {
		t.Fatal("new_note in a never-touch app")
	}
}

func TestPilotRunHistory(t *testing.T) {
	log := []PilotEvent{
		{Kind: "start", Text: "Working on: x"},
		{Kind: "step", Text: "click New Note", Ms: 800},
		{Kind: "ask", Text: "Allow: click Delete?"},
		{Kind: "step", Text: "click Delete", Ms: 400},
		{Kind: "done", Text: "Deleted it", Ms: 5000},
	}
	r := pilotRunFrom("delete the note", "qwen", 1, log)
	if r.Outcome != "done" || r.Result != "Deleted it" || len(r.Steps) != 2 || r.Asked != 1 || r.Ms != 5000 || r.Model != "qwen" {
		t.Fatalf("run %+v", r)
	}
	if r := pilotRunFrom("x", "", 1, []PilotEvent{{Kind: "step", Text: "a"}}); r.Outcome != "stopped" {
		t.Fatalf("unfinished run outcome %q", r.Outcome)
	}
	if r := pilotRunFrom("x", "", 1, []PilotEvent{{Kind: "error", Text: "no model"}}); r.Outcome != "error" || r.Result != "no model" {
		t.Fatalf("error run %+v", r)
	}
}

func TestIsLocalEndpoint(t *testing.T) {
	for u, want := range map[string]bool{
		"http://127.0.0.1:1234/v1": true, "http://localhost:11434/v1": true, "http://[::1]:8080/v1": true,
		"http://100.101.102.103:1234/v1": false, "https://api.example.com/v1": false, "http://192.168.1.20:1234/v1": false,
	} {
		if got := isLocalEndpoint(Endpoint{BaseURL: u}); got != want {
			t.Errorf("%s: got %v", u, got)
		}
	}
	if !isLocalEndpoint(Endpoint{Managed: true}) {
		t.Error("the managed ds4 server is local")
	}
}

func TestPilotHistoryStore(t *testing.T) {
	a := newTestApp(t)
	if err := a.store.EnableByDefault(); err != nil {
		t.Fatal(err)
	}
	if runs, err := a.PilotHistory(); err != nil || len(runs) != 0 {
		t.Fatalf("empty history: %v %v", runs, err)
	}
	for i := 0; i < pilotHistoryMax+5; i++ {
		a.savePilotRun(PilotRun{ID: newID(), Task: "task", Outcome: "done"})
	}
	a.savePilotRun(PilotRun{ID: "last", Task: "newest", Outcome: "done"})
	runs, err := a.PilotHistory()
	if err != nil || len(runs) != pilotHistoryMax || runs[0].ID != "last" {
		t.Fatalf("history: %d runs, first %q, err %v", len(runs), runs[0].ID, err)
	}
	// It's saved encrypted like chats.
	raw, _ := os.ReadFile(a.pilotHistoryPath())
	if strings.Contains(string(raw), "newest") {
		t.Fatal("history is stored in plain text")
	}
	if err := a.ClearPilotHistory(); err != nil {
		t.Fatal(err)
	}
	if runs, _ := a.PilotHistory(); len(runs) != 0 {
		t.Fatal("history not cleared")
	}
}

func TestPhonePilotGate(t *testing.T) {
	a := newTestApp(t)
	rec := httptest.NewRecorder()
	a.phonePilot(rec, httptest.NewRequest("POST", "/api/pilot", strings.NewReader(`{"action":"run","text":"open Notes"}`)), PairedDevice{})
	if rec.Code != 403 {
		t.Fatalf("phone Pilot should be off by default, got %d", rec.Code)
	}
	if _, err := a.updateSettings(func(st *Settings) { st.Phone.AllowPilot, st.Pilot.Enabled = true, true }); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	a.phonePilot(rec, httptest.NewRequest("POST", "/api/pilot", strings.NewReader(`{"action":"stop"}`)), PairedDevice{})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"running":false`) {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.phonePilot(rec, httptest.NewRequest("POST", "/api/pilot", strings.NewReader(`{"action":"rm -rf"}`)), PairedDevice{})
	if rec.Code != 400 {
		t.Fatalf("unknown action: %d", rec.Code)
	}
}

func TestAXPaneName(t *testing.T) {
	for v, want := range map[string]string{"15.4": "Accessibility", "27.0": "Device Control and Data Access", "27.2.1": "Device Control and Data Access", "27.3": "Accessibility", "28.0": "Accessibility", "": "Accessibility"} {
		if got := axPaneName(v); got != want {
			t.Errorf("%q: %q", v, got)
		}
	}
}
