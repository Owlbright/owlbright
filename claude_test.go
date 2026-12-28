package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClaude records requests to /v1/messages and answers with reply.
type fakeClaude struct {
	mu     sync.Mutex
	bodies []map[string]any
	header http.Header
	reply  func(w http.ResponseWriter, body map[string]any)
}

func (f *fakeClaude) server(t *testing.T) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"claude-haiku-5-5","type":"model","display_name":"Haiku","created_at":"2026-01-01T00:00:00Z"},{"id":"claude-opus-5-6","type":"model","display_name":"Opus","created_at":"2026-11-01T00:00:00Z"}],"has_more":false,"first_id":"a","last_id":"b"}`)
			return
		}
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.header = r.Header.Clone()
		f.mu.Unlock()
		f.reply(w, body)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func jsonReply(s string) func(http.ResponseWriter, map[string]any) {
	return func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, s)
	}
}

func claudeEP(url string) Endpoint {
	return Endpoint{ID: "claude", Name: "Claude", Kind: "anthropic", BaseURL: url, APIKey: "test-key"}
}

func TestClaudeToolTurnRequestAndAnswer(t *testing.T) {
	f := &fakeClaude{reply: jsonReply(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6",
		"content":[{"type":"text","text":"Clicking it."},{"type":"tool_use","id":"toolu_2","name":"click","input":{"id":7}}],
		"stop_reason":"tool_use","usage":{"input_tokens":100,"output_tokens":20}}`)}
	ts := f.server(t)
	cs := NewChatService(func(string, any) {})
	msgs := []oaMessage{
		{Role: "system", Content: strp("You are Pilot.")},
		{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "Open the menu"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64,AAAA"}},
		}},
		{Role: "assistant", ToolCalls: []oaToolCall{{ID: "toolu_1", Type: "function", Function: oaFunction{Name: "look", Arguments: `{}`}}}},
		{Role: "tool", ToolCallID: "toolu_1", Content: strp("Screen has 12 elements.")},
		{Role: "system", Content: strp("Note: the screen changed.")},
	}
	tools := []ToolDef{{Name: "click", Description: "Click an element", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}`)}}
	opt := chatOptions{Model: "claude-opus-5-6", Temperature: 0.3, Thinking: "off", MaxTokens: 1500, Kind: "anthropic"}

	turn, err := cs.completeTools(context.Background(), claudeEP(ts.URL), opt, msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Content != "Clicking it." || len(turn.Calls) != 1 || turn.Calls[0].Function.Name != "click" || turn.Calls[0].ID != "toolu_2" || turn.Finish != "tool_calls" {
		t.Fatalf("turn = %+v", turn)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(turn.Calls[0].Function.Arguments), &args); err != nil || args["id"] != float64(7) {
		t.Fatalf("arguments = %q", turn.Calls[0].Function.Arguments)
	}

	body := f.bodies[0]
	if f.header.Get("X-Api-Key") != "test-key" && f.header.Get("Authorization") != "Bearer test-key" {
		t.Errorf("API key header missing: %v", f.header)
	}
	if _, ok := body["temperature"]; ok {
		t.Errorf("temperature sent; current Claude models reject it")
	}
	if body["max_tokens"].(float64) < 8000 {
		t.Errorf("max_tokens = %v, want room for thinking", body["max_tokens"])
	}
	if oc, _ := body["output_config"].(map[string]any); oc["effort"] != "low" {
		t.Errorf("thinking off should ask for low effort, got %v", body["output_config"])
	}
	if _, ok := body["thinking"]; ok {
		t.Errorf("thinking field sent with thinking off: %v", body["thinking"])
	}
	if body["fallbacks"] != "default" || !strings.Contains(f.header.Get("Anthropic-Beta"), "server-side-fallback-2026-07-01") {
		t.Errorf("refusal fallbacks not set: %v %q", body["fallbacks"], f.header.Get("Anthropic-Beta"))
	}
	sys := body["system"].([]any)[0].(map[string]any)
	if sys["text"] != "You are Pilot." || sys["cache_control"] == nil {
		t.Errorf("system = %v", sys)
	}
	ms := body["messages"].([]any)
	if len(ms) != 3 {
		t.Fatalf("want user, assistant, user; got %d messages: %v", len(ms), ms)
	}
	roles := []string{}
	for _, m := range ms {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "user,assistant,user" {
		t.Errorf("roles = %v", roles)
	}
	first := ms[0].(map[string]any)["content"].([]any)
	if first[0].(map[string]any)["type"] != "image" || first[1].(map[string]any)["type"] != "text" {
		t.Errorf("image should come before text: %v", first)
	}
	if src := first[0].(map[string]any)["source"].(map[string]any); src["media_type"] != "image/jpeg" || src["data"] != "AAAA" {
		t.Errorf("image source = %v", src)
	}
	last := ms[2].(map[string]any)["content"].([]any)
	if last[0].(map[string]any)["type"] != "tool_result" || last[0].(map[string]any)["tool_use_id"] != "toolu_1" || last[1].(map[string]any)["type"] != "text" {
		t.Errorf("tool result and the later note should share one user turn: %v", last)
	}
	tool := body["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "click" || tool["input_schema"].(map[string]any)["required"] == nil {
		t.Errorf("tool = %v", tool)
	}
	if _, ok := tool["eager_input_streaming"]; ok {
		t.Errorf("eager_input_streaming is for streaming requests only")
	}
}

func TestClaudeRefusalAndErrors(t *testing.T) {
	f := &fakeClaude{reply: jsonReply(`{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-6","content":[],
		"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"x"},"usage":{"input_tokens":1,"output_tokens":1}}`)}
	ts := f.server(t)
	cs := NewChatService(func(string, any) {})
	_, err := cs.completeOnce(context.Background(), claudeEP(ts.URL), chatOptions{Model: "claude-opus-5-6"}, []oaMessage{{Role: "user", Content: strp("hi")}})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("refusal error = %v", err)
	}

	f.reply = func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	}
	_, err = cs.completeOnce(context.Background(), claudeEP(ts.URL), chatOptions{Model: "claude-opus-5-6"}, []oaMessage{{Role: "user", Content: strp("hi")}})
	if err == nil || !strings.Contains(err.Error(), "didn't accept the API key") {
		t.Fatalf("401 error = %v", err)
	}

	// A tool call cut off by max_tokens must not run.
	f.reply = jsonReply(`{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-6",
		"content":[{"type":"tool_use","id":"t","name":"click","input":{"id":1}}],"stop_reason":"max_tokens","usage":{"input_tokens":1,"output_tokens":1}}`)
	turn, err := cs.completeTools(context.Background(), claudeEP(ts.URL), chatOptions{Model: "claude-opus-5-6"}, []oaMessage{{Role: "user", Content: strp("hi")}}, nil)
	if err != nil || len(turn.Calls) != 0 || turn.Finish != "length" {
		t.Fatalf("cut-off turn = %+v, %v", turn, err)
	}
}

func TestClaudeOlderModelGetsNoThinkingFields(t *testing.T) {
	p, err := claudeParams(chatOptions{Model: "claude-haiku-4-5", Thinking: "off", MaxTokens: 400}, []oaMessage{{Role: "user", Content: strp("hi")}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	s := string(raw)
	if strings.Contains(s, "output_config") || strings.Contains(s, "thinking") || strings.Contains(s, "fallbacks") || p.MaxTokens != 400 {
		t.Fatalf("older model request = %s", s)
	}
	// A history that ends with the assistant gets a user turn after it.
	p, _ = claudeParams(chatOptions{Model: "claude-opus-5-6"}, []oaMessage{{Role: "assistant", Content: strp("Hello")}}, nil, false)
	if len(p.Messages) != 3 || p.Messages[0].OfUser == nil || p.Messages[2].OfUser == nil {
		t.Fatalf("messages = %+v", p.Messages)
	}
}

func TestClaudeStreamingChat(t *testing.T) {
	sse := []string{
		`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-6","content":[],"stop_reason":null,"usage":{"input_tokens":50,"cache_read_input_tokens":200,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Check the time."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Let me "}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"look."}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"get_time","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"UTC\"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":30}}`,
		`{"type":"message_stop"}`,
	}
	f := &fakeClaude{reply: func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, d := range sse {
			var ev struct{ Type string }
			_ = json.Unmarshal([]byte(d), &ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, d)
		}
	}}
	ts := f.server(t)
	var mu sync.Mutex
	var content, reasoning strings.Builder
	cs := NewChatService(func(name string, p any) {
		if d, ok := p.(DeltaEvent); ok && name == "chat:delta" {
			mu.Lock()
			content.WriteString(d.Content)
			reasoning.WriteString(d.Reasoning)
			mu.Unlock()
		}
	})
	tools := []ToolDef{{Name: "get_time", Parameters: json.RawMessage(`{"type":"object","properties":{"tz":{"type":"string"}}}`)}}
	res := cs.claudeStream(context.Background(), claudeEP(ts.URL), chatOptions{Model: "claude-opus-5-6"}, []oaMessage{{Role: "user", Content: strp("What time is it?")}}, tools, "s1")
	if res.err != "" {
		t.Fatal(res.err)
	}
	if content.String() != "Let me look." || reasoning.String() != "Check the time." || res.content != "Let me look." {
		t.Fatalf("content %q reasoning %q res %q", content.String(), reasoning.String(), res.content)
	}
	if len(res.calls) != 1 || res.calls[0].Name != "get_time" || res.calls[0].Arguments != `{"tz":"UTC"}` {
		t.Fatalf("calls = %+v", res.calls)
	}
	if res.promptTokens != 250 || res.completionTokens != 30 || res.model != "claude-opus-5-6" {
		t.Fatalf("usage %d/%d model %q", res.promptTokens, res.completionTokens, res.model)
	}
	body := f.bodies[0]
	if th, _ := body["thinking"].(map[string]any); th["type"] != "adaptive" || th["display"] != "summarized" {
		t.Errorf("chat should stream summarized thinking: %v", body["thinking"])
	}
	if tool := body["tools"].([]any)[0].(map[string]any); tool["eager_input_streaming"] != true {
		t.Errorf("streaming tools should stream their input: %v", tool)
	}
}

func TestClaudeModelList(t *testing.T) {
	ts := (&fakeClaude{}).server(t)
	ids, err := NewChatService(func(string, any) {}).ListModels(claudeEP(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "claude-opus-5-6,claude-haiku-5-5" {
		t.Fatalf("ids = %v (want newest first)", ids)
	}
}

func TestOpenAICloudRequestsFitTheAPI(t *testing.T) {
	ep := Endpoint{Kind: "openai", BaseURL: "https://api.openai.com/v1"}
	body := map[string]any{"max_tokens": 1500, "temperature": 0.3, "reasoning_effort": "low", "tools": []any{1}, "stream": true}
	adaptOpenAI(ep, body)
	if _, ok := body["max_tokens"]; ok || body["max_completion_tokens"] != 1500 {
		t.Errorf("max tokens: %v", body)
	}
	if _, ok := body["temperature"]; ok {
		t.Errorf("temperature kept: %v", body)
	}
	if body["reasoning_effort"] != "none" || body["stream_options"] == nil {
		t.Errorf("effort or usage: %v", body)
	}
	local := map[string]any{"max_tokens": 100, "temperature": 0.3}
	adaptOpenAI(Endpoint{Kind: "openai", BaseURL: "http://127.0.0.1:8080/v1"}, local)
	if local["max_tokens"] != 100 || local["temperature"] != 0.3 {
		t.Errorf("local server request changed: %v", local)
	}
	for id, want := range map[string]bool{"gpt-5.5": true, "o3": true, "gpt-4o-mini-tts": false, "text-embedding-3-small": false, "dall-e-3": false, "omni-moderation-latest": false, "gpt-realtime": false} {
		if openAIChatModel(id) != want {
			t.Errorf("openAIChatModel(%q) = %v", id, !want)
		}
	}
	if !isCloud(ep) || !isCloud(Endpoint{Kind: "anthropic"}) || isCloud(Endpoint{Kind: "openai", BaseURL: "http://10.0.0.5:8000/v1"}) {
		t.Errorf("isCloud wrong")
	}
}

func TestLocalAPIKeepsCloudModelsOut(t *testing.T) {
	if _, _, err := apiAllowed(Endpoint{Name: "Claude", Kind: "anthropic"}, "claude-opus-5-6"); err == nil {
		t.Fatal("Claude offered to other apps")
	}
	if _, _, err := apiAllowed(Endpoint{Name: "LM Studio", Kind: "lmstudio", BaseURL: "http://127.0.0.1:1234/v1"}, "x"); err != nil {
		t.Fatal(err)
	}
}

type memSecrets struct {
	m       map[string]string
	failSet bool
	sets    int
}

func (s *memSecrets) Get(a string) (string, error) {
	v, ok := s.m[a]
	if !ok {
		return "", errors.New("missing")
	}
	return v, nil
}
func (s *memSecrets) Set(a, v string) error {
	if s.failSet {
		return errors.New("locked")
	}
	s.sets++
	s.m[a] = v
	return nil
}
func (s *memSecrets) Delete(a string) error { delete(s.m, a); return nil }

func TestAPIKeysLiveInTheKeychain(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	sec := &memSecrets{m: map[string]string{}}
	st.Secrets = sec
	set := DefaultSettings()
	set.Endpoints = append(set.Endpoints, Endpoint{ID: "claude-x", Name: "Claude", Kind: "anthropic", BaseURL: anthropicBaseURL, APIKey: "sk-ant-secret"})
	saved, err := st.SaveSettings(set)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Contains(string(raw), "sk-ant-secret") {
		t.Fatal("API key written to settings.json")
	}
	if sec.m["apikey:claude-x"] != "sk-ant-secret" {
		t.Fatalf("keychain = %v", sec.m)
	}
	if got := findEP(saved, "claude-x"); got.APIKey != "sk-ant-secret" || !got.KeyInKeychain {
		t.Fatalf("app copy lost the key: %+v", got)
	}
	// Saving again with the same key doesn't touch the Keychain.
	if _, err := st.SaveSettings(saved); err != nil || sec.sets != 1 {
		t.Fatalf("sets = %d, %v", sec.sets, err)
	}

	// A fresh launch reads it back.
	st2, _ := NewStore(dir, nil)
	st2.Secrets = sec
	loaded, err := st2.LoadSettings()
	if err != nil || findEP(loaded, "claude-x").APIKey != "sk-ant-secret" {
		t.Fatalf("loaded = %+v, %v", findEP(loaded, "claude-x"), err)
	}

	// Clearing the key removes it.
	for i := range loaded.Endpoints {
		if loaded.Endpoints[i].ID == "claude-x" {
			loaded.Endpoints[i].APIKey = ""
		}
	}
	if _, err := st2.SaveSettings(loaded); err != nil {
		t.Fatal(err)
	}
	if _, ok := sec.m["apikey:claude-x"]; ok {
		t.Fatal("cleared key still in the Keychain")
	}

	// Removing the endpoint removes its key.
	loaded.Endpoints = append(loaded.Endpoints[:0:0], loaded.Endpoints...)
	for i := range loaded.Endpoints {
		if loaded.Endpoints[i].ID == "claude-x" {
			loaded.Endpoints[i].APIKey = "sk-ant-2"
		}
	}
	saved, _ = st2.SaveSettings(loaded)
	var keep []Endpoint
	for _, e := range saved.Endpoints {
		if e.ID != "claude-x" {
			keep = append(keep, e)
		}
	}
	saved.Endpoints = keep
	if _, err := st2.SaveSettings(saved); err != nil {
		t.Fatal(err)
	}
	if len(sec.m) != 0 {
		t.Fatalf("removed endpoint's key left behind: %v", sec.m)
	}

	// If the Keychain can't be read at launch, a save keeps the entry.
	sec.m["apikey:k"] = "v"
	st3, _ := NewStore(t.TempDir(), nil)
	st3.Secrets = &memSecrets{m: map[string]string{}}
	s3 := DefaultSettings()
	s3.Endpoints = append(s3.Endpoints, Endpoint{ID: "k", Name: "OpenAI", Kind: "openai", BaseURL: "https://api.openai.com/v1", KeyInKeychain: true})
	out, _ := st3.SaveSettings(s3)
	if !findEP(out, "k").KeyInKeychain {
		t.Fatal("unreadable key was forgotten")
	}

	// If the Keychain won't take it, the key stays in (encrypted) settings.
	st4, _ := NewStore(t.TempDir(), nil)
	st4.Secrets = &memSecrets{m: map[string]string{}, failSet: true}
	s4 := DefaultSettings()
	s4.Endpoints = append(s4.Endpoints, Endpoint{ID: "o", Name: "OpenAI", Kind: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "sk-o"})
	out, _ = st4.SaveSettings(s4)
	if e := findEP(out, "o"); e.APIKey != "sk-o" || e.KeyInKeychain {
		t.Fatalf("fallback = %+v", e)
	}
}

func findEP(st Settings, id string) Endpoint {
	for _, e := range st.Endpoints {
		if e.ID == id {
			return e
		}
	}
	return Endpoint{}
}

func TestChatPromptsCarryTodaysDate(t *testing.T) {
	now := time.Date(2026, 12, 27, 16, 30, 0, 0, time.UTC)
	if got := withToday("", now); got != "Today is Sunday, 27 December 2026 (time zone UTC)." {
		t.Fatalf("got %q", got)
	}
	if got := withToday("Be brief.", now); !strings.HasPrefix(got, "Be brief.\n\nToday is Sunday") {
		t.Fatalf("got %q", got)
	}
	// Same day, different minute: same prompt, so the prompt cache holds.
	if withToday("x", now) != withToday("x", now.Add(5*time.Hour)) {
		t.Fatal("prompt changes within a day")
	}
}

func TestLMStudioHidesPlainCopyOfHubModel(t *testing.T) {
	raw := `[{"type":"llm","key":"owlbright/holo-3.1-35b-a3b","architecture":"qwen3_5_moe","format":"mlx","quantization":{"name":"8bit"},"size_bytes":40810043276,"variants":["owlbright/holo-3.1-35b-a3b@8bit"]},
	{"type":"llm","key":"holo-3.1-35b-a3b-mlx","architecture":"qwen3_5_moe","format":"mlx","quantization":{"name":"8bit"},"size_bytes":40810041620},
	{"type":"llm","key":"qwen/qwen4-35b-a3b","architecture":"qwen4_moe","format":"mlx","quantization":{"name":"4bit"},"size_bytes":32149460173,"variants":["qwen/qwen4-35b-a3b@4bit"]},
	{"type":"llm","key":"other-8bit","architecture":"qwen3_5_moe","format":"mlx","quantization":{"name":"8bit"},"size_bytes":20000000000},
	{"type":"embedding","key":"text-embedding-nomic-embed-text-v1.5","size_bytes":84110000}]`
	var models []lmModel
	if err := json.Unmarshal([]byte(raw), &models); err != nil {
		t.Fatal(err)
	}
	hide := lmShadowed(models)
	if len(hide) != 1 || !hide["holo-3.1-35b-a3b-mlx"] {
		t.Fatalf("hidden = %v", hide)
	}
}
