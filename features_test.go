package main

import (
	"archive/zip"
	"bytes"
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

// memKeys is an in-memory KeyStore for tests.
type memKeys struct {
	mu  sync.Mutex
	key []byte
}

func (m *memKeys) Get() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key == nil {
		return nil, errors.New("no key")
	}
	return m.key, nil
}
func (m *memKeys) Set(k []byte) error { m.mu.Lock(); m.key = k; m.mu.Unlock(); return nil }
func (m *memKeys) Delete() error      { m.mu.Lock(); m.key = nil; m.mu.Unlock(); return nil }

// ---------- encryption ----------

func TestEncryption(t *testing.T) {
	dir := t.TempDir()
	keys := &memKeys{}
	s, _ := NewStore(dir, keys)
	st, _ := s.LoadSettings()
	st.SystemPrompt = "secret system prompt"
	s.SaveSettings(st)
	s.SaveConversation(Conversation{ID: "c1", Title: "Bank details", Messages: []Message{{Role: "user", Content: "my secret plan"}}})
	s.SaveProject(Project{Name: "Acme", Instructions: "confidential"})

	if err := s.SetEncryption(true); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"settings.json", "projects.json", "conversations/c1.json"} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		if !isEncrypted(b) || bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("confidential")) {
			t.Fatalf("%s not encrypted: %.60s", f, b)
		}
	}
	// reads still work, and new writes are encrypted
	c, err := s.GetConversation("c1")
	if err != nil || c.Messages[0].Content != "my secret plan" {
		t.Fatalf("%v %v", c, err)
	}
	s.SaveConversation(Conversation{ID: "c2", Title: "new", Messages: []Message{{Role: "user", Content: "also secret"}}})
	b, _ := os.ReadFile(filepath.Join(dir, "conversations/c2.json"))
	if !isEncrypted(b) {
		t.Fatal("new file not encrypted")
	}
	hits, _ := s.ListConversations("secret plan", "")
	if len(hits) != 1 {
		t.Fatalf("search over encrypted data: %v", hits)
	}
	// reopen with the key
	s2, _ := NewStore(dir, keys)
	if s2.LockError() != "" {
		t.Fatal(s2.LockError())
	}
	st2, err := s2.LoadSettings()
	if err != nil || st2.SystemPrompt != "secret system prompt" {
		t.Fatalf("%v %v", st2.SystemPrompt, err)
	}
	// reopen without the key: locked with a clear error
	s3, _ := NewStore(dir, &memKeys{})
	if s3.LockError() == "" {
		t.Fatal("expected lock error")
	}
	if _, err := s3.GetConversation("c1"); err == nil {
		t.Fatal("read without key should fail")
	}
	// turn off
	if err := s.SetEncryption(false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "conversations/c1.json"))
	if isEncrypted(b) || !bytes.Contains(b, []byte("my secret plan")) {
		t.Fatal("not decrypted")
	}
	if keys.key != nil {
		t.Fatal("key not removed")
	}
}

// ---------- projects ----------

func TestProjects(t *testing.T) {
	s, _ := NewStore(t.TempDir(), &memKeys{})
	p, err := s.SaveProject(Project{Name: "MBA", Instructions: "Use APA style", Files: []Attachment{{Name: "syllabus.txt", Content: "week 1"}}})
	if err != nil || p.ID == "" {
		t.Fatal(err)
	}
	if _, err := s.SaveProject(Project{Name: "  "}); err == nil {
		t.Fatal("empty name accepted")
	}
	s.SaveConversation(Conversation{ID: "a", ProjectID: p.ID, UpdatedAt: 2})
	s.SaveConversation(Conversation{ID: "b", UpdatedAt: 1})
	in, _ := s.ListConversations("", p.ID)
	all, _ := s.ListConversations("", "")
	if len(in) != 1 || in[0].ID != "a" || len(all) != 2 {
		t.Fatalf("%v %v", in, all)
	}
	ctx := projectContext(&p)
	if !strings.Contains(ctx, "Use APA style") || !strings.Contains(ctx, "week 1") {
		t.Fatal(ctx)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetConversation("a")
	if c.ProjectID != "" {
		t.Fatal("chat still in deleted project")
	}
	list, _ := s.ListProjects()
	if len(list) != 0 {
		t.Fatal(list)
	}
}

// ---------- import ----------

const chatgptFixture = `[{"title":"Trip ideas","create_time":1700000000.5,"update_time":1700000100,"current_node":"n4","conversation_id":"abc-123","default_model_slug":"gpt-5","mapping":{
 "root":{"id":"root","message":null,"parent":null,"children":["n1"]},
 "n1":{"id":"n1","parent":"root","children":["n2","n2b"],"message":{"author":{"role":"user"},"create_time":1700000001,"content":{"content_type":"text","parts":["Where should I go in Spain?"]},"metadata":{}}},
 "n2b":{"id":"n2b","parent":"n1","children":[],"message":{"author":{"role":"assistant"},"content":{"content_type":"text","parts":["OLD BRANCH"]},"metadata":{}}},
 "n2":{"id":"n2","parent":"n1","children":["n3"],"message":{"author":{"role":"assistant"},"create_time":1700000002,"content":{"content_type":"thoughts","thoughts":[]},"metadata":{}}},
 "n3":{"id":"n3","parent":"n2","children":["n4"],"message":{"author":{"role":"assistant"},"create_time":1700000003,"content":{"content_type":"text","parts":["Try Seville."]},"metadata":{}}},
 "n4":{"id":"n4","parent":"n3","children":[],"message":{"author":{"role":"user"},"create_time":1700000004,"content":{"content_type":"multimodal_text","parts":[{"content_type":"image_asset_pointer"},"What about this?"]},"metadata":{}}}
}}]`

const claudeFixture = `[{"uuid":"c-9","name":"Go question","created_at":"2026-03-05T10:30:00Z","updated_at":"2026-03-05T11:45:00.123Z","chat_messages":[
 {"sender":"human","text":"How do I embed files in Go?","created_at":"2026-03-05T10:30:00Z","attachments":[{"file_name":"main.go","extracted_content":"package main"}]},
 {"sender":"assistant","text":"","content":[{"type":"text","text":"Use the embed package."}],"created_at":"2026-03-05T10:30:05Z"}]}]`

func TestImportChatGPTZip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "export.zip")
	f, _ := os.Create(zp)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("export/conversations-000.json")
	w.Write([]byte(chatgptFixture))
	zw.Close()
	f.Close()
	convs, src, err := ParseChatExport(zp)
	if err != nil || src != "ChatGPT" || len(convs) != 1 {
		t.Fatalf("%v %v %v", convs, src, err)
	}
	c := convs[0]
	if c.ID != "chatgpt-abc-123" || c.Title != "Trip ideas" || len(c.Messages) != 3 {
		t.Fatalf("%+v", c)
	}
	if c.Messages[1].Content != "Try Seville." || strings.Contains(fmt.Sprint(c.Messages), "OLD BRANCH") {
		t.Fatalf("wrong branch: %+v", c.Messages)
	}
	if c.Messages[2].Content != "[image]\nWhat about this?" || c.Messages[2].ParentID != c.Messages[1].ID || c.LeafID != c.Messages[2].ID {
		t.Fatalf("%+v", c.Messages[2])
	}
}

func TestImportClaudeJSON(t *testing.T) {
	p := filepath.Join(t.TempDir(), "conversations.json")
	os.WriteFile(p, []byte(claudeFixture), 0o644)
	convs, src, err := ParseChatExport(p)
	if err != nil || src != "Claude" || len(convs) != 1 {
		t.Fatalf("%v %v", src, err)
	}
	c := convs[0]
	if c.Title != "Go question" || len(c.Messages) != 2 || c.Messages[1].Content != "Use the embed package." || c.Messages[0].Attachments[0].Content != "package main" {
		t.Fatalf("%+v", c)
	}
	if c.UpdatedAt == 0 || c.Messages[0].CreatedAt == 0 {
		t.Fatal("dates not parsed")
	}
	// JSON lines variant
	lines := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(claudeFixture, "["), "]"), "\n", "")
	p2 := filepath.Join(t.TempDir(), "conversations.jsonl")
	os.WriteFile(p2, []byte(lines+"\n"+lines+"\n"), 0o644)
	convs, _, err = ParseChatExport(p2)
	if err != nil || len(convs) != 2 {
		t.Fatalf("jsonl: %d %v", len(convs), err)
	}
	if _, _, err := ParseChatExport(filepath.Join(t.TempDir(), "x.json")); err == nil {
		t.Fatal("missing file should error")
	}
}

// ---------- context trimming, images, stats ----------

func TestTrimToFit(t *testing.T) {
	big := strings.Repeat("word ", 2000) // ~2860 tokens
	msgs := []oaMessage{{Role: "system", Content: "sys"}}
	for i := 0; i < 5; i++ {
		msgs = append(msgs, oaMessage{Role: "user", Content: big}, oaMessage{Role: "assistant", Content: big})
	}
	out, dropped := trimToFit(msgs, 8000)
	if dropped == 0 || out[0].Role != "system" || !strings.Contains(out[0].Content.(string), "left out") {
		t.Fatalf("dropped=%d first=%v", dropped, out[0])
	}
	total := 0
	for _, m := range out {
		total += estimateMsg(m)
	}
	if total > 8000 || out[len(out)-1].Role != "assistant" || out[1].Role != "user" {
		t.Fatalf("total=%d roles=%v", total, out)
	}
	same, d := trimToFit(msgs[:3], 1_000_000)
	if d != 0 || len(same) != 3 {
		t.Fatal("trimmed when it fit")
	}
}

func TestImagesAndStats(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		time.Sleep(50 * time.Millisecond)
		for i := 0; i < 10; i++ {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"tok "}}]}`+"\n\n")
			fl.Flush()
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":321,"completion_tokens":10}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	done := make(chan DoneEvent, 1)
	cs := NewChatService(func(n string, d any) {
		if e, ok := d.(DoneEvent); ok {
			done <- e
		}
	})
	msgs := []Message{{Role: "user", Content: "what is this?", Attachments: []Attachment{{Name: "a.png", Kind: "image", Content: "data:image/png;base64,AAAA"}, {Name: "n.txt", Content: "notes"}}}}
	cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{ContextTokens: 32768}, ChatRequest{StreamID: "x", Messages: msgs})
	d := <-done
	if d.Error != "" || d.Stats == nil {
		t.Fatalf("%+v", d)
	}
	if d.Stats.PromptTokens != 321 || d.Stats.CompletionTokens != 10 || d.Stats.Estimated || d.Stats.TTFTMs < 40 || d.Stats.TokensPerSec <= 0 {
		t.Fatalf("stats %+v", d.Stats)
	}
	b, _ := json.Marshal(got["messages"])
	if !strings.Contains(string(b), `"type":"image_url"`) || !strings.Contains(string(b), "data:image/png;base64,AAAA") || !strings.Contains(string(b), "notes") {
		t.Fatalf("image content: %s", b)
	}
}

func TestBeforeHookAndStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"hi"}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	var mu sync.Mutex
	var statuses []string
	done := make(chan DoneEvent, 1)
	cs := NewChatService(func(n string, d any) {
		switch e := d.(type) {
		case StatusEvent:
			mu.Lock()
			statuses = append(statuses, e.Text)
			mu.Unlock()
		case DoneEvent:
			done <- e
		}
	})
	after := false
	cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{
		Before: func(ctx context.Context, status func(string)) error { status("Loading…"); return nil },
		After:  func() { after = true },
	}, ChatRequest{StreamID: "y", Messages: []Message{{Role: "user", Content: "x"}}})
	d := <-done
	if d.Error != "" || !after || len(statuses) != 2 || statuses[0] != "Loading…" || statuses[1] != "" {
		t.Fatalf("%+v after=%v statuses=%q", d, after, statuses)
	}
	// a failing Before ends the reply with its error
	cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{Before: func(context.Context, func(string)) error { return errors.New("no ds4-server") }}, ChatRequest{StreamID: "z", Messages: []Message{{Role: "user", Content: "x"}}})
	if d := <-done; d.Error != "no ds4-server" {
		t.Fatalf("%+v", d)
	}
}

// ---------- idle unload ----------

func TestIdleUnload(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nPORT=\"\"\nwhile [ $# -gt 0 ]; do case \"$1\" in --port) PORT=\"$2\"; shift;; esac; shift; done\nexec python3 -c \"\nimport http.server\nclass H(http.server.BaseHTTPRequestHandler):\n    def do_GET(s):\n        s.send_response(200); s.end_headers(); s.wfile.write(b'{}')\n    def log_message(*a): pass\nhttp.server.HTTPServer(('127.0.0.1',$PORT),H).serve_forever()\n\"\n"
	os.WriteFile(filepath.Join(dir, "ds4-server"), []byte(script), 0o755)
	var mu sync.Mutex
	var last ServerStatus
	m := NewServerManager(func(_ string, d any) {
		if s, ok := d.(ServerStatus); ok {
			mu.Lock()
			last = s
			mu.Unlock()
		}
	}, filepath.Join(dir, "log"), ServerConfig{Ds4Dir: dir, Port: 18599, Ctx: 1024, IdleMinutes: 5})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := m.EnsureReady(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	release := m.Acquire()
	if m.checkIdle(time.Now().Add(time.Hour)) {
		t.Fatal("unloaded while busy")
	}
	release()
	if m.checkIdle(time.Now().Add(4 * time.Minute)) {
		t.Fatal("unloaded too early")
	}
	if !m.checkIdle(time.Now().Add(6 * time.Minute)) {
		t.Fatal("did not unload when idle")
	}
	// The status is written first and its event sent right after: wait for it.
	var msg string
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		msg = last.Message
		mu.Unlock()
		if strings.Contains(msg, "without use") {
			break
		}
	}
	if m.Status().State != "stopped" || !strings.Contains(msg, "without use") {
		t.Fatalf("%+v / %q", m.Status(), msg)
	}
	// next use starts it again
	if err := m.EnsureReady(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	m.Stop()
}

// ---------- local API and MCP server ----------

type fakeBackend struct {
	st      Settings
	tools   ToolProvider
	quick   []string
	ensured []int // EnsureContext minimums asked for
}

func (f *fakeBackend) Settings() Settings { return f.st }
func (f *fakeBackend) Resolve(model string) (Endpoint, string, error) {
	ep := f.st.Endpoints[0]
	if i := strings.Index(model, "/"); i > 0 {
		return ep, model[i+1:], nil
	}
	return ep, "", nil
}
func (f *fakeBackend) Prepare(context.Context, Endpoint) (func(), error)    { return func() {}, nil }
func (f *fakeBackend) EnsureContext(_ context.Context, _ Endpoint, _ string, min int) {
	f.ensured = append(f.ensured, min)
}
func (f *fakeBackend) APITools() ToolProvider                               { return f.tools }
func (f *fakeBackend) QuickAsk(t string)                                    { f.quick = append(f.quick, t) }

func upstreamModel(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			fmt.Fprint(w, `{"data":[{"id":"deepseek-v4-flash"}]}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		msgs := body["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			if _, hasTools := body["tools"]; hasTools && last["role"] != "tool" {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"calc__add","arguments":"{}"}}]}}]}`+"\n\ndata: [DONE]\n\n")
				return
			}
			fmt.Fprintf(w, "data: {\"model\":\"%v\",\"choices\":[{\"delta\":{\"content\":\"echo: %v\"}}]}\n\ndata: [DONE]\n\n", body["model"], last["content"])
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"plain: %v"}}],"model":"%v"}`, last["content"], body["model"])
	}))
}

func startAPI(t *testing.T, b *fakeBackend, port int) (*APIServer, string) {
	s := NewAPIServer(b)
	cfg := APIConfig{Enabled: true, Port: port, Token: "tok", MCPEnabled: true}
	b.st.API = cfg
	if err := s.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	return s, fmt.Sprintf("http://127.0.0.1:%d", port)
}

func doReq(t *testing.T, method, url, token, body string, hdr map[string]string) (int, string) {
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestAPIServer(t *testing.T) {
	up := upstreamModel(t)
	defer up.Close()
	b := &fakeBackend{st: Settings{Endpoints: []Endpoint{{ID: "ds4", Name: "ds4", BaseURL: up.URL, ContextTokens: 32768}}, ActiveEndpoint: "ds4"}}
	s, base := startAPI(t, b, 18686)
	defer s.Close()

	if code, _ := doReq(t, "GET", base+"/v1/models", "", "", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := doReq(t, "GET", base+"/v1/models", "wrong", "", nil); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code, _ := doReq(t, "GET", base+"/v1/models", "tok", "", map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("bad origin: %d", code)
	}
	req, _ := http.NewRequest("GET", base+"/v1/models", nil)
	req.Host = "attacker.example:18686"
	req.Header.Set("Authorization", "Bearer tok")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 403 {
		t.Fatalf("dns rebinding host: %d", resp.StatusCode)
	}
	code, body := doReq(t, "GET", base+"/v1/models", "tok", "", nil)
	if code != 200 || !strings.Contains(body, `"ds4/deepseek-v4-flash"`) {
		t.Fatalf("%d %s", code, body)
	}
	// proxy, streamed and not
	code, body = doReq(t, "POST", base+"/v1/chat/completions", "tok", `{"model":"ds4/deepseek-v4-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	if code != 200 || !strings.Contains(body, "echo: hi") || !strings.Contains(body, "deepseek-v4-flash") {
		t.Fatalf("stream proxy %d %s", code, body)
	}
	code, body = doReq(t, "POST", base+"/v1/chat/completions", "tok", `{"messages":[{"role":"user","content":"yo"}]}`, nil)
	if code != 200 || !strings.Contains(body, "plain: yo") {
		t.Fatalf("plain proxy %d %s", code, body)
	}
	if len(b.ensured) != 0 {
		t.Fatalf("a request without tools asked for more context: %v", b.ensured)
	}
	// A coding tool's request (tools listed) gets at least 32K of context.
	code, _ = doReq(t, "POST", base+"/v1/chat/completions", "tok", `{"model":"ds4/deepseek-v4-flash","tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":"hi"}]}`, nil)
	if code != 200 || len(b.ensured) != 1 || b.ensured[0] != apiToolContext {
		t.Fatalf("tools request: %d, ensured %v", code, b.ensured)
	}
	// /app/ask with JSON and with plain text
	code, body = doReq(t, "POST", base+"/app/ask", "tok", `{"prompt":"what time"}`, nil)
	if code != 200 || body != "echo: what time" {
		t.Fatalf("ask %d %q", code, body)
	}
	code, body = doReq(t, "POST", base+"/app/ask", "tok", `plain words`, nil)
	if code != 200 || body != "echo: plain words" {
		t.Fatalf("ask text %d %q", code, body)
	}
	// tool loop over the API
	ft := &fakeTools{}
	b.tools = ft
	code, body = doReq(t, "POST", base+"/v1/chat/completions", "tok", `{"owlbright_tools":true,"messages":[{"role":"user","content":"add"}]}`, nil)
	if code != 200 || !strings.Contains(body, `echo: 42`) || len(ft.calls) != 1 {
		t.Fatalf("tool loop %d %s calls=%v", code, body, ft.calls)
	}
	code, body = doReq(t, "POST", base+"/v1/chat/completions", "tok", `{"owlbright_tools":true,"stream":true,"messages":[{"role":"user","content":"add"}]}`, nil)
	if code != 200 || !strings.Contains(body, `"content":"echo: 42"`) || !strings.HasSuffix(strings.TrimSpace(body), "[DONE]") {
		t.Fatalf("tool loop stream %d %s", code, body)
	}
	// quick-ask hook
	if code, _ := doReq(t, "POST", base+"/app/quick-ask", "tok", `{"text":"hello"}`, nil); code != 204 || len(b.quick) != 1 || b.quick[0] != "hello" {
		t.Fatalf("quick ask %d %v", code, b.quick)
	}
	// turning it off closes the port
	s.Apply(APIConfig{})
	if _, err := http.Get(base + "/v1/models"); err == nil {
		t.Fatal("still listening after disable")
	}
}

func TestMCPServerWithOurClient(t *testing.T) {
	up := upstreamModel(t)
	defer up.Close()
	b := &fakeBackend{st: Settings{Endpoints: []Endpoint{{ID: "ds4", Name: "ds4", BaseURL: up.URL}}, ActiveEndpoint: "ds4"}}
	s, base := startAPI(t, b, 18687)
	defer s.Close()
	srv := MCPServer{Transport: "http", URL: base + "/mcp", Headers: map[string]string{"Authorization": "Bearer tok"}}
	ctx := context.Background()
	cl, err := dialMCP(ctx, srv, "")
	if err != nil {
		t.Fatal(err)
	}
	if !cl.modern || len(cl.tools) != 2 {
		t.Fatalf("modern=%v tools=%v", cl.modern, cl.tools)
	}
	out, isErr, err := cl.callTool(ctx, "ask_local_model", `{"prompt":"ping","model":"ds4/x"}`)
	if err != nil || isErr || out != "echo: ping" {
		t.Fatalf("%q %v %v", out, isErr, err)
	}
	out, _, _ = cl.callTool(ctx, "list_local_models", `{}`)
	if !strings.Contains(out, "ds4/deepseek-v4-flash") {
		t.Fatal(out)
	}
	// legacy client: initialize handshake, no headers
	code, body := doReq(t, "POST", base+"/mcp", "tok", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`, nil)
	if code != 200 || !strings.Contains(body, `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("%d %s", code, body)
	}
	code, _ = doReq(t, "POST", base+"/mcp", "tok", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, map[string]string{"MCP-Protocol-Version": "2025-06-18"})
	if code != 202 {
		t.Fatalf("notification %d", code)
	}
	code, body = doReq(t, "POST", base+"/mcp", "tok", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask_local_model","arguments":{"prompt":"legacy"}}}`, map[string]string{"MCP-Protocol-Version": "2025-06-18"})
	if code != 200 || !strings.Contains(body, "echo: legacy") || strings.Contains(body, "resultType") {
		t.Fatalf("%d %s", code, body)
	}
	// modern request with mismatched headers is rejected
	code, body = doReq(t, "POST", base+"/mcp", "tok", `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call"})
	if code != 400 || !strings.Contains(body, "-32020") {
		t.Fatalf("%d %s", code, body)
	}
	code, body = doReq(t, "POST", base+"/mcp", "tok", `{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{}}`, map[string]string{"MCP-Protocol-Version": "1999-01-01"})
	if code != 400 || !strings.Contains(body, "-32022") || !strings.Contains(body, "2026-07-28") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := doReq(t, "GET", base+"/mcp", "tok", "", nil); code != 405 {
		t.Fatalf("GET %d", code)
	}
}
