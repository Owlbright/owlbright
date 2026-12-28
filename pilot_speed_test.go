package main

import (
	"context"
	"errors"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPilotHistoryAppendOnly(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click", `{"id":7}`), call("click", `{"id":7}`), call("click", `{"id":3}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.budget = 100000
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	// Each request must start with the previous request unchanged, so the
	// server's prompt cache stays valid.
	for i := 1; i < len(s.seen); i++ {
		prev, cur := s.seen[i-1], s.seen[i]
		a, _ := json.Marshal(prev)
		b, _ := json.Marshal(cur[:len(prev)])
		if string(a) != string(b) {
			t.Fatalf("request %d rewrote earlier messages", i)
		}
	}
	// The fake screen never changes, so later looks are one line.
	last := s.seen[len(s.seen)-1]
	text := last[len(last)-1].Content.([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "hasn't changed") || strings.Contains(text, "Elements:") {
		t.Fatalf("unchanged screen sent in full: %s", text)
	}
}

func TestPilotCompactsOverBudget(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	s := &scripted{turns: []modelTurn{call("click", `{"id":7}`), call("click", `{"id":7}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io, s, PilotConfig{})
	g.budget = 10 // tiny: compacts every step, like before
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	last := s.seen[len(s.seen)-1]
	full := 0
	for _, m := range last {
		if parts, ok := m.Content.([]any); ok && isFullObservation(parts) {
			full++
		}
	}
	if full != 1 {
		t.Fatalf("want exactly one full element list kept, have %d", full)
	}
}

func TestEstimateTokens(t *testing.T) {
	msgs := []oaMessage{{Role: "system", Content: strp(strings.Repeat("a", 3500))}, {Role: "user", Content: []any{
		map[string]any{"type": "text", "text": strings.Repeat("b", 350)},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "x"}},
	}}}
	if n := estimateTokens(msgs); n < 1900 || n > 2100 {
		t.Fatalf("estimate %d", n)
	}
	if pilotBudget(32768) < 19000 || pilotBudget(0) != 4915 && pilotBudget(0) < 4000 {
		t.Fatalf("budgets %d %d", pilotBudget(32768), pilotBudget(0))
	}
	if !sameModelKey("qwen/qwen3.8-27b", "qwen3.8-27b") || sameModelKey("qwen/qwen3.8-27b", "qwen/qwen3.8-8b") {
		t.Fatal("model key matching")
	}
}

func TestLMEnsureContext(t *testing.T) {
	var mu sync.Mutex
	ctxLen, calls := 8192, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.Path+" "+string(body))
		switch r.URL.Path {
		case "/api/v1/models":
			inst := `[]`
			if ctxLen > 0 {
				inst = `[{"id":"qwen/qwen3.8-27b","config":{"context_length":` + itoa(ctxLen) + `}}]`
			}
			io.WriteString(w, `{"models":[{"type":"llm","key":"qwen/qwen3.8-27b","loaded_instances":`+inst+`}]}`)
		case "/api/v1/models/unload":
			ctxLen = 0
			io.WriteString(w, `{"instance_id":"qwen/qwen3.8-27b"}`)
		case "/api/v1/models/load":
			var in struct {
				ContextLength int `json:"context_length"`
			}
			json.Unmarshal(body, &in)
			ctxLen = in.ContextLength
			io.WriteString(w, `{"status":"loaded","load_config":{"context_length":`+itoa(ctxLen)+`}}`)
		}
	}))
	defer srv.Close()
	ep := Endpoint{Kind: "lmstudio", BaseURL: srv.URL + "/v1"}
	said := ""
	n, err := lmEnsureContext(context.Background(), ep, "qwen3.8-27b", pilotContext, func(s string) { said = s })
	if err != nil || n != pilotContext || said == "" {
		t.Fatalf("reload: n=%d err=%v said=%q calls=%v", n, err, said, calls)
	}
	if len(calls) != 3 || !strings.Contains(calls[1], "unload") || !strings.Contains(calls[2], `"context_length":`+itoa(pilotContext)) {
		t.Fatalf("calls %v", calls)
	}
	calls = nil
	if n, err := lmEnsureContext(context.Background(), ep, "qwen/qwen3.8-27b", pilotContext, nil); err != nil || n != pilotContext || len(calls) != 1 {
		t.Fatalf("already big enough should only list: n=%d err=%v calls=%v", n, err, calls)
	}
	// Other servers and unknown models are left alone.
	if n, _ := lmEnsureContext(context.Background(), Endpoint{Kind: "ollama", BaseURL: srv.URL}, "x", pilotContext, nil); n != 0 {
		t.Fatal("touched a non-LM Studio endpoint")
	}
	calls = nil
	if n, _ := lmEnsureContext(context.Background(), ep, "other/model", pilotContext, nil); n != 0 || len(calls) != 1 {
		t.Fatalf("unknown model: %v", calls)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestPilotPrunesChangedScreens(t *testing.T) {
	// When the screen changes every step, only the newest list is kept.
	io := &changingTreeIO{fakePilotIO: &fakePilotIO{tree: notesTree()}}
	s := &scripted{turns: []modelTurn{call("click", `{"id":7}`), call("click", `{"id":7}`), call("done", `{"summary":"ok"}`)}}
	g, _ := newTestAgent(t, io.fakePilotIO, s, PilotConfig{})
	g.io = io
	if _, err := g.Run(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	full := 0
	for _, m := range s.seen[len(s.seen)-1] {
		if parts, ok := m.Content.([]any); ok && isFullObservation(parts) {
			full++
		}
	}
	if full != 1 {
		t.Fatalf("want one full list, have %d", full)
	}
}

type changingTreeIO struct {
	*fakePilotIO
	n int
}

func (c *changingTreeIO) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if cmd == "tree" {
		c.n++
		tr := notesTree()
		tr.Window = "view " + itoa(c.n)
		c.fakePilotIO.tree = tr
	}
	return c.fakePilotIO.Call(ctx, cmd, args)
}

func TestContextOverflowIsNotCalledBlindness(t *testing.T) {
	e := pilotModelError(errors.New(`400 Bad Request: {"error":"The number of tokens to keep from the initial prompt is greater than the context length (image input). Not supported"}`))
	if strings.Contains(e.Error(), "screenshots") || !strings.Contains(e.Error(), "context") {
		t.Fatal(e)
	}
}
