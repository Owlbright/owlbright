package main

// Model testing: run a saved set of prompts against several models, one
// model at a time, and keep the answers, speed and the user's ratings.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type TestTarget struct {
	EndpointID string `json:"endpointId"`
	Model      string `json:"model"`
	Label      string `json:"label"`
}

type TestResult struct {
	Target int    `json:"target"`
	Prompt int    `json:"prompt"`
	Answer string `json:"answer"`
	Stats  *Stats `json:"stats,omitempty"`
	Error  string `json:"error,omitempty"`
	Rating int    `json:"rating"` // -1, 0, 1
}

type TestRun struct {
	ID         string       `json:"id"`
	SuiteName  string       `json:"suiteName"`
	Prompts    []string     `json:"prompts"`
	Targets    []TestTarget `json:"targets"`
	Results    []TestResult `json:"results"`
	Status     string       `json:"status"` // running | done | stopped
	Current    string       `json:"current,omitempty"`
	Unload     bool         `json:"unload"`
	Thinking   string       `json:"thinking,omitempty"`
	CreatedAt  int64        `json:"createdAt"`
	FinishedAt int64        `json:"finishedAt,omitempty"`
}

type TestRunSummary struct {
	ID        string `json:"id"`
	SuiteName string `json:"suiteName"`
	Models    int    `json:"models"`
	Prompts   int    `json:"prompts"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
}

type tester struct {
	mu      sync.Mutex
	running map[string]context.CancelFunc
}

func (a *App) testsDir() string { return filepath.Join(a.store.Dir(), "tests") }

func (a *App) saveRun(r *TestRun) error {
	return a.store.WriteData(filepath.Join(a.testsDir(), r.ID+".json"), r)
}

// RunTests starts a test run and returns its id. Progress arrives as
// "tests:progress" events carrying the whole run.
func (a *App) RunTests(suiteID string, targets []TestTarget, unload bool, thinking string) (string, error) {
	st := a.GetSettings()
	var suite *TestSuite
	for i := range st.TestSuites {
		if st.TestSuites[i].ID == suiteID {
			suite = &st.TestSuites[i]
		}
	}
	if suite == nil {
		return "", errors.New("pick a prompt set")
	}
	prompts := []string{}
	for _, p := range suite.Prompts {
		if strings.TrimSpace(p) != "" {
			prompts = append(prompts, p)
		}
	}
	if len(prompts) == 0 || len(targets) == 0 {
		return "", errors.New("choose at least one model and one prompt")
	}
	run := &TestRun{ID: "run-" + time.Now().Format("20060102-150405") + "-" + newID()[:4], SuiteName: suite.Name, Prompts: prompts,
		Targets: targets, Results: []TestResult{}, Status: "running", Unload: unload, Thinking: thinking, CreatedAt: time.Now().UnixMilli()}
	ctx, cancel := context.WithCancel(context.Background())
	a.tests.mu.Lock()
	if a.tests.running == nil {
		a.tests.running = map[string]context.CancelFunc{}
	}
	a.tests.running[run.ID] = cancel
	a.tests.mu.Unlock()
	_ = a.saveRun(run)
	go a.runTests(ctx, run)
	return run.ID, nil
}

func (a *App) runTests(ctx context.Context, run *TestRun) {
	var mu sync.Mutex
	progress := func(fn func()) {
		mu.Lock()
		fn()
		snap := *run
		snap.Results = append([]TestResult{}, run.Results...)
		mu.Unlock()
		a.emit("tests:progress", snap)
	}
	defer func() {
		a.tests.mu.Lock()
		delete(a.tests.running, run.ID)
		a.tests.mu.Unlock()
		progress(func() {
			run.Current = ""
			run.FinishedAt = time.Now().UnixMilli()
			if ctx.Err() != nil {
				run.Status = "stopped"
			} else {
				run.Status = "done"
			}
		})
		_ = a.saveRun(run)
	}()
	for ti, t := range run.Targets {
		ep, err := a.endpoint(t.EndpointID)
		if err != nil {
			for pi := range run.Prompts {
				progress(func() { run.Results = append(run.Results, TestResult{Target: ti, Prompt: pi, Error: err.Error()}) })
			}
			continue
		}
		model := t.Model
		if model == "" {
			model = ep.Model
		}
		progress(func() { run.Current = "Loading " + t.Label + "…" })
		release, err := a.prepareEndpoint(ctx, ep, func(s string) { progress(func() { run.Current = t.Label + ": " + s }) })
		if ctx.Err() != nil {
			return
		}
		for pi, prompt := range run.Prompts {
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				progress(func() { run.Results = append(run.Results, TestResult{Target: ti, Prompt: pi, Error: err.Error()}) })
				continue
			}
			progress(func() { run.Current = fmt.Sprintf("%s · prompt %d of %d", t.Label, pi+1, len(run.Prompts)) })
			p := a.resolveParams(ep, model, &Params{Thinking: run.Thinking})
			opt := chatOptions{Model: model, Temperature: p.Temperature, MaxTokens: p.MaxTokens, Thinking: p.Thinking, Kind: ep.Kind, ContextTokens: ep.ContextTokens}
			col := &collector{}
			done := NewChatService(col.emit).run(ctx, ep, opt, []oaMessage{{Role: "user", Content: prompt}}, run.ID)
			if ctx.Err() != nil {
				break
			}
			progress(func() {
				run.Results = append(run.Results, TestResult{Target: ti, Prompt: pi, Answer: col.text(), Stats: done.Stats, Error: done.Error})
			})
			_ = a.saveRun(run)
		}
		if release != nil {
			release()
		}
		if run.Unload && ti < len(run.Targets)-1 {
			a.unloadEndpointModel(ep, model)
		}
	}
}

// unloadEndpointModel frees memory used by a model after its test turn.
func (a *App) unloadEndpointModel(ep Endpoint, model string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, m := range a.loadedModels(ctx, a.GetSettings()) {
		if m.EndpointID == ep.ID && m.CanUnload && (ep.Kind == "ds4" || model == "" || m.Name == model || m.ID == model || strings.HasPrefix(m.ID, model)) {
			_ = a.UnloadModel(m.Source, m.EndpointID, m.ID)
		}
	}
}

func (a *App) StopTests(id string) {
	a.tests.mu.Lock()
	cancel := a.tests.running[id]
	a.tests.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) ListTestRuns() ([]TestRunSummary, error) {
	files, _ := filepath.Glob(filepath.Join(a.testsDir(), "*.json"))
	out := []TestRunSummary{}
	for _, f := range files {
		r, err := a.readRun(f)
		if err != nil {
			continue
		}
		out = append(out, TestRunSummary{ID: r.ID, SuiteName: r.SuiteName, Models: len(r.Targets), Prompts: len(r.Prompts), Status: r.Status, CreatedAt: r.CreatedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

func (a *App) readRun(path string) (*TestRun, error) {
	b, err := a.store.ReadData(path)
	if err != nil {
		return nil, err
	}
	var r TestRun
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (a *App) runPath(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", errors.New("bad run id")
	}
	return filepath.Join(a.testsDir(), id+".json"), nil
}

func (a *App) GetTestRun(id string) (*TestRun, error) {
	p, err := a.runPath(id)
	if err != nil {
		return nil, err
	}
	return a.readRun(p)
}

// RateTestResult stores a thumbs up (1), down (-1) or clears it (0).
func (a *App) RateTestResult(id string, target, prompt, rating int) (*TestRun, error) {
	r, err := a.GetTestRun(id)
	if err != nil {
		return nil, err
	}
	for i := range r.Results {
		if r.Results[i].Target == target && r.Results[i].Prompt == prompt {
			r.Results[i].Rating = rating
		}
	}
	return r, a.saveRun(r)
}

func (a *App) DeleteTestRun(id string) error {
	p, err := a.runPath(id)
	if err != nil {
		return err
	}
	a.StopTests(id)
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
