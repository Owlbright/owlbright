package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// dyingIO answers normally for the first n commands, then like the real
// helper after its process ended: every command fails.
type dyingIO struct {
	inner *fakePilotIO
	mu    sync.Mutex
	n     int
}

func (d *dyingIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	d.mu.Lock()
	d.n--
	dead := d.n < 0
	d.mu.Unlock()
	if dead {
		return nil, errors.New("the Pilot helper stopped")
	}
	return d.inner.Call(ctx, cmd, args)
}

// TestPilotHelperDiesMidTask: when the helper dies, the task stops with
// errHelperGone instead of crashing (a nil element list crashed the app) or
// carrying on blind and reporting done.
func TestPilotHelperDiesMidTask(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 5, 8, 12} {
		io := steadyIO(`{"ok":true,"changed":5,"total":1000}`)
		s := &scripted{turns: []modelTurn{call("click", `{"id":2}`), call("click_at", `{"x":500,"y":500}`), call("type_text", `{"id":2,"text":"hi"}`), call("done", `{"summary":"x"}`)}}
		g, _ := newTestAgent(t, &dyingIO{inner: io, n: n}, s, PilotConfig{})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t0 := time.Now()
		_, err := g.Run(ctx, "do it", "")
		cancel()
		if err != errHelperGone {
			t.Errorf("dies after %d commands: got %v, want the helper-stopped error", n, err)
		}
		if time.Since(t0) > 10*time.Second {
			t.Errorf("dies after %d commands: the task kept going for %v", n, time.Since(t0))
		}
	}
}

// In a browser a button gets a real pointer click, not an accessibility
// press: Chrome said a press on a hover menu's button worked while the
// page never saw the click. Elsewhere buttons are still pressed.
func TestPilotWebButtonsGetRealClicks(t *testing.T) {
	for _, c := range []struct {
		app, bundle, want string
	}{
		{"Google Chrome", "com.google.Chrome", "click"},
		{"Notes", "com.apple.Notes", "press"},
	} {
		io := &fakePilotIO{tree: pilotTree{App: c.app, BundleID: c.bundle, Nodes: []pilotNode{{ID: 0, Role: "button", Label: "Settings", Frame: []int{100, 100, 80, 24}}}}}
		s := &scripted{turns: []modelTurn{call("click", `{"id":0}`), call("done", `{"summary":"ok"}`)}}
		g, _ := newTestAgent(t, io, s, PilotConfig{})
		_, _ = g.Run(context.Background(), "click settings", "")
		io.mu.Lock()
		calls := slices.Clone(io.calls)
		io.mu.Unlock()
		if !slices.Contains(calls, c.want) {
			t.Errorf("%s: want a %s, got %v", c.app, c.want, calls)
		}
	}
}
