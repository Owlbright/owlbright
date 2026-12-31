package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// eyesIO answers the text recognition and window owner requests on top of
// the usual fake helper.
type eyesIO struct {
	*fakePilotIO
	ocr   []ocrItem
	owner string
}

func (e *eyesIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	switch cmd {
	case "ocr":
		_, _ = e.fakePilotIO.Call(ctx, cmd, args)
		return json.Marshal(map[string]any{"items": e.ocr})
	case "ownerAt":
		_, _ = e.fakePilotIO.Call(ctx, cmd, args)
		return json.Marshal(map[string]string{"app": e.owner})
	}
	return e.fakePilotIO.Call(ctx, cmd, args)
}

func thinTree() pilotTree {
	return pilotTree{App: "Game", BundleID: "com.example.game", Window: "Main", Nodes: []pilotNode{
		{ID: 0, Role: "window", Label: "Main", Frame: []int{0, 0, 800, 600}},
		{ID: 1, Role: "button", Label: "Close", Frame: []int{5, 5, 12, 12}},
	}}
}

func TestParseNumberCommand(t *testing.T) {
	cases := map[string]numberCmd{
		"show numbers":                   {Kind: "show"},
		"Show the numbers.":              {Kind: "show"},
		"hide numbers":                   {Kind: "hide"},
		"click 3":                        {Kind: "click", N: 3},
		"Click number 12!":               {Kind: "click", N: 12},
		"press #4 please":                {Kind: "click", N: 4},
		"type hello into 5":              {Kind: "type", N: 5, Text: "hello"},
		`type "hello world" in 7`:        {Kind: "type", N: 7, Text: "hello world"},
		"type the quarterly report on 9": {Kind: "type", N: 9, Text: "the quarterly report"},
	}
	for in, want := range cases {
		got, ok := parseNumberCommand(in)
		if !ok || got != want {
			t.Errorf("%q: got %+v %v, want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{"click the Save button", "open Notes and type 3", "show me how to export", "type into 3", "click 3 times on Save"} {
		if got, ok := parseNumberCommand(in); ok {
			t.Errorf("%q should not parse, got %+v", in, got)
		}
	}
}

func TestParseGroundPoint(t *testing.T) {
	cases := []struct {
		in   string
		x, y float64
	}{
		{"click(500, 250)", 500, 250},
		{"(412,87)", 412, 87},
		{"312, 640", 312, 640},
		{`{"x": 100, "y": 200}`, 100, 200},
		{`[{"point_2d": [600, 300], "label": "Export"}]`, 600, 300},
		{`{"bbox_2d": [100, 100, 300, 200]}`, 200, 150},
		{"<point>700 120</point>", 700, 120},
		{"<|box_start|>(10,20),(30,40)<|box_end|>", 20, 30},
		{"click(x=0.25, y=0.5)", 250, 500},
		{"<think>the button is top right</think>click(900, 40)", 900, 40},
		{"click(1280, 831)", 1000, 1000}, // image pixels on a 1280x831 shot
	}
	for _, c := range cases {
		x, y, ok := parseGroundPoint(c.in, 1280, 831)
		if !ok || abs64(x-c.x) > 0.5 || abs64(y-c.y) > 0.5 {
			t.Errorf("%q: got %v,%v %v want %v,%v", c.in, x, y, ok, c.x, c.y)
		}
	}
	for _, in := range []string{"none", "Not found on this screen.", "", "I can't see it"} {
		if _, _, ok := parseGroundPoint(in, 1280, 831); ok {
			t.Errorf("%q should not give a point", in)
		}
	}
}

func abs64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestMergeOCR(t *testing.T) {
	tr := notesTree()
	tr.Nodes[0].Frame = []int{10, 10, 80, 20}
	items := []ocrItem{
		{Text: "New Note", Frame: []int{12, 12, 60, 14}, Conf: 0.9},      // same as an element
		{Text: "Groceries", Frame: []int{100, 200, 70, 14}, Conf: 0.95},  // new
		{Text: "x", Frame: []int{1, 1, 5, 5}, Conf: 0.9},                 // too short
		{Text: "blurry", Frame: []int{300, 300, 40, 12}, Conf: 0.1},      // low confidence
		{Text: "Groceries", Frame: []int{101, 201, 70, 14}, Conf: 0.95},  // repeat
		{Text: "Weekly plan", Frame: []int{100, 240, 90, 14}, Conf: 0.8}, // new
	}
	if n := mergeOCR(&tr, items); n != 2 {
		t.Fatalf("added %d, want 2: %+v", n, tr.Nodes)
	}
	g := &pilotAgent{tree: &tr}
	n, ok := g.node(ocrIDBase + 1)
	if !ok || n.Label != "Weekly plan" || !n.OCR {
		t.Fatalf("node %d: %+v %v", ocrIDBase+1, n, ok)
	}
	if line := formatNode(n); !strings.Contains(line, "text on screen") || !strings.Contains(line, "[1001]") {
		t.Fatalf("line: %q", line)
	}
	if _, ok := g.node(3); !ok {
		t.Fatal("ordinary lookups still work")
	}
}

func TestTreeIsThin(t *testing.T) {
	full := notesTree()
	if treeIsThin(&full) {
		t.Fatal("the Notes tree has plenty")
	}
	thin := thinTree()
	if !treeIsThin(&thin) {
		t.Fatal("two elements is thin")
	}
	docs := pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome", Window: "Budget - Google Docs"}
	for i := 0; i < 30; i++ {
		docs.Nodes = append(docs.Nodes, pilotNode{ID: i, Role: "button", Label: "B"})
	}
	if !treeIsThin(&docs) {
		t.Fatal("a canvas document counts as thin")
	}
}

func TestPilotOCRClick(t *testing.T) {
	base := &fakePilotIO{tree: thinTree()}
	io := &eyesIO{fakePilotIO: base, ocr: []ocrItem{{Text: "Start game", Frame: []int{300, 400, 100, 20}, Conf: 0.9}}}
	s := &scripted{turns: []modelTurn{call("click", `{"id":1000}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "play a round", ""); err != nil {
		t.Fatal(err)
	}
	first := s.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(first, `[1000] text "Start game"`) || !strings.Contains(first, "numbered 1000 and up") {
		t.Fatalf("observation: %s", first)
	}
	clicks := base.did("click")
	if len(clicks) != 1 || clicks[0]["x"].(float64) != 350 || clicks[0]["y"].(float64) != 410 {
		t.Fatalf("clicks: %v", clicks)
	}
	if len(base.did("press")) != 0 {
		t.Fatal("recognized text has no element to press")
	}
}

func TestPilotOCRSkippedWhenScreenshotsOff(t *testing.T) {
	base := &fakePilotIO{tree: thinTree()}
	io := &eyesIO{fakePilotIO: base}
	s := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{Screenshots: "never"})
	_, _ = g.Run(context.Background(), "x", "")
	if len(base.did("ocr")) != 0 {
		t.Fatal("no text recognition with screenshots off")
	}
}

func TestPilotPrivacyHiddenApp(t *testing.T) {
	base := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"couldn't"}`)}}
	g, _ := newTestAgent(t, base, s, PilotConfig{HiddenApps: []string{"com.apple.Notes"}})
	if _, err := g.Run(context.Background(), "make a note", ""); err != nil {
		t.Fatal(err)
	}
	if args := base.did("tree"); len(args) == 0 || args[0]["hideApps"] == nil {
		t.Fatalf("tree args: %v", args)
	}
	obs := s.seen[0][1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(obs, "hid this app") || strings.Contains(obs, "New Note") {
		t.Fatalf("hidden app was shown: %s", obs)
	}
	if len(base.did("press")) != 0 || len(base.did("click")) != 0 {
		t.Fatal("acted in a hidden app")
	}
	text := ""
	for _, m := range s.seen[1] {
		if m.Role == "tool" {
			if v, ok := m.Content.(string); ok {
				text = v
			}
		}
	}
	if !strings.Contains(text, "hidden from Pilot") {
		t.Fatalf("tool result: %q", text)
	}
}

func TestPilotPrivateMode(t *testing.T) {
	g := &pilotAgent{cfg: PilotConfig{PrivateApp: "Chrome"}, io: &fakePilotIO{}}
	g.tree = &pilotTree{App: "Google Chrome", BundleID: "com.google.Chrome"}
	if r := g.privacyRefusal(context.Background(), "click", pilotArgs{ID: intp(1)}); r != "" {
		t.Fatalf("Chrome is the private app: %s", r)
	}
	if r := g.privacyRefusal(context.Background(), "open_app", pilotArgs{Name: "Mail"}); !strings.Contains(r, "Private mode") {
		t.Fatalf("open Mail: %q", r)
	}
	if r := g.privacyRefusal(context.Background(), "open_app", pilotArgs{Name: "Google Chrome"}); r != "" {
		t.Fatalf("open Chrome: %q", r)
	}
	if r := g.privacyRefusal(context.Background(), "open_url", pilotArgs{URL: "https://x"}); !strings.Contains(r, "Private mode") {
		t.Fatalf("open_url without app: %q", r)
	}
	if r := g.privacyRefusal(context.Background(), "new_note", pilotArgs{Title: "x"}); r == "" {
		t.Fatal("Notes is outside private mode")
	}
	if r := g.privacyRefusal(context.Background(), "move_files", pilotArgs{}); r == "" {
		t.Fatal("files are outside private mode")
	}
	g.tree = &pilotTree{App: "Mail", BundleID: "com.apple.mail"}
	if r := g.privacyRefusal(context.Background(), "press_key", pilotArgs{Keys: "cmd+n"}); !strings.Contains(r, "Open Chrome first") {
		t.Fatalf("keys in Mail: %q", r)
	}
	if r := g.privacyRefusal(context.Background(), "done", pilotArgs{}); r != "" {
		t.Fatal("done is always fine")
	}
}

func TestPilotPrivacyClickOnHiddenWindow(t *testing.T) {
	base := &fakePilotIO{}
	io := &eyesIO{fakePilotIO: base, owner: "Messages"}
	g := &pilotAgent{cfg: PilotConfig{HiddenApps: []string{"Messages"}}, io: io}
	g.tree = &pilotTree{App: "Safari", BundleID: "com.apple.Safari"}
	g.shot = &pilotShot{Width: 1000, Height: 1000, Display: []int{0, 0, 1000, 1000}}
	if r := g.privacyRefusal(context.Background(), "click_at", pilotArgs{X: 500, Y: 500}); !strings.Contains(r, "Messages") {
		t.Fatalf("click on a hidden window: %q", r)
	}
	io.owner = "Safari"
	if r := g.privacyRefusal(context.Background(), "click_at", pilotArgs{X: 500, Y: 500}); r != "" {
		t.Fatalf("click on Safari: %q", r)
	}
}


func TestPilotNumberCommands(t *testing.T) {
	setBadges(nil)
	tr := notesTree()
	for i := range tr.Nodes {
		tr.Nodes[i].Frame = []int{10 * i, 20, 30, 20}
	}
	base := &fakePilotIO{tree: tr}
	s := &scripted{} // the model is never asked
	g, _ := newTestAgent(t, base, s, PilotConfig{})
	msg, err := g.Run(context.Background(), "show numbers", "")
	if err != nil || !strings.Contains(msg, "Numbered") {
		t.Fatalf("show: %q %v", msg, err)
	}
	shown := base.did("ui.badges")
	if len(shown) != 1 {
		t.Fatalf("badges: %v", base.calls)
	}
	items := shown[0]["items"].([]map[string]any)
	for _, it := range items {
		if it["n"] == 6 {
			t.Fatal("plain text gets no badge")
		}
	}

	g2, _ := newTestAgent(t, base, s, PilotConfig{})
	msg, err = g2.Run(context.Background(), "click 0", "")
	if err != nil || !strings.HasPrefix(msg, "Done: click") {
		t.Fatalf("click: %q %v", msg, err)
	}
	if p := base.did("press"); len(p) != 1 || p[0]["id"] != 0 {
		t.Fatalf("press: %v", p)
	}
	if len(s.seen) != 0 {
		t.Fatal("the model was asked")
	}

	// Numbers are cleared after use: a second "click" needs them again.
	g3, _ := newTestAgent(t, base, s, PilotConfig{})
	msg, _ = g3.Run(context.Background(), "click 3", "")
	if !strings.Contains(msg, "show numbers") {
		t.Fatalf("stale: %q", msg)
	}

	// A password field still refuses typing.
	g4, _ := newTestAgent(t, base, s, PilotConfig{})
	_, _ = g4.Run(context.Background(), "show numbers", "")
	g5, _ := newTestAgent(t, base, s, PilotConfig{})
	msg, _ = g5.Run(context.Background(), "type secret into 4", "")
	if !strings.Contains(msg, "password") {
		t.Fatalf("password: %q", msg)
	}

	// The screen changed between showing and clicking.
	g6, _ := newTestAgent(t, base, s, PilotConfig{})
	_, _ = g6.Run(context.Background(), "show numbers", "")
	base.mu.Lock()
	base.tree.Nodes[5].Frame = []int{400, 400, 30, 20}
	base.mu.Unlock()
	g7, _ := newTestAgent(t, base, s, PilotConfig{})
	msg, _ = g7.Run(context.Background(), "click 5", "")
	if !strings.Contains(msg, "screen changed") {
		t.Fatalf("changed: %q", msg)
	}
}

func TestPilotNumberClickAsksWhenRisky(t *testing.T) {
	setBadges(nil)
	tr := notesTree()
	for i := range tr.Nodes {
		tr.Nodes[i].Frame = []int{10 * i, 20, 30, 20}
	}
	base := &fakePilotIO{tree: tr}
	g, asked := newTestAgent(t, base, &scripted{}, PilotConfig{})
	_, _ = g.Run(context.Background(), "show numbers", "")
	g2, asked2 := newTestAgent(t, base, &scripted{}, PilotConfig{})
	msg, _ := g2.Run(context.Background(), "click 5", "") // Delete
	if len(*asked)+len(*asked2) != 1 || !strings.Contains(msg, "Not done") {
		t.Fatalf("asked %v, msg %q", *asked2, msg)
	}
	if len(base.did("press")) != 0 {
		t.Fatal("pressed Delete after the user said no")
	}
}

func TestPilotClickDescribed(t *testing.T) {
	base := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click_described", `{"description":"the purple owl icon"}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, base, s, PilotConfig{})
	var gotDesc string
	g.approve = func(context.Context, string, string) (string, error) { return "allow", nil } // the fake says the point is "Send"
	g.ground = func(ctx context.Context, img []byte, w, h int, desc string) (string, error) {
		gotDesc = desc
		if string(img) != "jpegbytes" || w != 1280 {
			return "", errors.New("bad image")
		}
		return "click(500, 250)", nil
	}
	if _, err := g.Run(context.Background(), "click the owl", ""); err != nil {
		t.Fatal(err)
	}
	has := false
	for _, d := range s.tools[0] {
		has = has || d.Name == "click_described"
	}
	if !has || gotDesc != "the purple owl icon" {
		t.Fatalf("tool offered %v, desc %q", has, gotDesc)
	}
	clicks := base.did("click")
	if len(clicks) != 1 || clicks[0]["x"].(float64) != 756 || clicks[0]["y"].(float64) != 245.5 {
		t.Fatalf("clicks: %v", clicks)
	}

	// Without a click finder the tool isn't offered.
	s2 := &scripted{turns: []modelTurn{call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, &fakePilotIO{tree: notesTree()}, s2, PilotConfig{})
	_, _ = g2.Run(context.Background(), "x", "")
	for _, d := range s2.tools[0] {
		if d.Name == "click_described" {
			t.Fatal("offered without a model")
		}
	}
}

func TestPilotClickDescribedNotFound(t *testing.T) {
	base := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click_described", `{"description":"a unicorn"}`), call("done", `{"summary":"no"}`)}}
	g, _ := newTestAgent(t, base, s, PilotConfig{})
	g.ground = func(context.Context, []byte, int, int, string) (string, error) { return "none", nil }
	_, _ = g.Run(context.Background(), "x", "")
	if len(base.did("click")) != 0 {
		t.Fatal("clicked something not found")
	}
}

func TestApprovalTargetAndCard(t *testing.T) {
	tr := notesTree()
	tr.Nodes[5].Frame = []int{100, 200, 60, 20}
	g := &pilotAgent{tree: &tr, io: &fakePilotIO{}}
	rect, label := g.approvalTarget("click", pilotArgs{ID: intp(5)})
	if len(rect) != 4 || rect[0] != 100 || label != "Delete" {
		t.Fatalf("got %v %q", rect, label)
	}
	g.shot = &pilotShot{Width: 1000, Height: 1000, Display: []int{0, 0, 2000, 1000}}
	rect, label = g.approvalTarget("click_at", pilotArgs{X: 500, Y: 500})
	if len(rect) != 4 || rect[0] != 1000 || rect[1] != 500 || label != "Send" {
		t.Fatalf("point: %v %q", rect, label)
	}
	args := approvalCardArgs("Allow: click?", "Mail", rect, label, PilotConfig{ApprovalTimeoutSec: 20, HiddenApps: []string{"Messages"}})
	if args["timeout"] != 20 || args["label"] != "Send" || args["crop"] == nil || args["hideApps"] == nil {
		t.Fatalf("args: %v", args)
	}
	args = approvalCardArgs("Allow?", "", nil, "", PilotConfig{})
	if _, ok := args["timeout"]; ok {
		t.Fatal("no countdown by default")
	}
}

func TestPilotApprovalCarriesTarget(t *testing.T) {
	tr := notesTree()
	tr.Nodes[5].Frame = []int{100, 200, 60, 20}
	base := &fakePilotIO{tree: tr}
	s := &scripted{turns: []modelTurn{call("click", `{"id":5}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, base, s, PilotConfig{})
	var seen []int
	var seenLabel string
	g.approve = func(ctx context.Context, q, app string) (string, error) {
		seen, seenLabel = g.askRect, g.askLabel
		return "skip", nil
	}
	_, _ = g.Run(context.Background(), "delete it", "")
	if len(seen) != 4 || seenLabel != "Delete" || g.askRect != nil {
		t.Fatalf("seen %v %q after %v", seen, seenLabel, g.askRect)
	}
}

func TestCarefulPass(t *testing.T) {
	var cleaned atomic.Int32
	clean := func() { cleaned.Add(1) }
	out := carefulPass("open calculator no wait text edit", func() (string, error) { return "Open Calculator, no wait, TextEdit.", nil }, time.Second, clean)
	if out != "Open Calculator, no wait, TextEdit." {
		t.Fatalf("got %q", out)
	}
	out = carefulPass("make a new note", func() (string, error) { time.Sleep(300 * time.Millisecond); return "Make a new note.", nil }, 50*time.Millisecond, clean)
	if out != "make a new note" {
		t.Fatalf("late pass: %q", out)
	}
	out = carefulPass("make a new note", func() (string, error) { return "", errors.New("whisper failed") }, time.Second, clean)
	if out != "make a new note" {
		t.Fatalf("failed pass: %q", out)
	}
	out = carefulPass("make a new note", func() (string, error) { return "Thank you for watching.", nil }, time.Second, clean)
	if out != "make a new note" {
		t.Fatalf("made-up text: %q", out)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cleaned.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if cleaned.Load() != 4 {
		t.Fatalf("cleanup ran %d times", cleaned.Load())
	}
	if wantCarefulPass("yes", "", false) || wantCarefulPass("open the mail app", "approve", false) ||
		wantCarefulPass("open the mail app", "", true) || !wantCarefulPass("open the mail app", "", false) {
		t.Fatal("wantCarefulPass")
	}
}

func TestRecommendWhisper(t *testing.T) {
	cases := []struct {
		chip string
		gb   int64
		want string
	}{
		{"Apple M5 Max", 128, "large-v3-turbo-q5_0"},
		{"Apple M2", 16, "large-v3-turbo-q5_0"},
		{"Apple M1", 16, "small"},
		{"Apple M1 Pro", 16, "large-v3-turbo-q5_0"},
		{"Apple M3", 8, "small"},
		{"Intel(R) Core(TM) i7", 16, "small"},
		{"Intel(R) Core(TM) i5", 4, "base"},
	}
	for _, c := range cases {
		if got := recommendWhisper(c.chip, c.gb<<30); got != c.want {
			t.Errorf("%s %d GB: %s, want %s", c.chip, c.gb, got, c.want)
		}
	}
}

func TestPilotApprovalCountdownSkips(t *testing.T) {
	a := newTestApp(t)
	a.settings.Pilot.ApprovalTimeoutSec = 1
	a.pilot.answers = make(chan string, 1)
	start := time.Now()
	ans, err := a.pilotApprove(context.Background(), "Allow: click “Send”?", "Mail")
	if err != nil || ans != "skip" {
		t.Fatalf("got %q %v", ans, err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
	// An answer before the countdown ends wins.
	go func() { time.Sleep(100 * time.Millisecond); a.PilotAnswer("allow") }()
	if ans, _ := a.pilotApprove(context.Background(), "Allow?", ""); ans != "allow" {
		t.Fatalf("answered: %q", ans)
	}
}
