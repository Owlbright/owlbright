package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func excelTree() pilotTree {
	return pilotTree{App: "Microsoft Excel", BundleID: "com.microsoft.Excel", Window: "Book1", HiddenCells: 150, Nodes: []pilotNode{
		{ID: 0, Role: "cell", Label: "A1", Focused: true}, {ID: 1, Role: "button", Label: "AutoSum"},
	}}
}

func TestPilotFillCells(t *testing.T) {
	io := &fakePilotIO{tree: excelTree()}
	s := &scripted{turns: []modelTurn{
		call("fill_cells", `{"start":"A1","rows":[["Date","Item","Amount"],["2026-12-01","Milk",3.5],["","Total","=SUM(C2:C2)"],[true,null]]}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "grocery spending sheet", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 0 {
		t.Fatalf("fill_cells shouldn't ask: %v", *asked)
	}
	f := io.did("fillCells")
	if len(f) != 1 || f[0]["start"] != "A1" {
		t.Fatalf("fillCells: %v", f)
	}
	rows := f[0]["rows"].([][]string)
	if rows[1][2] != "3.5" || rows[2][2] != "=SUM(C2:C2)" || rows[3][0] != "TRUE" || rows[3][1] != "" {
		t.Fatalf("rows: %v", rows)
	}
	et := excelTree()
	if !strings.Contains(formatTree(&et, selfBundleID), "150 empty spreadsheet cells") {
		t.Fatal("hidden cells note missing")
	}
}

func TestPilotFillCellsOnlyInSpreadsheets(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("fill_cells", `{"rows":[["a"]]}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("fillCells")) != 0 {
		t.Fatal("fill_cells ran outside a spreadsheet")
	}
	// Never-touch still applies.
	io2 := &fakePilotIO{tree: excelTree()}
	g2, _ := newTestAgent(t, io2, &scripted{turns: []modelTurn{call("fill_cells", `{"rows":[["a"]]}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{NeverApps: []string{"Microsoft Excel"}})
	if _, err := g2.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.did("fillCells")) != 0 {
		t.Fatal("fill_cells ignored the never-touch list")
	}
}

func TestPilotTypesRowsWithRealKeys(t *testing.T) {
	io := &fakePilotIO{tree: excelTree()}
	s := &scripted{turns: []modelTurn{call("type_text", `{"id":0,"text":"Date\tItem\tAmount\n"}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(io.did("setText")) != 0 || len(io.did("press")) != 1 {
		t.Fatalf("should click the cell then type, not set its value")
	}
	ty := io.did("type")
	if len(ty) != 1 || ty[0]["realKeys"] != true {
		t.Fatalf("type: %v", ty)
	}
	// Outside spreadsheets nothing changes.
	io2 := &fakePilotIO{tree: notesTree()}
	g2, _ := newTestAgent(t, io2, &scripted{turns: []modelTurn{call("type_text", `{"text":"a\tb"}`), call("done", `{"summary":"ok"}`)}}, PilotConfig{})
	if _, err := g2.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if ty := io2.did("type"); len(ty) != 1 || ty[0]["realKeys"] != false {
		t.Fatalf("notes type: %v", ty)
	}
}

func TestPilotMultilineInMessagesAsks(t *testing.T) {
	g := &pilotAgent{cfg: normalizePilot(PilotConfig{})}
	g.tree = &pilotTree{App: "Messages", BundleID: "com.apple.MobileSMS"}
	if !g.needsApproval("type_text", pilotArgs{Text: "hi\nthere"}) {
		t.Fatal("a newline in Messages can send; it should ask")
	}
}

func TestPilotFormatCells(t *testing.T) {
	io := &fakePilotIO{tree: excelTree()}
	s := &scripted{turns: []modelTurn{
		call("format_cells", `{"styles":[{"range":"a1:c1","bold":true,"fill":"dark blue","color":"white","size":14},{"range":"C2:C40","numberFormat":"$#,##0.00","align":"right","autofit":true}]}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "format it", ""); err != nil {
		t.Fatal(err)
	}
	f := io.did("formatCells")
	if len(f) != 1 || len(*asked) != 0 {
		t.Fatalf("formatCells %v asked %v", f, *asked)
	}
	st := f[0]["styles"].([]map[string]any)
	if st[0]["range"] != "A1:C1" || st[0]["bold"] != true || len(st[0]["fill"].([]int)) != 3 || st[0]["fill"].([]int)[2] != 0x64 {
		t.Fatalf("style 1: %v", st[0])
	}
	if st[1]["numberFormat"] != "$#,##0.00" || st[1]["autofit"] != true || st[1]["align"] != "right" {
		t.Fatalf("style 2: %v", st[1])
	}
	for _, bad := range []string{`[{"range":"A1; do shell script"}]`, `[{"range":"A1","fill":"sparkly"}]`, `[{"range":"A1","align":"middle"}]`, `[]`} {
		var ss []cellStyle
		_ = json.Unmarshal([]byte(bad), &ss)
		if _, err := cleanStyles(ss); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestNoCallNudgeKeepsPlan(t *testing.T) {
	if n := noCallNudge(modelTurn{}); !strings.Contains(n, "Please call one of the tools") {
		t.Fatal(n)
	}
	plan := strings.Repeat("think ", 400) + "Step 1: select A1:C1 and make it bold."
	n := noCallNudge(modelTurn{Reasoning: plan, Finish: "length"})
	if !strings.Contains(n, "Step 1: select A1:C1") || !strings.Contains(n, "Don't plan again") || len(n) > 1600 {
		t.Fatalf("nudge: %d %q", len(n), n[:80])
	}
}

// stuckFrontIO reports Word in front no matter what, like a modal dialog would.
type stuckFrontIO struct{ *fakePilotIO }

func (s stuckFrontIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if cmd == "frontmost" {
		s.fakePilotIO.Call(ctx, cmd, args)
		return json.RawMessage(`{"app":"Microsoft Word","bundleId":"com.microsoft.Word","pid":1}`), nil
	}
	return s.fakePilotIO.Call(ctx, cmd, args)
}

func TestOpenAppSaysWhenItDidntComeForward(t *testing.T) {
	io := stuckFrontIO{&fakePilotIO{tree: notesTree()}}
	g, _ := newTestAgent(t, io, &scripted{}, PilotConfig{})
	got := g.confirmFront(context.Background(), "Excel")
	if !strings.Contains(got, "didn't come to the front") || !strings.Contains(got, "Microsoft Word") {
		t.Fatal(got)
	}
	if a := io.did("activate"); len(a) != 1 {
		t.Fatalf("should try activate once: %v", a)
	}
	if !sameAppName("Microsoft Excel", "Excel") || !sameAppName("Google Chrome", "google chrome") || sameAppName("Notes", "Excel") {
		t.Fatal("sameAppName")
	}
	// When the app is in front, open_app just says so.
	io2 := stuckFrontIO{&fakePilotIO{tree: notesTree()}}
	g2, _ := newTestAgent(t, io2, &scripted{}, PilotConfig{})
	if got := g2.confirmFront(context.Background(), "Microsoft Word"); got != "Opened Microsoft Word." {
		t.Fatal(got)
	}
	// Zoom calls itself "Zoom" but its file is zoom.us.
	zio := &fileFrontIO{&fakePilotIO{tree: notesTree()}}
	g3, _ := newTestAgent(t, zio, &scripted{}, PilotConfig{})
	if got := g3.confirmFront(context.Background(), "zoom.us"); got != "Opened zoom.us." {
		t.Fatal(got)
	}
}

type fileFrontIO struct{ *fakePilotIO }

func (s *fileFrontIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if cmd == "frontmost" {
		return json.RawMessage(`{"app":"Zoom","file":"zoom.us","bundleId":"us.zoom.xos","pid":1}`), nil
	}
	return s.fakePilotIO.Call(ctx, cmd, args)
}

func TestFillCellsAsksBeforeOverwritingData(t *testing.T) {
	excel := pilotTree{App: "Microsoft Excel", BundleID: "com.microsoft.Excel", Window: "Book1"}
	// Cells already hold data: Pilot asks, and on "no" nothing is written.
	io := &fakePilotIO{tree: excel, filled: "4|Budget"}
	s := &scripted{turns: []modelTurn{call("fill_cells", `{"rows":[["Item","Cost"],["Milk",3]]}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	if _, err := g.Run(context.Background(), "make a table", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked) == 0 || !strings.Contains((*asked)[0], "write over 4 filled cells") {
		t.Fatalf("no overwrite question: %v", *asked)
	}
	if len(io.did("fillCells")) != 0 {
		t.Fatal("filled even though the user said no")
	}
	// Empty cells: no question, filled straight away.
	io2 := &fakePilotIO{tree: excel, filled: "0|Book1"}
	s2 := &scripted{turns: []modelTurn{call("fill_cells", `{"rows":[["Item","Cost"]]}`), call("done", `{"summary":"ok"}`)}}
	g2, asked2 := newTestAgent(t, io2, s2, PilotConfig{})
	if _, err := g2.Run(context.Background(), "make a table", ""); err != nil {
		t.Fatal(err)
	}
	if len(*asked2) != 0 || len(io2.did("fillCells")) != 1 {
		t.Fatalf("empty range: asked %v, filled %d", *asked2, len(io2.did("fillCells")))
	}
}

func TestUserSpreadsheetAsksOnceEvenWithAllowAll(t *testing.T) {
	tree := pilotTree{App: "Microsoft Excel", BundleID: "com.microsoft.Excel", Window: "Household Budget 2026"}
	io := &fakePilotIO{tree: tree}
	s := &scripted{turns: []modelTurn{
		call("type_text", `{"text":"Budget"}`), call("type_text", `{"text":"x"}`), call("done", `{"summary":"ok"}`)}}
	g, asked := newTestAgent(t, io, s, PilotConfig{})
	g.allowAll = true
	_, _ = g.Run(context.Background(), "x", "")
	if len(*asked) == 0 || !strings.Contains((*asked)[0], "Household Budget 2026") {
		t.Fatalf("didn't ask: %v", *asked)
	}
	if len(io.did("type")) != 0 {
		t.Fatal("typed into the user's workbook after a no")
	}

	// Allowed once: the second write doesn't ask again.
	io2 := &fakePilotIO{tree: tree}
	s2 := &scripted{turns: []modelTurn{
		call("type_text", `{"text":"a"}`), call("type_text", `{"text":"b"}`), call("done", `{"summary":"ok"}`)}}
	g2, _ := newTestAgent(t, io2, s2, PilotConfig{})
	n := 0
	g2.approve = func(ctx context.Context, q, app string) (string, error) { n++; return "allow", nil }
	_, _ = g2.Run(context.Background(), "x", "")
	if n != 1 || len(io2.did("type")) != 2 {
		t.Fatalf("%d questions, %d typed", n, len(io2.did("type")))
	}

	// A new workbook doesn't ask.
	g3, _ := newTestAgent(t, &fakePilotIO{}, &scripted{}, PilotConfig{})
	for _, w := range []string{"Book8", "Book 2", "Untitled", "Untitled 3"} {
		g3.tree = &pilotTree{App: "Microsoft Excel", BundleID: "com.microsoft.Excel", Window: w}
		if g3.userSheet("fill_cells") != "" {
			t.Errorf("%s counted as the user's", w)
		}
	}
}
