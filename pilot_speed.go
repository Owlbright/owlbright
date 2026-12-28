package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Pilot speed: make sure the model has room for a step plus screenshot, and
// warm it up while the user is still talking so the system prompt and tools
// are already in LM Studio's prompt cache.
//
// Measured on an Apple Silicon Mac with Qwen3.8-27B (December 2026): keeping the history
// append-only to preserve the cache was slower (15.2s vs 12.7s over four
// steps), because each new screen is ~2,000 tokens either way and a longer
// context slows every step. So Pilot still drops old element lists each step
// (budget 0); the budget mode stays for servers where that trade-off differs.

// pilotContext is the context Pilot asks LM Studio to load its model with:
// a 2,000-token system prompt and tools, a 2,000-token screen, a screenshot
// and the history of a long task fit with room to spare. LM Studio's default
// of 8K can overflow on long tasks.
const pilotContext = 16384

// pilotBudget is how many prompt tokens a history may reach before old
// element lists are dropped in one go, for a model with this much context.
func pilotBudget(contextTokens int) int {
	if contextTokens <= 0 {
		contextTokens = 8192
	}
	b := contextTokens * 6 / 10
	if b < 4000 {
		b = 4000
	}
	return b
}

// estimateTokens is a rough count for a message list: about 3.5 characters
// a token for text, and a flat cost for each image.
func estimateTokens(msgs []oaMessage) int {
	chars, images := 0, 0
	for _, m := range msgs {
		switch c := m.Content.(type) {
		case *string:
			if c != nil {
				chars += len(*c)
			}
		case string:
			chars += len(c)
		case []any:
			for _, p := range c {
				if mp, ok := p.(map[string]any); ok {
					if mp["type"] == "image_url" {
						images++
					} else if t, ok := mp["text"].(string); ok {
						chars += len(t)
					}
				}
			}
		}
		for _, tc := range m.ToolCalls {
			chars += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	return chars*10/35 + images*900
}

func sameModelKey(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == b {
		return true
	}
	tail := func(s string) string { return s[strings.LastIndex(s, "/")+1:] }
	return tail(a) == tail(b)
}

var lmLoadMu sync.Mutex // one reload at a time

// lmEnsureContext makes sure LM Studio has the model loaded with at least
// want tokens of context, reloading it once if it was loaded with less.
// It returns the context the model ends up with (0 if unknown).
func lmEnsureContext(ctx context.Context, ep Endpoint, model string, want int, status func(string)) (int, error) {
	if ep.Kind != "lmstudio" || model == "" {
		return 0, nil
	}
	lmLoadMu.Lock()
	defer lmLoadMu.Unlock()
	models, err := lmStudioModels(ctx, ep)
	if err != nil {
		return 0, err
	}
	var found *lmModel
	for i := range models {
		if sameModelKey(models[i].Key, model) {
			found = &models[i]
			break
		}
	}
	if found == nil {
		return 0, nil // not an LM Studio key we know; let LM Studio decide
	}
	for _, in := range found.LoadedInstances {
		if in.Config.ContextLength >= want {
			return in.Config.ContextLength, nil
		}
	}
	if status != nil {
		status("Loading the model with room for longer tasks (only this once)…")
	}
	for _, in := range found.LoadedInstances {
		if err := lmPost(ctx, ep, "/api/v1/models/unload", map[string]any{"instance_id": in.ID}, nil); err != nil {
			return in.Config.ContextLength, fmt.Errorf("couldn't reload the model: %w", err)
		}
	}
	var out struct {
		LoadConfig struct {
			ContextLength int `json:"context_length"`
		} `json:"load_config"`
	}
	if err := lmPost(ctx, ep, "/api/v1/models/load", map[string]any{"model": found.Key, "context_length": want, "echo_load_config": true}, &out); err != nil {
		return 0, fmt.Errorf("couldn't load the model: %w", err)
	}
	return out.LoadConfig.ContextLength, nil
}

func lmPost(ctx context.Context, ep Endpoint, path string, body, out any) error {
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute) // loading a big model takes a while
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", rootURL(ep)+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("LM Studio answered %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// pilotResolve picks the endpoint and models Pilot will use.
func (a *App) pilotResolve(ctx context.Context, cfg PilotConfig) (ep Endpoint, model, fast string, err error) {
	ep, model, err = a.pilotModel(cfg)
	if err != nil {
		return
	}
	if ep.Kind == "lmstudio" {
		strong, small, perr := lmStudioVisionModels(ctx, ep)
		if model == "" && perr == nil {
			if strong == "" && cfg.Screenshots != "never" {
				err = fmt.Errorf("LM Studio has no vision model downloaded. Download one (for example Qwen3.8-27B) in LM Studio or Owlbright's model library, then try again")
				return
			}
			model = strong
		}
		switch cfg.FastModel {
		case "", "off":
		case "auto":
			if small != model {
				fast = small
			}
		default:
			fast = cfg.FastModel
		}
	} else if cfg.FastModel != "" && cfg.FastModel != "auto" && cfg.FastModel != "off" {
		fast = cfg.FastModel
	}
	return
}

// pilotExtra is the MCP tools Pilot shares with chat, when tools are on.
// Image and video generation stay out: they unload the model mid-task.
func (a *App) pilotExtra() pilotExtraTools {
	if a.mcp == nil || !a.GetSettings().ToolsEnabled {
		return nil
	}
	return toolBridge{a: a}
}

func pilotOptions(cfg PilotConfig, ep Endpoint, model string) chatOptions {
	maxTokens := 1500
	if cfg.Thinking == "on" {
		maxTokens = 8000
	}
	return chatOptions{Model: model, Temperature: 0.3, Thinking: cfg.Thinking, Kind: ep.Kind, MaxTokens: maxTokens}
}

// pilotWarm runs when the bar opens: while the user speaks, make sure the
// model is loaded with enough context and read Pilot's system prompt and
// tools into its cache, so the first step starts faster.
func (a *App) pilotWarm() {
	cfg := a.GetSettings().Pilot
	m := &a.pilot
	m.mu.Lock()
	if !cfg.Enabled || m.running || time.Since(m.warmAt) < 90*time.Second {
		m.mu.Unlock()
		return
	}
	m.warmAt = time.Now()
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ep, model, _, err := a.pilotResolve(ctx, cfg)
	if err != nil || isCloud(ep) || !reachable(ep) {
		// The task itself reports problems; warming is best effort. Cloud
		// models aren't warmed: each call costs money.
	}
	if n, err := lmEnsureContext(ctx, ep, model, pilotContext, nil); err == nil && n > 0 {
		m.mu.Lock()
		m.ctxTokens, m.ctxModel = n, model
		m.mu.Unlock()
	}
	opt := pilotOptions(cfg, ep, model)
	opt.MaxTokens = 1
	tools, system := pilotAllTools(a.pilotExtra()), pilotSystem
	_, _ = a.chat.completeTools(ctx, ep, opt, []oaMessage{{Role: "system", Content: strp(system)}, {Role: "user", Content: strp("Ready.")}}, tools)
}
