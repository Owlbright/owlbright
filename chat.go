package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxToolRounds = 25

// ToolProvider gives the chat loop its tools. The app implements it with the
// MCP manager and the user's approval settings.
// mediaCaller is implemented by providers that offer image and video tools.
type mediaCaller interface {
	CallMedia(ctx context.Context, name, args string, progress func(string)) (string, []MediaFile, bool, error)
}

type ToolProvider interface {
	ToolDefs() []ToolDef
	Describe(name string) (server, tool string, ok bool)
	NeedsApproval(name string) bool
	AlwaysAllow(name string)
	CallTool(ctx context.Context, name, args string) (string, bool, error)
}

// ChatService streams replies from OpenAI-style /chat/completions endpoints
// and runs tool calls in between.
type ChatService struct {
	emit      Emitter
	client    *http.Client
	mu        sync.Mutex
	streams   map[string]context.CancelFunc
	approvals map[string]chan string // streamID/callID -> decision
}

func NewChatService(emit Emitter) *ChatService {
	return &ChatService{
		emit:      emit,
		client:    &http.Client{}, // no timeout: replies can stream for minutes
		streams:   map[string]context.CancelFunc{},
		approvals: map[string]chan string{},
	}
}

type DeltaEvent struct {
	StreamID  string `json:"streamId"`
	Content   string `json:"content,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
}

type ToolEvent struct {
	StreamID string   `json:"streamId"`
	Call     ToolCall `json:"call"`
}

type SegmentEvent struct {
	StreamID string `json:"streamId"`
}

type DoneEvent struct {
	StreamID     string `json:"streamId"`
	Error        string `json:"error,omitempty"`
	Stopped      bool   `json:"stopped,omitempty"`
	FinishReason string `json:"finishReason,omitempty"`
	Model        string `json:"model,omitempty"`
	Stats        *Stats `json:"stats,omitempty"`
}

type StatusEvent struct {
	StreamID string `json:"streamId"`
	Text     string `json:"text"`
}

type oaFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type oaToolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaMessage struct {
	Role             string       `json:"role"`
	Content          any          `json:"content"` // nil, a string, or a list of parts (text and images)
	ReasoningContent string       `json:"reasoning_content,omitempty"`
	ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
}

func strp(s string) any { return s }

// buildMessages turns stored messages into the wire format. Attachments are
// inlined ahead of the user's text inside <file> tags. Assistant replies that
// used tools are expanded into assistant/tool message pairs.
func buildMessages(system string, msgs []Message) []oaMessage {
	out := []oaMessage{}
	if strings.TrimSpace(system) != "" {
		out = append(out, oaMessage{Role: "system", Content: strp(system)})
	}
	for _, m := range msgs {
		switch m.Role {
		case "user":
			var b strings.Builder
			var images []any
			for _, a := range m.Attachments {
				if a.Kind == "image" {
					images = append(images, map[string]any{"type": "image_url", "image_url": map[string]any{"url": a.Content}})
					continue
				}
				fmt.Fprintf(&b, "<file name=%q>\n%s\n</file>\n\n", a.Name, a.Content)
			}
			b.WriteString(m.Content)
			if len(images) > 0 {
				parts := []any{map[string]any{"type": "text", "text": b.String()}}
				out = append(out, oaMessage{Role: "user", Content: append(parts, images...)})
			} else {
				out = append(out, oaMessage{Role: "user", Content: strp(b.String())})
			}
		case "assistant":
			if len(m.Segments) == 0 {
				if m.Content != "" {
					out = append(out, oaMessage{Role: "assistant", Content: strp(m.Content)})
				}
				continue
			}
			for _, seg := range m.Segments {
				if len(seg.ToolCalls) == 0 {
					if seg.Content != "" {
						out = append(out, oaMessage{Role: "assistant", Content: strp(seg.Content)})
					}
					continue
				}
				am := oaMessage{Role: "assistant", ReasoningContent: seg.Reasoning}
				if seg.Content != "" {
					am.Content = strp(seg.Content)
				}
				for _, tc := range seg.ToolCalls {
					am.ToolCalls = append(am.ToolCalls, oaToolCall{ID: tc.ID, Type: "function", Function: oaFunction{Name: tc.Name, Arguments: tc.Arguments}})
				}
				out = append(out, am)
				for _, tc := range seg.ToolCalls {
					res := tc.Result
					switch {
					case tc.Status == "denied" && res == "":
						res = "The user declined this tool call."
					case res == "":
						res = "This tool call did not complete."
					}
					out = append(out, oaMessage{Role: "tool", ToolCallID: tc.ID, Content: strp(res)})
				}
			}
		}
	}
	return out
}

type chatOptions struct {
	Model         string
	System        string
	Temperature   float64
	Tools         ToolProvider // nil: no tools
	ContextTokens int          // 0: don't trim
	MaxTokens     int          // 0: no limit
	Thinking      string       // "" | on | off
	Kind          string       // endpoint kind, decides how thinking is set
	// toolNames are the emulated tools for a CLI model (cli_models.go), so
	// Codex can be held to the tool-call reply format with a schema.
	toolNames []string
	// Before runs first, e.g. to start the model server. status shows a line
	// of progress in the reply while it waits.
	Before func(ctx context.Context, status func(string)) error
	After  func()
}

// Start begins streaming in the background. Events: "chat:delta",
// "chat:tool", "chat:segment" and, exactly once, "chat:done".
func (c *ChatService) Start(ep Endpoint, opt chatOptions, req ChatRequest) error {
	if req.StreamID == "" {
		return errors.New("missing stream id")
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.streams[req.StreamID] = cancel
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.streams, req.StreamID)
			for k, ch := range c.approvals {
				if strings.HasPrefix(k, req.StreamID+"/") {
					close(ch)
					delete(c.approvals, k)
				}
			}
			c.mu.Unlock()
			cancel()
		}()
		var done DoneEvent
		if opt.Before != nil {
			err := opt.Before(ctx, func(t string) { c.emit("chat:status", StatusEvent{StreamID: req.StreamID, Text: t}) })
			if err != nil && ctx.Err() == nil {
				done = DoneEvent{StreamID: req.StreamID, Error: err.Error()}
				c.emit("chat:done", done)
				return
			}
			c.emit("chat:status", StatusEvent{StreamID: req.StreamID, Text: ""})
		}
		if ctx.Err() == nil {
			done = c.run(ctx, ep, opt, buildMessages(opt.System, req.Messages), req.StreamID)
		} else {
			done = DoneEvent{StreamID: req.StreamID}
		}
		if opt.After != nil {
			opt.After()
		}
		if ctx.Err() != nil && done.Error == "" {
			done.Stopped = true
		}
		if done.Stopped {
			done.Error = ""
		}
		c.emit("chat:done", done)
	}()
	return nil
}

func (c *ChatService) Stop(streamID string) {
	c.mu.Lock()
	cancel := c.streams[streamID]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Resolve answers an approval prompt: "allow", "always" or "deny".
func (c *ChatService) Resolve(streamID, callID, decision string) bool {
	c.mu.Lock()
	ch := c.approvals[streamID+"/"+callID]
	delete(c.approvals, streamID+"/"+callID)
	c.mu.Unlock()
	if ch == nil {
		return false
	}
	ch <- decision
	return true
}

func (c *ChatService) waitApproval(ctx context.Context, streamID, callID string) string {
	ch := make(chan string, 1)
	key := streamID + "/" + callID
	c.mu.Lock()
	c.approvals[key] = ch
	c.mu.Unlock()
	select {
	case d, ok := <-ch:
		if !ok {
			return "cancel"
		}
		return d
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.approvals, key)
		c.mu.Unlock()
		return "cancel"
	}
}

func (c *ChatService) run(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, id string) (done DoneEvent) {
	done = DoneEvent{StreamID: id}
	var tools []ToolDef
	if opt.Tools != nil {
		tools = opt.Tools.ToolDefs()
	}
	stats := &Stats{}
	var genTime time.Duration
	defer func() {
		if stats.CompletionTokens > 0 || stats.TTFTMs > 0 {
			// A reply that arrives all at once (command line models with tools)
			// has no real generation time; a speed from microseconds is noise.
			if genTime >= 20*time.Millisecond {
				stats.TokensPerSec = float64(stats.CompletionTokens) / genTime.Seconds()
			}
			done.Stats = stats
		}
	}()
	budget := 0
	if opt.ContextTokens > 0 {
		reserve := opt.ContextTokens / 4
		if reserve > 4096 {
			reserve = 4096
		}
		budget = opt.ContextTokens - reserve - estimateTools(tools)
	}
	for round := 0; ; round++ {
		if budget > 0 {
			var dropped int
			msgs, dropped = trimToFit(msgs, budget)
			if dropped > stats.Trimmed {
				stats.Trimmed = dropped
			}
		}
		if round >= maxToolRounds {
			done.Error = fmt.Sprintf("Stopped after %d rounds of tool calls.", maxToolRounds)
			return done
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
		var res roundResult
		if isClaude(ep) {
			res = c.claudeStream(ctx, ep, opt, msgs, tools, id)
		} else if isCLIModel(ep) {
			res = c.cliStream(ctx, ep, opt, msgs, tools, id)
		} else {
			res = c.streamOnce(ctx, ep, body, id)
		}
		if res.model != "" {
			done.Model = res.model
		}
		if round == 0 {
			stats.TTFTMs = res.ttft.Milliseconds()
		}
		stats.CompletionTokens += res.completionTokens
		if res.promptTokens > 0 {
			stats.PromptTokens = res.promptTokens
		}
		if res.estimated {
			stats.Estimated = true
		}
		genTime += res.genTime
		done.FinishReason = res.finish
		if res.err != "" {
			done.Error = res.err
			return done
		}
		if ctx.Err() != nil {
			done.Stopped = true
			return done
		}
		if len(res.calls) == 0 {
			return done
		}

		am := oaMessage{Role: "assistant", ReasoningContent: res.reasoning}
		if res.content != "" {
			am.Content = strp(res.content)
		}
		for _, tc := range res.calls {
			am.ToolCalls = append(am.ToolCalls, oaToolCall{ID: tc.ID, Type: "function", Function: oaFunction{Name: tc.Name, Arguments: tc.Arguments}})
		}
		msgs = append(msgs, am)

		for _, tc := range res.calls {
			result := c.runTool(ctx, opt.Tools, id, tc)
			msgs = append(msgs, oaMessage{Role: "tool", ToolCallID: tc.ID, Content: strp(result)})
			if ctx.Err() != nil {
				done.Stopped = true
				return done
			}
		}
		c.emit("chat:segment", SegmentEvent{StreamID: id})
	}
}

// applyGenParams adds max tokens and the thinking switch in the form each
// server understands: ds4-server takes "think", LM Studio (0.4.8+) and Ollama
// take reasoning_effort "none".
func applyGenParams(body map[string]any, opt chatOptions) {
	if opt.MaxTokens > 0 {
		body["max_tokens"] = opt.MaxTokens
	}
	switch opt.Thinking {
	case "off":
		if opt.Kind == "ds4" {
			body["think"] = false
		} else {
			body["reasoning_effort"] = "none"
		}
	case "on":
		if opt.Kind == "ds4" {
			body["think"] = true
		}
	case "low": // brief thinking, for Pilot's recovery steps
		if opt.Kind == "ds4" {
			body["think"] = true
		} else {
			body["reasoning_effort"] = "low"
		}
	}
}

// completeOnce asks for one non-streamed answer and returns its text.
func (c *ChatService) completeOnce(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage) (string, error) {
	if isClaude(ep) {
		t, err := c.claudeComplete(ctx, ep, opt, msgs, nil)
		return t.Content, err
	}
	if isCLIModel(ep) {
		t, err := c.cliComplete(ctx, ep, opt, msgs, nil)
		return t.Content, err
	}
	body := map[string]any{"messages": msgs, "stream": false}
	if opt.Model != "" {
		body["model"] = opt.Model
	}
	if opt.Temperature > 0 {
		body["temperature"] = opt.Temperature
	}
	applyGenParams(body, opt)
	adaptOpenAI(ep, body)
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(ep.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", errors.New(friendlyConnError(ep, err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return "", errors.New("the server sent an answer the app couldn't read")
	}
	return out.Choices[0].Message.Content, nil
}

// runTool executes one call (after approval if needed), reports progress to
// the UI and returns the text the model will see.
func (c *ChatService) runTool(ctx context.Context, tp ToolProvider, streamID string, tc ToolCall) string {
	send := func() { c.emit("chat:tool", ToolEvent{StreamID: streamID, Call: tc}) }
	if tp == nil {
		tc.Status, tc.IsError, tc.Result = "error", true, "Tools are turned off."
		send()
		return tc.Result
	}
	server, tool, ok := tp.Describe(tc.Name)
	tc.Server, tc.Tool = server, tool
	if !ok {
		tc.Status, tc.IsError, tc.Result = "error", true, fmt.Sprintf("There is no tool named %q.", tc.Name)
		send()
		return tc.Result
	}
	if tp.NeedsApproval(tc.Name) {
		tc.Status = "awaiting_approval"
		send()
		switch c.waitApproval(ctx, streamID, tc.ID) {
		case "allow":
		case "always":
			tp.AlwaysAllow(tc.Name)
		case "deny":
			tc.Status, tc.Result = "denied", "The user declined this tool call."
			send()
			return tc.Result
		default:
			tc.Status, tc.Result = "cancelled", "Cancelled."
			send()
			return tc.Result
		}
	}
	tc.Status = "running"
	send()
	var text string
	var isErr bool
	var err error
	handled := false
	if mc, ok := tp.(mediaCaller); ok {
		var media []MediaFile
		var last time.Time
		progress := func(p string) {
			if time.Since(last) < 500*time.Millisecond {
				return
			}
			last = time.Now()
			tc.Progress = p
			send()
		}
		text, media, handled, err = mc.CallMedia(ctx, tc.Name, tc.Arguments, progress)
		if handled {
			tc.Progress = ""
			tc.Media = media
		}
	}
	if !handled {
		text, isErr, err = tp.CallTool(ctx, tc.Name, tc.Arguments)
	}
	switch {
	case ctx.Err() != nil:
		tc.Status, tc.Result = "cancelled", "Cancelled."
	case err != nil:
		tc.Status, tc.IsError, tc.Result = "error", true, "Error: "+err.Error()
	default:
		tc.Status, tc.IsError, tc.Result = "done", isErr, text
		if isErr {
			tc.Status = "error"
		}
	}
	send()
	return tc.Result
}

type roundResult struct {
	content, reasoning string
	calls              []ToolCall
	finish, model      string
	err                string

	ttft, genTime    time.Duration
	completionTokens int
	promptTokens     int
	estimated        bool
}

type toolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type msgPart struct {
	Content          string      `json:"content"`
	ReasoningContent string      `json:"reasoning_content"`
	Reasoning        string      `json:"reasoning"`
	ToolCalls        []toolDelta `json:"tool_calls"`
}

func (m msgPart) reasoning() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type chunk struct {
	Model   string `json:"model"`
	Usage   *usage `json:"usage"`
	Choices []struct {
		Delta        msgPart `json:"delta"`
		Message      msgPart `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// callAcc gathers a tool call that arrives in pieces.
type callAcc struct {
	order int
	id    string
	name  string
	args  strings.Builder
}

func mergeToolDeltas(acc map[int]*callAcc, deltas []toolDelta) {
	for i, d := range deltas {
		idx := d.Index
		if d.Index == 0 && len(deltas) > 1 {
			idx = i // some servers omit index in non-streamed lists
		}
		a := acc[idx]
		if a == nil {
			a = &callAcc{order: len(acc)}
			acc[idx] = a
		}
		if d.ID != "" {
			a.id = d.ID
		}
		if n := d.Function.Name; n != "" {
			switch {
			case a.name == "", strings.HasPrefix(n, a.name):
				a.name = n
			default:
				a.name += n
			}
		}
		a.args.WriteString(d.Function.Arguments)
	}
}

func finishCalls(acc map[int]*callAcc) []ToolCall {
	list := make([]*callAcc, 0, len(acc))
	for _, a := range acc {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].order < list[j].order })
	out := []ToolCall{}
	for _, a := range list {
		if a.name == "" {
			continue
		}
		id := a.id
		if id == "" {
			id = "call_" + strings.ReplaceAll(newID(), "-", "")
		}
		args := strings.TrimSpace(a.args.String())
		if args == "" {
			args = "{}"
		}
		out = append(out, ToolCall{ID: id, Name: a.name, Arguments: args, Status: "pending"})
	}
	return out
}

// streamOnce sends one request and streams the reply to the UI.
func (c *ChatService) streamOnce(ctx context.Context, ep Endpoint, body map[string]any, id string) roundResult {
	var res roundResult
	adaptOpenAI(ep, body)
	payload, err := json.Marshal(body)
	if err != nil {
		res.err = err.Error()
		return res
	}
	httpReq, err := http.NewRequestWithContext(ctx, "POST", ep.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		res.err = err.Error()
		return res
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if ep.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	start := time.Now()
	var first, last time.Time
	resp, err := c.client.Do(httpReq)
	if err != nil {
		if ctx.Err() == nil {
			res.err = friendlyConnError(ep, err)
		}
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4000))
		res.err = fmt.Sprintf("%s returned %s: %s", ep.Name, resp.Status, strings.TrimSpace(string(b)))
		if _, hasTools := body["tools"]; hasTools && resp.StatusCode == 400 {
			res.err += " (If this model doesn't support tools, turn tools off with the wrench button.)"
		}
		return res
	}

	var content, reasoning strings.Builder
	var argChars int
	acc := map[int]*callAcc{}
	mark := func() {
		now := time.Now()
		if first.IsZero() {
			first = now
		}
		last = now
	}
	emitDelta := func(ct, rs string) {
		content.WriteString(ct)
		reasoning.WriteString(rs)
		if ct != "" || rs != "" {
			mark()
			c.emit("chat:delta", DeltaEvent{StreamID: id, Content: ct, Reasoning: rs})
		}
	}
	addCalls := func(d []toolDelta) {
		if len(d) == 0 {
			return
		}
		mark()
		for _, x := range d {
			argChars += len(x.Function.Arguments) + len(x.Function.Name)
		}
		mergeToolDeltas(acc, d)
	}
	takeUsage := func(u *usage) {
		if u != nil {
			res.promptTokens = u.PromptTokens
			res.completionTokens = u.CompletionTokens
		}
	}

	// Some servers ignore stream:true and send one JSON body.
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		var r chunk
		if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
			res.err = "could not read reply: " + err.Error()
			return res
		}
		res.model = r.Model
		if r.Error != nil {
			res.err = r.Error.Message
			return res
		}
		takeUsage(r.Usage)
		if len(r.Choices) > 0 {
			ch := r.Choices[0]
			emitDelta(ch.Message.Content, ch.Message.reasoning())
			addCalls(ch.Message.ToolCalls)
			res.finish = ch.FinishReason
		}
	} else {
		err = parseSSE(resp.Body, func(r chunk) {
			if r.Model != "" {
				res.model = r.Model
			}
			takeUsage(r.Usage)
			if r.Error != nil {
				res.err = r.Error.Message
				return
			}
			for _, ch := range r.Choices {
				emitDelta(ch.Delta.Content, ch.Delta.reasoning())
				addCalls(ch.Delta.ToolCalls)
				if ch.FinishReason != "" {
					res.finish = ch.FinishReason
				}
			}
		})
		if err != nil && ctx.Err() == nil && res.err == "" {
			res.err = "stream ended early: " + err.Error()
		}
	}
	res.content = content.String()
	res.reasoning = reasoning.String()
	res.calls = finishCalls(acc)
	if !first.IsZero() {
		res.ttft = first.Sub(start)
		res.genTime = last.Sub(first)
	}
	if res.completionTokens == 0 {
		chars := len([]rune(res.content)) + len([]rune(res.reasoning)) + argChars
		if chars > 0 {
			res.completionTokens = (chars*10 + 34) / 35 // about 3.5 characters per token
			res.estimated = true
		}
	}
	return res
}

// ---- context window ----

func textTokens(s string) int { return (len([]rune(s))*10 + 34) / 35 }

func estimateMsg(m oaMessage) int {
	n := 6
	switch c := m.Content.(type) {
	case string:
		n += textTokens(c)
	case []any:
		for _, p := range c {
			pm, _ := p.(map[string]any)
			if pm["type"] == "text" {
				t, _ := pm["text"].(string)
				n += textTokens(t)
			} else {
				n += 1000 // rough cost of an image
			}
		}
	}
	n += textTokens(m.ReasoningContent)
	for _, tc := range m.ToolCalls {
		n += 10 + textTokens(tc.Function.Name+tc.Function.Arguments)
	}
	return n
}

func estimateTools(tools []ToolDef) int {
	if len(tools) == 0 {
		return 0
	}
	b, _ := json.Marshal(tools)
	return textTokens(string(b))
}

const trimNote = "Note: earlier messages in this conversation were left out to fit the context window."

// trimToFit drops the oldest turns (a user message and the replies and tool
// results after it) until the estimate fits the budget. The system message
// and the latest turn are always kept. It returns how many messages it
// dropped.
func trimToFit(msgs []oaMessage, budget int) ([]oaMessage, int) {
	total := 0
	for _, m := range msgs {
		total += estimateMsg(m)
	}
	if total <= budget {
		return msgs, 0
	}
	var head []oaMessage
	rest := msgs
	if len(rest) > 0 && rest[0].Role == "system" {
		head, rest = rest[:1], rest[1:]
	}
	// turn boundaries: indexes of user messages
	var starts []int
	for i, m := range rest {
		if m.Role == "user" {
			starts = append(starts, i)
		}
	}
	dropped := 0
	cut := 0
	for k := 1; k < len(starts) && total > budget; k++ {
		for _, m := range rest[cut:starts[k]] {
			total -= estimateMsg(m)
			dropped++
		}
		cut = starts[k]
	}
	if dropped == 0 {
		return msgs, 0
	}
	out := make([]oaMessage, 0, len(rest)-cut+1)
	if len(head) == 1 {
		sys := head[0]
		if s, ok := sys.Content.(string); ok {
			sys.Content = s + "\n\n" + trimNote
		}
		out = append(out, sys)
	} else {
		out = append(out, oaMessage{Role: "system", Content: trimNote})
	}
	return append(out, rest[cut:]...), dropped
}

// parseSSE reads "data: {...}" lines until [DONE] or EOF.
func parseSSE(r io.Reader, fn func(chunk)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var data strings.Builder
	flush := func() bool {
		s := strings.TrimSpace(data.String())
		data.Reset()
		if s == "" {
			return false
		}
		if s == "[DONE]" {
			return true
		}
		var ch chunk
		if json.Unmarshal([]byte(s), &ch) == nil {
			fn(ch)
		}
		return false
	}
	for {
		line, err := br.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteString("\n")
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "":
			if flush() {
				return nil
			}
		}
		if err != nil {
			if flush() || errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func friendlyConnError(ep Endpoint, err error) string {
	s := err.Error()
	if strings.Contains(s, "connection refused") {
		if ep.Managed {
			return fmt.Sprintf("Can't reach %s at %s. The model server isn't running yet; start it from the status button at the top.", ep.Name, ep.BaseURL)
		}
		return fmt.Sprintf("Can't reach %s at %s. Is it running?", ep.Name, ep.BaseURL)
	}
	return s
}

// ListModels asks an endpoint which models it serves.
func (c *ChatService) ListModels(ep Endpoint) ([]string, error) {
	if isClaude(ep) {
		return claudeModels(ep)
	}
	if isCLIModel(ep) {
		return cliModels(ep), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", ep.BaseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, errors.New(friendlyConnError(ep, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s returned %s", ep.Name, resp.Status)
	}
	var r struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, d := range r.Data {
		if d.ID != "" && (!isOpenAICloud(ep) || openAIChatModel(d.ID)) {
			ids = append(ids, d.ID)
		}
	}
	if ep.Kind == "lmstudio" {
		if models, err := lmStudioModels(ctx, ep); err == nil {
			hide := lmShadowed(models)
			kept := ids[:0]
			for _, id := range ids {
				if !hide[id] {
					kept = append(kept, id)
				}
			}
			ids = kept
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%d-%s", time.Now().UnixMilli(), hex.EncodeToString(b))
}

// modelTurn is one non-streamed answer that may call tools.
type modelTurn struct {
	Content   string
	Calls     []oaToolCall
	Reasoning string // the model's thinking, when the server returns it
	Finish    string // finish_reason, like "stop" or "length"
}

// completeTools asks for one non-streamed answer, offering tools, and
// returns the text and any tool calls.
func (c *ChatService) completeTools(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef) (modelTurn, error) {
	if isClaude(ep) {
		return c.claudeComplete(ctx, ep, opt, msgs, tools)
	}
	if isCLIModel(ep) {
		return c.cliComplete(ctx, ep, opt, msgs, tools)
	}
	body := map[string]any{"messages": msgs, "stream": false}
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
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(ep.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return modelTurn{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return modelTurn{}, ctx.Err()
		}
		return modelTurn{}, errors.New(friendlyConnError(ep, err))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return modelTurn{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content          *string      `json:"content"`
				ToolCalls        []oaToolCall `json:"tool_calls"`
				ReasoningContent string       `json:"reasoning_content"`
				Reasoning        string       `json:"reasoning"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return modelTurn{}, errors.New("the server sent an answer the app couldn't read")
	}
	m := out.Choices[0].Message
	t := modelTurn{Calls: m.ToolCalls, Reasoning: m.ReasoningContent, Finish: out.Choices[0].FinishReason}
	if t.Reasoning == "" {
		t.Reasoning = m.Reasoning
	}
	if m.Content != nil {
		t.Content = *m.Content
	}
	return t, nil
}

// adaptOpenAI fits a chat request to OpenAI's own API. Its GPT-5 models
// reject max_tokens (they take max_completion_tokens) and, depending on the
// model and reasoning setting, temperature. Function tools in Chat
// Completions only work with reasoning_effort "none" on recent models.
func adaptOpenAI(ep Endpoint, body map[string]any) {
	if !isOpenAICloud(ep) {
		return
	}
	if v, ok := body["max_tokens"]; ok {
		delete(body, "max_tokens")
		body["max_completion_tokens"] = v
	}
	delete(body, "temperature")
	if _, hasTools := body["tools"]; hasTools {
		if e, ok := body["reasoning_effort"]; ok && e != "none" {
			body["reasoning_effort"] = "none"
		}
	}
	if body["stream"] == true {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
}

// openAIChatModel keeps chat models in OpenAI's model list, which also has
// embeddings, speech, image and moderation models.
func openAIChatModel(id string) bool {
	id = strings.ToLower(id)
	if !(strings.HasPrefix(id, "gpt-") || strings.HasPrefix(id, "chatgpt-") || len(id) > 1 && id[0] == 'o' && id[1] >= '1' && id[1] <= '9') {
		return false
	}
	for _, bad := range []string{"audio", "realtime", "tts", "transcribe", "image", "search", "embedding", "moderation", "instruct"} {
		if strings.Contains(id, bad) {
			return false
		}
	}
	return true
}
