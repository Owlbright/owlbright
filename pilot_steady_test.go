package main

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// seenText is everything the model was sent, for checking what Pilot told it.
func seenText(s *scripted) string {
	var b strings.Builder
	for _, msgs := range s.seen {
		for _, m := range msgs {
			b.WriteString(contentText(m.Content))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func steadyIO(settle string) *fakePilotIO {
	tree := notesTree()
	for i := range tree.Nodes {
		tree.Nodes[i].Frame = []int{100 + 60*i, 100, 50, 24}
	}
	return &fakePilotIO{tree: tree, answers: map[string]string{
		"settle.mark": `{"ok":true}`,
		"settle":      settle,
	}}
}

func TestPilotNoEffectEndsTheTurn(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":0,"total":1000}`)
	s := &scripted{turns: []modelTurn{
		calls([2]string{"click", `{"id":7}`}, [2]string{"press_key", `{"keys":"return"}`}),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "share", "")
	text := seenText(s)
	if !strings.Contains(text, "Nothing on the screen changed") || !strings.Contains(text, "no visible effect") {
		t.Fatalf("no-effect not reported: %s", text)
	}
	if slices.Contains(io.calls, "key") {
		t.Fatal("the second call ran after a no-op")
	}
}

// A focus ring or a few letters change no thumbnail cell but do change
// full-size pixels: that is not "nothing happened" (seen live: clicks on
// Submit, a grid and Excel's name box were refused, and tasks ended stuck).
func TestPilotSmallChangeIsAnEffect(t *testing.T) {
	for _, c := range []struct {
		settle string
		noEff  bool
	}{
		{`{"ok":true,"changed":0,"total":1000,"fine":40}`, false},
		{`{"ok":true,"changed":0,"total":1000,"fine":-1}`, false},
		{`{"ok":true,"changed":0,"total":1000,"fine":3}`, true},
		{`{"ok":true,"changed":0,"total":1000,"fine":0}`, true},
	} {
		io := steadyIO(c.settle)
		s := &scripted{turns: []modelTurn{
			calls([2]string{"click", `{"id":7}`}, [2]string{"press_key", `{"keys":"return"}`}),
			call("done", `{"summary":"ok"}`),
		}}
		g, _ := newTestAgent(t, io, s, PilotConfig{})
		_, _ = g.Run(context.Background(), "share", "")
		if got := strings.Contains(seenText(s), "Nothing on the screen changed"); got != c.noEff {
			t.Errorf("%s: no-effect reported %v, want %v", c.settle, got, c.noEff)
		}
	}
}

func TestPilotBigChangeSkipsTheRest(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":400,"total":1000}`)
	s := &scripted{turns: []modelTurn{
		calls([2]string{"click", `{"id":0}`}, [2]string{"click", `{"id":7}`}),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "new note", "")
	if !strings.Contains(seenText(s), "changed a lot") {
		t.Fatal("big change not reported")
	}
	n := 0
	for _, c := range io.calls {
		if c == "press" || c == "click" {
			n++
		}
	}
	if n > 1 {
		t.Fatalf("the second click ran on the old screen: %v", io.calls)
	}
}

func TestPilotRepeatedNoOpIsRefused(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":0,"total":1000}`)
	s := &scripted{turns: []modelTurn{
		call("click", `{"id":7}`), call("click", `{"id":7}`), call("click", `{"id":7}`),
		call("done", `{"summary":"ok"}`),
	}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "share", "")
	if !strings.Contains(seenText(s), "already tried exactly this on this same screen") {
		t.Fatal("third identical no-op not refused")
	}
}

func TestPilotPatchChangedRefusesPointClick(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":5,"total":1000}`)
	io.answers["patch"] = `{"ok":true,"same":false}`
	io.answers["elementAt"] = `{"label":"Photo"}`
	s := &scripted{turns: []modelTurn{call("look", `{}`), call("click_at", `{"x":500,"y":500}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "click the thing", "")
	if !strings.Contains(seenText(s), "the screen around that point changed") {
		t.Fatalf("changed patch not refused: %v", io.calls)
	}
}

func TestPilotCoveredClickIsRefused(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":5,"total":1000}`)
	io.answers["ownerAt"] = `{"app":"Zoom","bundleId":"us.zoom.xos"}`
	s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "new note", "")
	if !strings.Contains(seenText(s), "a window of Zoom covers that spot") || !slices.Contains(io.calls, "activate") {
		t.Fatalf("covered click not handled: %v", io.calls)
	}
}

func TestPilotSlowToolsSettleLonger(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":500,"total":1000}`)
	s := &scripted{turns: []modelTurn{call("open_app", `{"name":"Notes"}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, _ = g.Run(context.Background(), "do the plan", "")
	for i, c := range io.calls {
		if c == "settle" && io.args[i]["maxMs"] == 2400 {
			return
		}
	}
	t.Fatalf("open_app didn't wait for a slow launch: %v %v", io.calls, io.args)
}

// Faults: the helper stops typing because focus moved, then a surprise
// dialog appears. Pilot must report both and keep going, not crash or loop.
func TestPilotFaultsFocusStolenThenDialog(t *testing.T) {
	io := steadyIO(`{"ok":true,"changed":5,"total":1000}`)
	io.fail = map[string]string{"setText": "Messages came to the front after 20 of 40 characters, so typing stopped before the rest went there. Look at the screen again"}
	s := &scripted{turns: []modelTurn{call("type_text", `{"id":2,"text":"a long sentence that gets interrupted ok"}`), call("look", `{}`), call("done", `{"summary":"stopped"}`)}}
	s.before = func(i int) {
		if i == 1 {
			io.mu.Lock()
			io.tree.Nodes = append(io.tree.Nodes, pilotNode{ID: 8, Role: "button", Label: "Delete", InDialog: true})
			io.tree.Modal = &struct {
				Kind  string `json:"kind"`
				Title string `json:"title"`
			}{Kind: "sheet", Title: "Delete this note?"}
			io.mu.Unlock()
		}
	}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	_, err := g.Run(context.Background(), "write it", "")
	text := seenText(s)
	if err != nil || !strings.Contains(text, "came to the front") || !strings.Contains(text, "Delete this note?") {
		t.Fatalf("faults not reported (%v) %v: %s", err, io.calls, text[strings.LastIndex(text, "Task:"):])
	}
}
