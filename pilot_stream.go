package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Streaming tool calls: Pilot runs each tool call as soon as the model has
// finished writing it, so the first click happens while the model is still
// writing the second one. Anything unexpected falls back to the plain,
// non-streamed request.

// errNoStream means this endpoint isn't streamed for Pilot; use completeTools.
var errNoStream = errors.New("streaming isn't available for this model server")

// streamedKinds are the servers whose streamed tool calls Pilot reads. Local
// servers are left out: with LM Studio, Holo 3.1 and Qwen4 failed the drag,
// hover and Excel format tasks with streaming on and passed them with it off
// (test set, 30 Dec 2026), and a local reply is short enough that streaming
// saves little.
var streamedKinds = map[string]bool{"openai": true, "anthropic": true}

// streamTools asks for one answer with tools and calls onCall for each tool
// call the moment its arguments are complete. When onCall returns false the
// rest of the reply is dropped. It returns the whole turn (every call seen,
// in order) and how long the first token took.
func (c *ChatService) streamTools(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef, onCall func(oaToolCall) bool) (modelTurn, time.Duration, error) {
	if !streamedKinds[ep.Kind] {
		return modelTurn{}, 0, errNoStream
	}
	if isClaude(ep) {
		return c.claudeStreamTools(ctx, ep, opt, msgs, tools, onCall)
	}
	body := map[string]any{"messages": msgs, "stream": true}
	if opt.Model != "" {
		body["model"] = opt.Model
	}
	if opt.Temperature > 0 {
		body["temperature"] = opt.Temperature
	}
	applyGenParams(body, opt)
	if len(tools) > 0 {
		defs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			defs = append(defs, map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": t.Parameters,
			}})
		}
		body["tools"] = defs
	}
	adaptOpenAI(ep, body)
	payload, _ := json.Marshal(body)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(sctx, "POST", strings.TrimRight(ep.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return modelTurn{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	start := time.Now()
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return modelTurn{}, 0, ctx.Err()
		}
		return modelTurn{}, 0, errors.New(friendlyConnError(ep, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4000))
		return modelTurn{}, 0, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		// The server ignored stream:true. Don't guess at its format.
		return modelTurn{}, 0, errNoStream
	}
	s := newCallStream(onCall)
	var ttft time.Duration
	var content, reasoning strings.Builder
	var streamErr string
	perr := parseSSE(resp.Body, func(r chunk) {
		if s.halted {
			return
		}
		if r.Error != nil {
			streamErr = r.Error.Message
			return
		}
		for _, ch := range r.Choices {
			d := ch.Delta
			if ttft == 0 && (d.Content != "" || d.reasoning() != "" || len(d.ToolCalls) > 0) {
				ttft = time.Since(start)
			}
			content.WriteString(d.Content)
			reasoning.WriteString(d.reasoning())
			s.add(d.ToolCalls)
			if ch.FinishReason != "" {
				s.finish = ch.FinishReason
			}
		}
		if s.halted {
			cancel()
		}
	})
	if streamErr != "" && len(s.fired) == 0 {
		return modelTurn{}, ttft, errors.New(streamErr)
	}
	if perr != nil && !s.halted && ctx.Err() == nil && len(s.fired) == 0 {
		return modelTurn{}, ttft, fmt.Errorf("stream ended early: %w", perr)
	}
	if ctx.Err() != nil {
		return modelTurn{}, ttft, ctx.Err()
	}
	if !s.halted {
		s.flush(s.finish != "length")
	}
	t := modelTurn{Content: content.String(), Reasoning: reasoning.String(), Finish: s.finish, Calls: s.calls()}
	if s.halted {
		t.Finish = "halted"
	}
	return t, ttft, nil
}

// callStream gathers streamed tool-call pieces and hands each call on once
// its arguments form a whole JSON object, or the next call has started.
type callStream struct {
	acc    map[int]*callAcc
	fired  map[int]oaToolCall
	order  []int
	onCall func(oaToolCall) bool
	halted bool
	finish string
}

func newCallStream(onCall func(oaToolCall) bool) *callStream {
	return &callStream{acc: map[int]*callAcc{}, fired: map[int]oaToolCall{}, onCall: onCall}
}

func (s *callStream) add(d []toolDelta) {
	if len(d) == 0 {
		return
	}
	before := len(s.acc)
	mergeToolDeltas(s.acc, d)
	for idx, a := range s.acc {
		if a.order >= before {
			s.order = append(s.order, idx)
		}
	}
	sort.SliceStable(s.order, func(i, j int) bool { return s.acc[s.order[i]].order < s.acc[s.order[j]].order })
	s.flush(false)
}

// flush fires every call that is complete, in order. At the end of the
// stream (all) the last one is fired too if its arguments read as JSON.
func (s *callStream) flush(all bool) {
	for i, idx := range s.order {
		if s.halted {
			return
		}
		if _, done := s.fired[idx]; done {
			continue
		}
		a := s.acc[idx]
		args := strings.TrimSpace(a.args.String())
		later := i < len(s.order)-1
		whole := strings.HasPrefix(args, "{") && json.Valid([]byte(args))
		if a.name == "" || !(whole || later || all) {
			return // calls run in order: wait for this one
		}
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			// Cut off or broken: hand it on as is; act reports the bad JSON.
			if !later && !all {
				return
			}
		}
		id := a.id
		if id == "" {
			id = "call_" + strings.ReplaceAll(newID(), "-", "")
		}
		call := oaToolCall{ID: id, Type: "function", Function: oaFunction{Name: a.name, Arguments: args}}
		s.fired[idx] = call
		if s.onCall != nil && !s.onCall(call) {
			s.halted = true
			return
		}
	}
}

func (s *callStream) calls() []oaToolCall {
	var out []oaToolCall
	for _, idx := range s.order {
		if c, ok := s.fired[idx]; ok {
			out = append(out, c)
		}
	}
	return out
}

// claudeStreamTools streams a Claude reply and runs each tool_use block as
// soon as Claude closes it.
func (c *ChatService) claudeStreamTools(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef, onCall func(oaToolCall) bool) (modelTurn, time.Duration, error) {
	p, err := claudeParams(opt, msgs, tools, true)
	if err != nil {
		return modelTurn{}, 0, err
	}
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := claudeClient(ep)
	start := time.Now()
	var ttft time.Duration
	stream := client.Beta.Messages.NewStreaming(sctx, p)
	defer stream.Close()
	msg := anthropic.BetaMessage{}
	var fired []oaToolCall
	halted := false
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			if len(fired) > 0 {
				break
			}
			return modelTurn{}, ttft, errors.New("could not read Claude's reply: " + err.Error())
		}
		if ttft == 0 && ev.Type == "content_block_delta" {
			ttft = time.Since(start)
		}
		if ev.Type != "content_block_stop" || halted {
			continue
		}
		i := int(ev.Index)
		if i < 0 || i >= len(msg.Content) || msg.Content[i].Type != "tool_use" {
			continue
		}
		b := msg.Content[i]
		args := string(b.Input)
		if args == "" || args == "null" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			continue // claudeTurn reports it at the end
		}
		call := oaToolCall{ID: b.ID, Type: "function", Function: oaFunction{Name: b.Name, Arguments: args}}
		fired = append(fired, call)
		if onCall != nil && !onCall(call) {
			halted = true
			cancel()
			break
		}
	}
	if ctx.Err() != nil {
		return modelTurn{}, ttft, ctx.Err()
	}
	if halted {
		return modelTurn{Calls: fired, Finish: "halted"}, ttft, nil
	}
	if err := stream.Err(); err != nil {
		if len(fired) > 0 {
			return modelTurn{Calls: fired, Finish: "halted"}, ttft, nil
		}
		return modelTurn{}, ttft, claudeError(ep, err)
	}
	turn, terr := claudeTurn(&msg)
	if terr != nil && len(fired) == 0 {
		return modelTurn{}, ttft, terr
	}
	// Keep the calls already run; claudeTurn may drop a cut-off last one.
	if len(fired) > 0 {
		seen := map[string]bool{}
		for _, f := range fired {
			seen[f.ID] = true
		}
		for _, c := range turn.Calls {
			if !seen[c.ID] {
				fired = append(fired, c)
			}
		}
		turn.Calls = fired
	}
	return turn, ttft, nil
}
