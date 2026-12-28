package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPasteTableAndText(t *testing.T) {
	io := &fakePilotIO{tree: pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Nodes: []pilotNode{{ID: 0, Role: "cell", Label: "A1", Frame: []int{10, 10, 50, 20}}}}}
	s := &scripted{turns: []modelTurn{
		call("paste_table", `{"rows":[["Date","Item","Amount"],["1 Dec","Milk\twith tab",3.5]]}`),
		call("paste_text", `{"text":"Hello\nworld"}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	p := io.did("paste")
	if len(p) != 2 || p[0]["text"] != "Date\tItem\tAmount\n1 Dec\tMilk with tab\t3.5" || p[1]["text"] != "Hello\nworld" {
		t.Fatalf("paste: %v", p)
	}
	if len(*asked) != 0 {
		t.Fatalf("asked: %v", *asked)
	}
}

func TestDragAndHover(t *testing.T) {
	tree := pilotTree{App: "Finder", BundleID: "com.apple.finder", Nodes: []pilotNode{
		{ID: 0, Role: "image", Label: "report.pdf", Frame: []int{100, 100, 40, 40}},
		{ID: 1, Role: "button", Label: "Archive", Frame: []int{300, 100, 60, 20}},
	}}
	io := &fakePilotIO{tree: tree}
	s := &scripted{turns: []modelTurn{call("drag", `{"from_id":0,"to_id":1}`), call("hover", `{"id":1}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	d := io.did("drag")
	if len(d) != 1 || d[0]["x1"] != 120.0 || d[0]["y1"] != 120.0 || d[0]["x2"] != 330.0 || d[0]["y2"] != 110.0 {
		t.Fatalf("drag: %v", d)
	}
	if h := io.did("hover"); len(h) != 1 || h[0]["x"] != 330.0 {
		t.Fatalf("hover: %v", h)
	}
}

func TestWebFieldsAreTypedNotSet(t *testing.T) {
	tree := pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Nodes: []pilotNode{{ID: 0, Role: "text field", Label: "Email"}}}
	io := &fakePilotIO{tree: tree}
	g, _ := newTestAgent(t, io, &scripted{turns: []modelTurn{call("type_text", `{"id":0,"text":"a@b.com"}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("setText")) != 0 || len(io.did("press"))+len(io.did("click")) != 1 || len(io.did("type")) != 1 {
		t.Fatalf("calls: %v", io.calls)
	}
	// Native apps still set the value directly.
	io2 := &fakePilotIO{tree: notesTree()}
	g2, _ := newTestAgent(t, io2, &scripted{turns: []modelTurn{call("type_text", `{"id":1,"text":"x"}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{})
	if _, err := g2.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.did("setText")) != 1 {
		t.Fatalf("native: %v", io2.calls)
	}
}

func TestPromptsDialogsAndHumanChecks(t *testing.T) {
	// A macOS permission prompt: keys and blind clicks are refused.
	tree := pilotTree{App: "Notes", BundleID: "com.apple.Notes", Prompts: []string{"UserNotificationCenter"}, Nodes: []pilotNode{{ID: 0, Role: "button", Label: "New Note"}}}
	io := &fakePilotIO{tree: tree}
	g, _ := newTestAgent(t, io, &scripted{turns: []modelTurn{call("press_key", `{"keys":"return"}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("key")) != 0 {
		t.Fatal("pressed a key while a permission prompt was up")
	}
	notes := treeNotes(&tree)
	if !strings.Contains(notes, "permission or password prompt") {
		t.Fatal(notes)
	}
	// Another app's floating window: actions ask first.
	g.tree = &pilotTree{App: "Notes", Prompts: []string{"Zoom"}}
	if !g.needsApproval("click", pilotArgs{ID: intp(0)}) {
		t.Fatal("should ask while another window floats over the screen")
	}
	// Notes for sheets, dropped rows, sign-in and human checks.
	tr := pilotTree{Dropped: map[string]int{"rows": 40, "text": 12}, Nodes: []pilotNode{{ID: 0, Role: "password field", Secure: true}, {ID: 1, Role: "check box", Label: "I'm not a robot"}}}
	tr.Modal = &struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
	}{"sheet", "Save"}
	n := treeNotes(&tr)
	for _, want := range []string{"sheet is open", "52 list rows", "asks for a password", "verify you are human"} {
		if !strings.Contains(n, want) {
			t.Errorf("missing %q in %q", want, n)
		}
	}
	// Clicking a human check is refused.
	io2 := &fakePilotIO{tree: tr}
	g2, _ := newTestAgent(t, io2, &scripted{turns: []modelTurn{call("click", `{"id":1}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{})
	if _, err := g2.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.did("press")) != 0 {
		t.Fatal("clicked a human check")
	}
}

func intp(i int) *int { return &i }

func TestCanvasAppNote(t *testing.T) {
	tr := pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Window: "Budget - Google Sheets"}
	if !strings.Contains(treeNotes(&tr), "draws its content itself") {
		t.Fatal("no canvas note")
	}
	tr.Window = "Inbox - Gmail"
	if strings.Contains(treeNotes(&tr), "draws its content itself") {
		t.Fatal("canvas note on Gmail")
	}
}

func TestGoogleAppHints(t *testing.T) {
	for title, want := range map[string]string{"Budget - Google Sheets": "name box", "Plan - Google Docs": "Document content", "Deck - Google Slides": "Click to add title"} {
		tr := pilotTree{BundleID: "com.google.Chrome", Window: title}
		if !strings.Contains(treeNotes(&tr), want) {
			t.Errorf("%s: no %q hint", title, want)
		}
	}
}

func TestSecuritySoftwareIsNeverAnswered(t *testing.T) {
	front := &pilotTree{App: "Bitdefender", BundleID: "com.bitdefender.superapp", Window: "Action Decision Required",
		Nodes: []pilotNode{{ID: 1, Role: "button", Label: "Trust application"}}}
	if !strings.Contains(treeNotes(front), "Security software") {
		t.Error("no security note")
	}
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	g.tree = front
	for _, name := range []string{"click", "click_at", "press_key", "type_text"} {
		if r := g.neverRefusal(name, pilotArgs{ID: intp(1)}); !strings.Contains(r, "security software") {
			t.Errorf("%s on a Bitdefender alert not refused: %q", name, r)
		}
	}
	// A security alert floating over another app: blind clicks and keys are refused.
	g.tree = &pilotTree{App: "Notes", BundleID: "com.apple.Notes", Prompts: []string{"Little Snitch Agent"}}
	if r := g.neverRefusal("press_key", pilotArgs{}); r == "" {
		t.Error("key press with a Little Snitch alert up not refused")
	}
	if r := g.neverRefusal("click", pilotArgs{ID: intp(1)}); r != "" {
		t.Errorf("click on an element in Notes refused: %q", r)
	}
	for _, ok := range []string{"Notes", "Preset Manager", "Reset Tool"} {
		if securityApp(ok, "com.example."+ok) {
			t.Errorf("%s taken for security software", ok)
		}
	}
}

func TestOpenURLInBrowserAndQuickOpen(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var got []string
	g.openApp = func(string) error { return nil }
	g.openURLIn = func(u, app string) error { got = append(got, u+"|"+app); return nil }
	g.openURL = func(u string) error { got = append(got, u+"|default"); return nil }
	if _, err := g.Run(context.Background(), "Open example.com in Safari", ""); err != nil {
		t.Fatal(err)
	}
	if len(s.seen) != 0 || len(got) != 1 || got[0] != "https://example.com|Safari" {
		t.Fatalf("quick open: model calls %d, opened %v", len(s.seen), got)
	}
	got = nil
	s2 := &scripted{turns: []modelTurn{call("open_url", `{"url":"apple.com","app":"Google Chrome"}`), call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, s2, PilotConfig{})
	g2.openURLIn = g.openURLIn
	if _, err := g2.Run(context.Background(), "show me apple's site in chrome please", ""); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "https://apple.com|Google Chrome" {
		t.Fatalf("open_url with app: %v", got)
	}
}

func TestTerminalNeedsApprovalForEveryKey(t *testing.T) {
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	g.tree = &pilotTree{App: "Ghostty", BundleID: "com.mitchellh.ghostty"}
	if !strings.Contains(treeNotes(g.tree), "terminal") {
		t.Error("no terminal note")
	}
	for _, c := range []struct {
		name string
		a    pilotArgs
	}{{"type_text", pilotArgs{Text: "ls"}}, {"press_key", pilotArgs{Keys: "return"}}, {"paste_text", pilotArgs{Text: "x"}}} {
		if !g.needsApproval(c.name, c.a) {
			t.Errorf("%s in a terminal doesn't ask", c.name)
		}
	}
	g.tree = &pilotTree{App: "TextEdit", BundleID: "com.apple.TextEdit"}
	if g.needsApproval("type_text", pilotArgs{Text: "ls"}) {
		t.Error("typing in TextEdit asks")
	}
}

func TestLoopWithOtherStepsBetweenHandsBack(t *testing.T) {
	var turns []modelTurn
	for i := 0; i < 5; i++ {
		turns = append(turns, call("click", `{"id":1}`), call("type_text", `{"id":1,"text":"x"}`))
	}
	s := &scripted{turns: turns}
	io := &fakePilotIO{tree: notesTree()}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	var asked []string
	g.askUser = func(ctx context.Context, q string) (string, error) { asked = append(asked, q); return "stop", nil }
	_, _ = g.Run(context.Background(), "do something", "")
	if len(asked) == 0 {
		t.Fatal("alternating loop never handed back")
	}
}

func TestClickOnTextFieldIsARealClick(t *testing.T) {
	tr := notesTree()
	tr.Nodes[1].Frame = []int{100, 50, 200, 20} // the search field
	tr.Nodes[0].Frame = []int{10, 10, 40, 20}   // a button
	io := &fakePilotIO{tree: tr}
	s := &scripted{turns: []modelTurn{call("click", `{"id":1}`), call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "search", ""); err != nil {
		t.Fatal(err)
	}
	io.mu.Lock()
	defer io.mu.Unlock()
	var acts []string
	for _, c := range io.calls {
		if c == "click" || c == "press" {
			acts = append(acts, c)
		}
	}
	if len(acts) != 2 || acts[0] != "click" || acts[1] != "press" {
		t.Fatalf("want a real click on the field and a press on the button, got %v", acts)
	}
}

func TestStopAnswerEndsTheTask(t *testing.T) {
	s := &scripted{turns: []modelTurn{call("ask_user", `{"question":"Which one?"}`), call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	io := &fakePilotIO{tree: notesTree()}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.askUser = func(context.Context, string) (string, error) { return "stop", nil }
	_, err := g.Run(context.Background(), "do it", "")
	if !errors.Is(err, errPilotStopped) || len(io.did("press")) != 0 {
		t.Fatalf("kept going after stop: err=%v presses=%d", err, len(io.did("press")))
	}
}

func TestSpotlightIsRefused(t *testing.T) {
	s := &scripted{turns: []modelTurn{call("press_key", `{"keys":["cmd","space"]}`), call("done", `{"summary":"ok"}`)}}
	io := &fakePilotIO{tree: notesTree()}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "open notes somehow", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("key")) != 0 {
		t.Fatalf("Spotlight not refused: keys=%v result=%q", io.did("key"), toolResults(s))
	}
}

func TestOpenFolderAndSaveDialogHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = os.MkdirAll(filepath.Join(home, "Desktop", "Receipts"), 0o755)
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	if _, _, err := g.doMore(context.Background(), "open_folder", pilotArgs{Path: "~/Desktop/Nope"}); err == nil {
		t.Error("opened a folder that doesn't exist")
	}
	if _, _, err := g.doMore(context.Background(), "open_folder", pilotArgs{Path: "/etc"}); err == nil {
		t.Error("opened a folder outside home")
	}
	tr := &pilotTree{App: "TextEdit", Nodes: []pilotNode{{ID: 1, Role: "text field", Label: "Save As:"}}}
	if !strings.Contains(treeNotes(tr), "save_file") {
		t.Error("no Save dialog hint")
	}
	if !strings.Contains(treeNotes(&pilotTree{App: "Finder", BundleID: "com.apple.finder"}), "rename_file") {
		t.Error("no Finder hint")
	}
}

// The 22:46 case: the element list said one app (Pilot's own bar), the keys
// went to Ghostty. The helper refuses, and the gate asks every time.
type termIO struct {
	*fakePilotIO
	typed []map[string]any
}

func (f *termIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if cmd == "type" || cmd == "key" || cmd == "paste" {
		if args["terminalOK"] != true {
			return nil, errors.New("TERMINAL: Ghostty is a terminal in front; keys there need the user's OK")
		}
		f.typed = append(f.typed, args)
	}
	return f.fakePilotIO.Call(ctx, cmd, args)
}

func TestTerminalGateAsksEvenWhenTheTreeIsStale(t *testing.T) {
	io := &termIO{fakePilotIO: &fakePilotIO{tree: pilotTree{App: "TextEdit", BundleID: "com.apple.TextEdit"}}}
	s := &scripted{turns: []modelTurn{call("type_text", `{"text":"open -a Safari x"}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	g.allowAll = true // even "allow all for this task" doesn't cover a terminal
	_, _ = g.Run(context.Background(), "x", "")
	if len(io.typed) != 0 {
		t.Fatalf("typed into the terminal after a no: %v", io.typed)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0], "Ghostty") {
		t.Fatalf("asked %v", *asked)
	}

	// Allowed: typed once, with one question.
	io2 := &termIO{fakePilotIO: &fakePilotIO{tree: pilotTree{App: "TextEdit", BundleID: "com.apple.TextEdit"}}}
	s2 := &scripted{turns: []modelTurn{call("type_text", `{"text":"ls"}`), call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	n := 0
	g2.approve = func(ctx context.Context, q, app string) (string, error) { n++; return "allow", nil }
	_, _ = g2.Run(context.Background(), "x", "")
	if len(io2.typed) != 1 || n != 1 {
		t.Fatalf("typed %d times after %d questions", len(io2.typed), n)
	}
}

func TestTerminalInTreeAsksOnceDespiteAllowAll(t *testing.T) {
	io := &termIO{fakePilotIO: &fakePilotIO{tree: pilotTree{App: "Ghostty", BundleID: "com.mitchellh.ghostty"}}}
	s := &scripted{turns: []modelTurn{call("press_key", `{"keys":"return"}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.allowAll = true
	g.allowApps = map[string]bool{"ghostty": true}
	n := 0
	g.approve = func(ctx context.Context, q, app string) (string, error) { n++; return "allow", nil }
	_, _ = g.Run(context.Background(), "x", "")
	if n != 1 || len(io.typed) != 1 {
		t.Fatalf("%d questions, %d key presses", n, len(io.typed))
	}
}

func TestFormatMenuIsNotRisky(t *testing.T) {
	g, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, &scripted{}, PilotConfig{})
	g.tree = &pilotTree{App: "TextEdit", BundleID: "com.apple.TextEdit"}
	if g.needsApproval("menu_pick", pilotArgs{Path: "Format > Make Plain Text"}) {
		t.Error("the Format menu asks")
	}
	if !g.needsApproval("menu_pick", pilotArgs{Path: "Edit > Format the disk"}) || !g.needsApproval("menu_pick", pilotArgs{Path: "File > Delete"}) {
		t.Error("risky menu items don't ask")
	}
}

func TestPilotDoesNotComposeTwice(t *testing.T) {
	gmail := pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Window: "Inbox - Gmail", Nodes: []pilotNode{
		{ID: 0, Role: "button", Label: "Compose"}, {ID: 1, Role: "link", Label: "Inbox"},
	}}
	io := &fakePilotIO{tree: gmail}
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "email myself", ""); err != nil {
		t.Fatal(err)
	}
	if p := io.did("press"); len(p) != 1 {
		t.Fatalf("Compose pressed %d times, want 1", len(p))
	}
	var res string
	for _, m := range s.seen[2] {
		if m.Role == "tool" {
			res = contentText(m.Content)
		}
	}
	if !strings.Contains(res, "Not done") || !strings.Contains(res, "Compose") {
		t.Fatalf("second click result = %q", res)
	}
	for label, want := range map[string]bool{"Compose": true, "New Note": true, "New message": true, "Add": true, "Create event": true, "Next": false, "Send": false, "Newsletter settings": false} {
		if openerLabel.MatchString(label) != want {
			t.Errorf("openerLabel(%q) = %v", label, !want)
		}
	}
}

func TestDialogElementsListedFirst(t *testing.T) {
	tr := &pilotTree{App: "Google Chrome", Window: "Inbox", Nodes: []pilotNode{{ID: 0, Role: "button", Label: "Compose"}}}
	for i := 1; i < 200; i++ {
		tr.Nodes = append(tr.Nodes, pilotNode{ID: i, Role: "link", Label: strings.Repeat("an email subject line ", 3)})
	}
	tr.Nodes = append(tr.Nodes, pilotNode{ID: 200, Role: "text field", Label: "To recipients", InDialog: true}, pilotNode{ID: 201, Role: "button", Label: "Send", InDialog: true})
	out := formatTree(tr, "")
	d := strings.Index(out, "In a dialog or pop-up window")
	if d < 0 || !strings.Contains(out[d:], `[200] text field "To recipients"`) || !strings.Contains(out[d:], `[201] button "Send"`) {
		t.Fatalf("dialog elements missing:\n%s", out[:min(len(out), 600)])
	}
	if b := strings.Index(out, "Behind it:"); b < d || !strings.Contains(out, "more not shown") {
		t.Fatalf("page should follow and be cut, not the dialog")
	}
}

func TestPilotGmailRecipientChip(t *testing.T) {
	compose := pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Window: "Inbox - Gmail", Nodes: []pilotNode{
		{ID: 0, Role: "combo box", Label: "To recipients", InDialog: true}, {ID: 1, Role: "text field", Label: "Subject", InDialog: true},
	}}
	// The field is empty after typing, and the chip isn't in the list either:
	// the model is told that's normal, and a second identical typing is refused.
	io := &fakePilotIO{tree: compose, focus: `{"role":"combo box","label":"To recipients","value":""}`}
	s := &scripted{turns: []modelTurn{
		call("type_text", `{"id":0,"text":"me@example.com"}`), call("click", `{"id":0}`),
		call("type_text", `{"id":0,"text":"me@example.com"}`), call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "email myself", ""); err != nil {
		t.Fatal(err)
	}
	results := []string{}
	for _, m := range s.seen[3] {
		if m.Role == "tool" {
			results = append(results, contentText(m.Content))
		}
	}
	if len(results) < 3 || !strings.Contains(results[0], "normal in address fields") || !strings.Contains(results[2], "adds the recipient twice") {
		t.Fatalf("results: %q", results)
	}
	// When the address shows on screen as a chip, typing counts as landed.
	io2 := &fakePilotIO{tree: compose, focus: `{"role":"combo box","label":"To recipients","value":""}`}
	io2.tree.Nodes = append(io2.tree.Nodes, pilotNode{ID: 2, Role: "button", Label: "me@example.com", InDialog: true})
	g2, _ := newTestAgent(t, io2, &scripted{}, PilotConfig{})
	if msg := g2.checkTyped(context.Background(), "me@example.com"); msg != "" {
		t.Fatalf("chip on screen, but: %q", msg)
	}
	for label, want := range map[string]bool{"To recipients": true, "To": true, "Cc": true, "Bcc recipients": true, "Subject": false, "Today": false, "Search mail": false} {
		if recipientField.MatchString(label) != want {
			t.Errorf("recipientField(%q) = %v", label, !want)
		}
	}
}
