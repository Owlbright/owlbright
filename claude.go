package main

// Claude models through Anthropic's Messages API, using the official Go SDK.
// The rest of the app speaks the OpenAI chat format (oaMessage), so this file
// converts that history into Messages API requests and the answers back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const anthropicBaseURL = "https://api.anthropic.com"

// claudeDefaultModel is the model a new Claude connection starts with.
const claudeDefaultModel = "claude-opus-5-6"

func isClaude(ep Endpoint) bool { return ep.Kind == "anthropic" }

// isCloud is true for endpoints that send data off this Mac to a paid
// service: Claude, OpenAI's own servers, and the Claude Code and Codex CLIs
// (the user's own plans). Self-hosted OpenAI-style servers on the local
// network don't count.
func isCloud(ep Endpoint) bool {
	return isClaude(ep) || isOpenAICloud(ep) || isCLIModel(ep)
}

func isOpenAICloud(ep Endpoint) bool {
	u, err := url.Parse(ep.BaseURL)
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

func claudeClient(ep Endpoint) anthropic.Client {
	opts := []option.RequestOption{option.WithMaxRetries(2)}
	if ep.APIKey != "" {
		opts = append(opts, option.WithAPIKey(ep.APIKey))
	}
	// With no key, the SDK uses ANTHROPIC_API_KEY or an `ant auth login`
	// sign-in on this Mac.
	if b := strings.TrimRight(ep.BaseURL, "/"); b != "" && b != anthropicBaseURL {
		opts = append(opts, option.WithBaseURL(b))
	}
	return anthropic.NewClient(opts...)
}

// Models that take adaptive thinking and an effort level. Older ones get
// neither field.
var claudeAdaptive = regexp.MustCompile(`^claude-((fable|mythos|opus|sonnet|haiku)-5|opus-4-[678]|sonnet-4-6)`)

// Models with server-side refusal fallbacks.
var claudeFallbacks = regexp.MustCompile(`^claude-(fable|mythos|opus|sonnet)-5`)

// claudeParams builds a request from the OpenAI-style history.
func claudeParams(opt chatOptions, msgs []oaMessage, tools []ToolDef, stream bool) (anthropic.BetaMessageNewParams, error) {
	p := anthropic.BetaMessageNewParams{Model: anthropic.Model(opt.Model)}
	if p.Model == "" {
		p.Model = claudeDefaultModel
	}
	model := string(p.Model)
	adaptive := claudeAdaptive.MatchString(model)

	max := int64(opt.MaxTokens)
	switch {
	case max <= 0 && stream:
		max = 32000
	case max <= 0:
		max = 16000
	case adaptive && max < 8000:
		// Thinking can't be turned off on current models and counts toward
		// max_tokens, so short limits (Pilot asks for 1,500) cut answers off.
		max = 8000
	}
	p.MaxTokens = max

	if adaptive {
		switch opt.Thinking {
		case "off", "low":
			// There is no "off" on current Claude models; low effort is the
			// fastest setting.
			p.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow}
		default:
			if stream {
				p.Thinking = anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{
					Display: anthropic.BetaThinkingConfigAdaptiveDisplaySummarized,
				}}
			}
			if opt.Thinking == "on" {
				p.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortHigh}
			}
		}
	}
	if claudeFallbacks.MatchString(model) {
		p.Betas = append(p.Betas, anthropic.AnthropicBetaServerSideFallback2026_07_01)
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	var system []string
	var out []anthropic.BetaMessageParam
	add := func(role string, blocks ...anthropic.BetaContentBlockParamUnion) {
		if len(blocks) == 0 {
			return
		}
		// The API wants user and assistant turns to alternate, so merge runs
		// (several tool results, or a note after them, become one user turn).
		if n := len(out); n > 0 {
			last := &out[n-1]
			if role == "user" && last.OfUser != nil {
				last.OfUser.Content = append(last.OfUser.Content, blocks...)
				return
			}
			if role == "assistant" && last.OfAssistant != nil {
				last.OfAssistant.Content = append(last.OfAssistant.Content, blocks...)
				return
			}
		}
		if role == "user" {
			out = append(out, anthropic.NewBetaUserMessage(blocks...))
		} else {
			out = append(out, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: blocks}})
		}
	}
	for _, m := range msgs {
		switch m.Role {
		case "system":
			text := contentText(m.Content)
			if strings.TrimSpace(text) == "" {
				continue
			}
			if len(out) == 0 {
				system = append(system, text)
			} else {
				add("user", anthropic.NewBetaTextBlock(text))
			}
		case "user":
			add("user", claudeUserBlocks(m.Content)...)
		case "assistant":
			var blocks []anthropic.BetaContentBlockParamUnion
			if t := strings.TrimSpace(contentText(m.Content)); t != "" {
				blocks = append(blocks, anthropic.NewBetaTextBlock(t))
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					var v any
					if json.Unmarshal([]byte(tc.Function.Arguments), &v) == nil {
						input = v
					}
				}
				blocks = append(blocks, anthropic.NewBetaToolUseBlock(tc.ID, input, tc.Function.Name))
			}
			add("assistant", blocks...)
		case "tool":
			res := contentText(m.Content)
			if res == "" {
				res = "(no output)"
			}
			add("user", anthropic.NewBetaToolResultBlock(m.ToolCallID, res, false))
		}
	}
	if len(out) == 0 || out[0].OfUser == nil {
		// The first turn must be the user's.
		out = append([]anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock("Continue."))}, out...)
	}
	if last := out[len(out)-1]; last.OfAssistant != nil {
		// Current models refuse a reply that starts from an assistant turn.
		add("user", anthropic.NewBetaTextBlock("Continue."))
	}
	// Cache the conversation too: mark the last two user turns, so this
	// request writes the cache up to its end and reads what the previous
	// request wrote (Pilot's history is append-only on Claude, see
	// pilotSetupAgent). With the system prompt that is 3 of the 4 allowed
	// breakpoints.
	marked := 0
	for i := len(out) - 1; i >= 0 && marked < 2; i-- {
		if out[i].OfUser == nil {
			continue
		}
		if cacheLastBlock(out[i].OfUser.Content) {
			marked++
		}
	}
	p.Messages = out
	if len(system) > 0 {
		p.System = []anthropic.BetaTextBlockParam{{
			Text: strings.Join(system, "\n\n"),
			// Tools and the system prompt stay the same between Pilot's steps
			// and chat turns, so cache them.
			CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
		}}
	}
	for _, t := range tools {
		schema := map[string]any{}
		if len(t.Parameters) > 0 {
			if err := json.Unmarshal(t.Parameters, &schema); err != nil {
				return p, fmt.Errorf("tool %s has a schema the app couldn't read: %w", t.Name, err)
			}
		}
		tp := anthropic.BetaToolParam{Name: t.Name, InputSchema: anthropic.BetaToolInputSchema(schema)}
		if t.Description != "" {
			tp.Description = anthropic.String(t.Description)
		}
		if stream {
			tp.EagerInputStreaming = anthropic.Bool(true)
		}
		p.Tools = append(p.Tools, anthropic.BetaToolUnionParam{OfTool: &tp})
	}
	return p, nil
}

// contentText returns the text of an oaMessage content: a string, or the text
// parts of a list.
func contentText(c any) string {
	switch v := c.(type) {
	case nil:
		return ""
	case string:
		return v
	case *string:
		if v == nil {
			return ""
		}
		return *v
	case []any:
		var parts []string
		for _, p := range v {
			if m, ok := p.(map[string]any); ok && m["type"] == "text" {
				if s, ok := m["text"].(string); ok {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return fmt.Sprint(c)
}

// claudeUserBlocks turns user content (text, or text and image_url parts)
// into content blocks. Images come first, which is what Claude reads best.
func claudeUserBlocks(c any) []anthropic.BetaContentBlockParamUnion {
	parts, ok := c.([]any)
	if !ok {
		if t := contentText(c); strings.TrimSpace(t) != "" {
			return []anthropic.BetaContentBlockParamUnion{anthropic.NewBetaTextBlock(t)}
		}
		return nil
	}
	var images, texts []anthropic.BetaContentBlockParamUnion
	for _, p := range parts {
		m, _ := p.(map[string]any)
		switch m["type"] {
		case "text":
			if s, _ := m["text"].(string); strings.TrimSpace(s) != "" {
				texts = append(texts, anthropic.NewBetaTextBlock(s))
			}
		case "image_url":
			iu, _ := m["image_url"].(map[string]any)
			u, _ := iu["url"].(string)
			if b, ok := claudeImage(u); ok {
				images = append(images, b)
			}
		}
	}
	return append(images, texts...)
}

func claudeImage(u string) (anthropic.BetaContentBlockParamUnion, bool) {
	if rest, ok := strings.CutPrefix(u, "data:"); ok {
		mt, data, ok := strings.Cut(rest, ";base64,")
		if !ok || data == "" {
			return anthropic.BetaContentBlockParamUnion{}, false
		}
		switch mt {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
		case "image/jpg":
			mt = "image/jpeg"
		default:
			return anthropic.BetaContentBlockParamUnion{}, false
		}
		return anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
			Data: data, MediaType: anthropic.BetaBase64ImageSourceMediaType(mt),
		}), true
	}
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return anthropic.NewBetaImageBlock(anthropic.BetaURLImageSourceParam{URL: u}), true
	}
	return anthropic.BetaContentBlockParamUnion{}, false
}

// claudeTurn reads a finished message into the app's own shape.
func claudeTurn(msg *anthropic.BetaMessage) (modelTurn, error) {
	var t modelTurn
	var text, thinking []string
	for _, b := range msg.Content {
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "thinking":
			if b.Thinking != "" {
				thinking = append(thinking, b.Thinking)
			}
		case "tool_use":
			args := string(b.Input)
			if args == "" || args == "null" {
				args = "{}"
			}
			if !json.Valid([]byte(args)) {
				return t, errors.New("Claude sent a tool call that was cut off; try again")
			}
			t.Calls = append(t.Calls, oaToolCall{ID: b.ID, Type: "function", Function: oaFunction{Name: b.Name, Arguments: args}})
		}
	}
	t.Content = strings.Join(text, "")
	t.Reasoning = strings.Join(thinking, "\n\n")
	switch msg.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return t, claudeRefusal(msg)
	case anthropic.BetaStopReasonToolUse:
		t.Finish = "tool_calls"
	case anthropic.BetaStopReasonMaxTokens:
		t.Finish = "length"
		t.Calls = nil // a call cut off at the limit isn't safe to run
	default:
		t.Finish = "stop"
		if msg.StopReason != anthropic.BetaStopReasonEndTurn && msg.StopReason != anthropic.BetaStopReasonStopSequence {
			// pause_turn, schema failures and others: don't run half a turn's
			// tool calls.
			if len(t.Calls) > 0 {
				t.Calls = nil
				t.Finish = string(msg.StopReason)
			}
		}
	}
	return t, nil
}

func claudeRefusal(msg *anthropic.BetaMessage) error {
	s := "Claude declined this request"
	if c := string(msg.StopDetails.Category); c != "" {
		s += " (" + c + ")"
	}
	return errors.New(s + ".")
}

// claudeError turns SDK errors into short messages for the UI.
func claudeError(ep Endpoint, err error) error {
	var apierr *anthropic.Error
	if errors.As(err, &apierr) {
		msg := apierr.Message
		if msg == "" {
			msg = strings.TrimSpace(apierr.Error())
		}
		switch apierr.StatusCode {
		case 401:
			return fmt.Errorf("%s didn't accept the API key. Check it in Settings > Models. (%s)", ep.Name, msg)
		case 403:
			return fmt.Errorf("%s refused access: %s", ep.Name, msg)
		case 404:
			return fmt.Errorf("%s doesn't know that model: %s", ep.Name, msg)
		case 429:
			return fmt.Errorf("%s is rate limiting requests. Wait a moment and try again. (%s)", ep.Name, msg)
		case 529:
			return fmt.Errorf("%s is overloaded right now. Try again shortly.", ep.Name)
		}
		return fmt.Errorf("%s: %d %s", ep.Name, apierr.StatusCode, msg)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	s := err.Error()
	if strings.Contains(s, "no such host") || strings.Contains(s, "network is unreachable") {
		return fmt.Errorf("Can't reach %s. Check your internet connection.", ep.Name)
	}
	if strings.Contains(strings.ToLower(s), "api key") || strings.Contains(strings.ToLower(s), "credentials") {
		return fmt.Errorf("No API key for %s. Add one in Settings > Models.", ep.Name)
	}
	return errors.New(s)
}

// claudeComplete asks for one answer without streaming.
func (c *ChatService) claudeComplete(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef) (modelTurn, error) {
	p, err := claudeParams(opt, msgs, tools, false)
	if err != nil {
		return modelTurn{}, err
	}
	client := claudeClient(ep)
	msg, err := client.Beta.Messages.New(ctx, p)
	if err != nil {
		if ctx.Err() != nil {
			return modelTurn{}, ctx.Err()
		}
		return modelTurn{}, claudeError(ep, err)
	}
	return claudeTurn(msg)
}

// claudeStream streams one round of a chat reply.
func (c *ChatService) claudeStream(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef, id string) roundResult {
	var res roundResult
	p, err := claudeParams(opt, msgs, tools, true)
	if err != nil {
		res.err = err.Error()
		return res
	}
	client := claudeClient(ep)
	start := time.Now()
	var first, last time.Time
	stream := client.Beta.Messages.NewStreaming(ctx, p)
	defer stream.Close()
	msg := anthropic.BetaMessage{}
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			res.err = "could not read Claude's reply: " + err.Error()
			return res
		}
		if ev.Type != "content_block_delta" {
			continue
		}
		var ct, rs string
		switch ev.Delta.Type {
		case "text_delta":
			ct = ev.Delta.Text
		case "thinking_delta":
			rs = ev.Delta.Thinking
		}
		now := time.Now()
		if first.IsZero() {
			first = now
		}
		last = now
		if ct != "" || rs != "" {
			c.emit("chat:delta", DeltaEvent{StreamID: id, Content: ct, Reasoning: rs})
		}
	}
	if err := stream.Err(); err != nil {
		if ctx.Err() == nil {
			res.err = claudeError(ep, err).Error()
		}
		return res
	}
	res.model = string(msg.Model)
	turn, terr := claudeTurn(&msg)
	if terr != nil {
		res.err = terr.Error()
	}
	res.content, res.reasoning, res.finish = turn.Content, turn.Reasoning, turn.Finish
	for _, tc := range turn.Calls {
		res.calls = append(res.calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	u := msg.Usage
	res.promptTokens = int(u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens)
	res.completionTokens = int(u.OutputTokens)
	if !first.IsZero() {
		res.ttft = first.Sub(start)
		res.genTime = last.Sub(first)
	}
	return res
}

// claudeModels lists the Claude models this key can use, newest first.
func claudeModels(ep Endpoint) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := claudeClient(ep)
	iter := client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{})
	type m struct {
		id string
		at time.Time
	}
	var all []m
	for iter.Next() {
		mi := iter.Current()
		all = append(all, m{mi.ID, mi.CreatedAt})
	}
	if err := iter.Err(); err != nil {
		return nil, claudeError(ep, err)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	ids := make([]string, 0, len(all))
	for _, x := range all {
		ids = append(ids, x.id)
	}
	return ids, nil
}

// cacheLastBlock puts a cache breakpoint on the last block of a message that
// can carry one.
func cacheLastBlock(blocks []anthropic.BetaContentBlockParamUnion) bool {
	if len(blocks) == 0 {
		return false
	}
	b := &blocks[len(blocks)-1]
	cc := anthropic.NewBetaCacheControlEphemeralParam()
	switch {
	case b.OfText != nil:
		b.OfText.CacheControl = cc
	case b.OfToolResult != nil:
		b.OfToolResult.CacheControl = cc
	case b.OfImage != nil:
		b.OfImage.CacheControl = cc
	default:
		return false
	}
	return true
}
