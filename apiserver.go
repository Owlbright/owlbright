package main

// Local API so other tools can use the models this app manages:
//   GET  /v1/models
//   POST /v1/chat/completions   OpenAI-style, streamed or not
//   POST /app/ask               {"prompt": "..."} -> plain-text answer
//   POST /app/quick-ask         opens the quick-ask panel in the app
//   POST /mcp                   MCP server (Streamable HTTP, both protocol eras)
// It only listens on 127.0.0.1 and every request needs the bearer token.

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// apiBackend is what the API needs from the app. Tests provide a fake.
type apiBackend interface {
	Settings() Settings
	Resolve(model string) (Endpoint, string, error)
	Prepare(ctx context.Context, ep Endpoint) (release func(), err error)
	APITools() ToolProvider // nil when tools aren't allowed over the API
	QuickAsk(text string)
	// EnsureContext makes sure a model is loaded with at least min tokens
	// of context (LM Studio loads on demand with 8K).
	EnsureContext(ctx context.Context, ep Endpoint, model string, min int)
}

// apiToolContext is the least context a request with tools gets. Coding
// tools send long system prompts and tool lists; at LM Studio's on-demand
// 8K the middle of the prompt is silently cut.
const apiToolContext = 32768

type APIServer struct {
	b   apiBackend
	mu  sync.Mutex
	srv *http.Server
	cfg APIConfig
	err string
}

type APIStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url"`
	Error   string `json:"error,omitempty"`
}

func NewAPIServer(b apiBackend) *APIServer { return &APIServer{b: b} }

func (s *APIServer) Status() APIStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := APIStatus{Running: s.srv != nil, Error: s.err}
	if s.srv != nil {
		st.URL = fmt.Sprintf("http://127.0.0.1:%d", s.cfg.Port)
	}
	return st
}

// Apply starts, stops or restarts the server to match cfg.
func (s *APIServer) Apply(cfg APIConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil && cfg == s.cfg {
		return nil
	}
	if s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.srv.Shutdown(ctx)
		cancel()
		s.srv = nil
	}
	s.cfg = cfg
	s.err = ""
	if !cfg.Enabled {
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	if err != nil {
		s.err = fmt.Sprintf("can't listen on port %d: %v", cfg.Port, err)
		return errors.New(s.err)
	}
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	s.srv = srv
	go func() { _ = srv.Serve(ln) }()
	return nil
}

func (s *APIServer) Close() { _ = s.Apply(APIConfig{}) }

func (s *APIServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", s.models)
	mux.HandleFunc("/v1/chat/completions", s.chatCompletions)
	mux.HandleFunc("/app/ask", s.ask)
	mux.HandleFunc("/app/quick-ask", s.quickAsk)
	mux.HandleFunc("/mcp", s.mcp)
	return s.guard(mux)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "owlbright_error"}})
}

// guard blocks DNS-rebinding (Host/Origin checks) and checks the token.
func (s *APIServer) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		cfg := s.cfg
		s.mu.Unlock()
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			jsonError(w, http.StatusForbidden, "requests must be addressed to localhost")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !strings.HasPrefix(o, "http://127.0.0.1") && !strings.HasPrefix(o, "http://localhost") && o != "null" {
			jsonError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if subtle.ConstantTimeCompare([]byte(got), []byte(cfg.Token)) != 1 || cfg.Token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="owlbright"`)
			jsonError(w, http.StatusUnauthorized, "missing or wrong token. Copy it from Owlbright → Settings → Integrations")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type apiModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
}

// apiModels is what GET /v1/models lists: local models only.
func apiModels(st Settings) []apiModel {
	cs := NewChatService(func(string, any) {})
	list := []apiModel{{ID: "default", Object: "model", OwnedBy: "owlbright"}}
	for _, ep := range st.Endpoints {
		if isCloud(ep) {
			continue
		}
		list = append(list, apiModel{ID: ep.ID, Object: "model", OwnedBy: ep.Name})
		if ids, err := cs.ListModels(ep); err == nil {
			for _, id := range ids {
				list = append(list, apiModel{ID: ep.ID + "/" + id, Object: "model", OwnedBy: ep.Name})
			}
		}
	}
	return list
}

func (s *APIServer) models(w http.ResponseWriter, r *http.Request) {
	list := apiModels(s.b.Settings())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": list})
}

func (s *APIServer) chatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<20))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	modelName, _ := body["model"].(string)
	ep, model, err := s.b.Resolve(modelName)
	if err != nil {
		jsonError(w, http.StatusNotFound, err.Error())
		return
	}
	useTools := body["owlbright_tools"] == true || r.Header.Get("X-Owlbright-Tools") == "true" || r.Header.Get("X-Owlbright-Tools") == "1"
	delete(body, "owlbright_tools")
	release, err := s.b.Prepare(r.Context(), ep)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	defer release()
	if useTools {
		s.toolLoop(w, r, ep, model, body)
		return
	}
	if model != "" {
		body["model"] = model
		if tools, _ := body["tools"].([]any); len(tools) > 0 {
			s.b.EnsureContext(r.Context(), ep, model, apiToolContext)
		}
	} else {
		delete(body, "model")
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(r.Context(), "POST", ep.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		jsonError(w, http.StatusBadGateway, friendlyConnError(ep, err))
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Cache-Control"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 16*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// collector gathers a reply from ChatService events.
type collector struct {
	mu      sync.Mutex
	current strings.Builder // text since the last tool round
	onText  func(string)
}

func (c *collector) emit(name string, data any) {
	switch d := data.(type) {
	case DeltaEvent:
		if d.Content == "" {
			return
		}
		c.mu.Lock()
		c.current.WriteString(d.Content)
		fn := c.onText
		c.mu.Unlock()
		if fn != nil {
			fn(d.Content)
		}
	case SegmentEvent:
		c.mu.Lock()
		c.current.Reset()
		c.mu.Unlock()
	}
}

func (c *collector) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.current.String())
}

// toolLoop answers with the app's own chat loop, using MCP tools that need
// no approval.
func (s *APIServer) toolLoop(w http.ResponseWriter, r *http.Request, ep Endpoint, model string, body map[string]any) {
	raw, _ := json.Marshal(body["messages"])
	var msgs []oaMessage
	if err := json.Unmarshal(raw, &msgs); err != nil || len(msgs) == 0 {
		jsonError(w, http.StatusBadRequest, "messages must be a non-empty list")
		return
	}
	stream := body["stream"] == true
	id := "chatcmpl-" + strings.ReplaceAll(newID(), "-", "")
	created := time.Now().Unix()
	col := &collector{}
	fl, _ := w.(http.Flusher)
	var wmu sync.Mutex
	writeChunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": ep.ID + "/" + model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		wmu.Lock()
		fmt.Fprintf(w, "data: %s\n\n", b)
		if fl != nil {
			fl.Flush()
		}
		wmu.Unlock()
	}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		writeChunk(map[string]any{"role": "assistant"}, nil)
		col.onText = func(t string) { writeChunk(map[string]any{"content": t}, nil) }
	}
	cs := NewChatService(col.emit)
	opt := chatOptions{Model: model, Tools: s.b.APITools(), ContextTokens: ep.ContextTokens}
	if t, ok := body["temperature"].(json.Number); ok {
		opt.Temperature, _ = t.Float64()
	}
	done := cs.run(r.Context(), ep, opt, msgs, id)
	if stream {
		if done.Error != "" {
			writeChunk(map[string]any{"content": "\n\n[error: " + done.Error + "]"}, nil)
		}
		writeChunk(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	if done.Error != "" {
		jsonError(w, http.StatusBadGateway, done.Error)
		return
	}
	resp := map[string]any{"id": id, "object": "chat.completion", "created": created, "model": ep.ID + "/" + model,
		"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": col.text()}, "finish_reason": "stop"}}}
	if done.Stats != nil {
		resp["usage"] = map[string]any{"prompt_tokens": done.Stats.PromptTokens, "completion_tokens": done.Stats.CompletionTokens,
			"total_tokens": done.Stats.PromptTokens + done.Stats.CompletionTokens}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// complete runs one prompt without tools and returns the answer.
func (s *APIServer) complete(ctx context.Context, model, system, prompt string) (string, error) {
	ep, m, err := s.b.Resolve(model)
	if err != nil {
		return "", err
	}
	release, err := s.b.Prepare(ctx, ep)
	if err != nil {
		return "", err
	}
	defer release()
	msgs := []oaMessage{}
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, oaMessage{Role: "system", Content: system})
	}
	msgs = append(msgs, oaMessage{Role: "user", Content: prompt})
	col := &collector{}
	done := NewChatService(col.emit).run(ctx, ep, chatOptions{Model: m, ContextTokens: ep.ContextTokens}, msgs, "api")
	if done.Error != "" {
		return "", errors.New(done.Error)
	}
	return col.text(), nil
}

func (s *APIServer) ask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	var in struct {
		Prompt string `json:"prompt"`
		System string `json:"system"`
		Model  string `json:"model"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if json.Unmarshal(b, &in) != nil || strings.TrimSpace(in.Prompt) == "" {
		// also accept a plain-text body, which is what a simple Shortcut sends
		in.Prompt = strings.TrimSpace(string(b))
	}
	if in.Prompt == "" {
		jsonError(w, http.StatusBadRequest, `send {"prompt": "..."} or plain text`)
		return
	}
	text, err := s.complete(r.Context(), in.Model, in.System, in.Prompt)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, text)
}

func (s *APIServer) quickAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if json.Unmarshal(b, &in) != nil {
		in.Text = strings.TrimSpace(string(b))
	}
	s.b.QuickAsk(in.Text)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- MCP server ----------

var mcpSupported = []string{mcpModernVersion, "2025-11-25", "2025-06-18", "2025-03-26"}

func mcpTools() []map[string]any {
	return []map[string]any{
		{
			"name":        "ask_local_model",
			"title":       "Ask the local model",
			"description": "Send a prompt to a model running locally on this Mac (DeepSeek V4 Flash via ds4, or another local model) and get its answer. Useful for private data, a second opinion, or offloading work. The first call may take a few minutes if the model has to load.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt": map[string]any{"type": "string", "description": "What to ask the model."},
					"system": map[string]any{"type": "string", "description": "Optional system instructions."},
					"model":  map[string]any{"type": "string", "description": "Optional: an id from list_local_models. Defaults to the model selected in Owlbright."},
				},
				"required": []string{"prompt"},
			},
		},
		{
			"name":        "list_local_models",
			"title":       "List local models",
			"description": "List the local models available through Owlbright.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func decodeHeaderValue(v string) string {
	if strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?=") {
		if b, err := base64.StdEncoding.DecodeString(v[len("=?base64?") : len(v)-2]); err == nil {
			return string(b)
		}
	}
	return v
}

func (s *APIServer) mcp(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	enabled := s.cfg.MCPEnabled
	s.mu.Unlock()
	if !enabled {
		jsonError(w, http.StatusNotFound, "the MCP server is turned off in Owlbright settings")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var m rpcMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&m); err != nil {
		writeRPC(w, http.StatusBadRequest, nil, nil, &rpcError{Code: -32700, Message: "parse error"})
		return
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		w.WriteHeader(http.StatusAccepted) // notification
		return
	}
	var params map[string]any
	_ = json.Unmarshal(m.Params, &params)
	meta, _ := params["_meta"].(map[string]any)
	metaVersion, _ := meta["io.modelcontextprotocol/protocolVersion"].(string)
	hv := r.Header.Get("MCP-Protocol-Version")
	modern := metaVersion == mcpModernVersion || hv == mcpModernVersion

	version := hv
	if version == "" {
		version = metaVersion
	}
	if version != "" && !contains(mcpSupported, version) && m.Method != "initialize" {
		data, _ := json.Marshal(map[string]any{"supported": mcpSupported, "requested": version})
		writeRPC(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32022, Message: "Unsupported protocol version", Data: data})
		return
	}
	if modern {
		name, _ := params["name"].(string)
		switch {
		case hv != metaVersion:
			writeRPC(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32020, Message: "MCP-Protocol-Version header does not match _meta"})
			return
		case r.Header.Get("Mcp-Method") != m.Method:
			writeRPC(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32020, Message: "Mcp-Method header does not match the body"})
			return
		case m.Method == "tools/call" && decodeHeaderValue(r.Header.Get("Mcp-Name")) != name:
			writeRPC(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32020, Message: "Mcp-Name header does not match the body"})
			return
		}
	}
	serverInfo := map[string]any{"name": "owlbright", "version": mcpClientVersion}
	instructions := "Gives access to AI models running locally on the user's Mac through the Owlbright app."
	finish := func(res map[string]any) {
		if modern {
			res["resultType"] = "complete"
			res["_meta"] = map[string]any{"io.modelcontextprotocol/serverInfo": serverInfo}
		}
		writeRPC(w, http.StatusOK, m.ID, res, nil)
	}

	switch m.Method {
	case "initialize":
		want, _ := params["protocolVersion"].(string)
		v := "2025-11-25"
		if contains(mcpSupported[1:], want) {
			v = want
		}
		finish(map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{"listChanged": false}}, "serverInfo": serverInfo, "instructions": instructions})
	case "server/discover":
		finish(map[string]any{"supportedVersions": mcpSupported, "capabilities": map[string]any{"tools": map[string]any{}}, "instructions": instructions, "ttlMs": 0, "cacheScope": "private"})
	case "ping":
		finish(map[string]any{})
	case "tools/list":
		res := map[string]any{"tools": append(mcpTools(), s.pilotTools()...)}
		if modern {
			res["ttlMs"] = 0
			res["cacheScope"] = "private"
		}
		finish(res)
	case "tools/call":
		name, _ := params["name"].(string)
		args, _ := params["arguments"].(map[string]any)
		if res, ok := s.callPilotTool(r.Context(), name, args); ok {
			finish(res)
			return
		}
		text, isErr := s.runMCPTool(r.Context(), name, args)
		finish(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isErr})
	default:
		status := http.StatusOK
		if modern {
			status = http.StatusNotFound
		}
		writeRPC(w, status, m.ID, nil, &rpcError{Code: -32601, Message: "Method not found: " + m.Method})
	}
}

func (s *APIServer) runMCPTool(ctx context.Context, name string, args map[string]any) (string, bool) {
	switch name {
	case "ask_local_model":
		prompt, _ := args["prompt"].(string)
		if strings.TrimSpace(prompt) == "" {
			return "prompt is required", true
		}
		system, _ := args["system"].(string)
		model, _ := args["model"].(string)
		text, err := s.complete(ctx, model, system, prompt)
		if err != nil {
			return "Error: " + err.Error(), true
		}
		if text == "" {
			text = "(the model returned an empty answer)"
		}
		return text, false
	case "list_local_models":
		st := s.b.Settings()
		cs := NewChatService(func(string, any) {})
		var lines []string
		for _, ep := range st.Endpoints {
			if isCloud(ep) {
				continue
			}
			line := fmt.Sprintf("%s (%s)", ep.ID, ep.Name)
			if ep.ID == st.ActiveEndpoint {
				line += " [selected in the app]"
			}
			lines = append(lines, line)
			if ids, err := cs.ListModels(ep); err == nil {
				for _, id := range ids {
					lines = append(lines, "  "+ep.ID+"/"+id)
				}
			} else if ep.Managed {
				lines = append(lines, "  (not loaded right now; it starts on first use)")
			}
		}
		return strings.Join(lines, "\n"), false
	}
	return "unknown tool " + name, true
}

func writeRPC(w http.ResponseWriter, status int, id json.RawMessage, result any, rerr *rpcError) {
	msg := map[string]any{"jsonrpc": "2.0"}
	if len(id) > 0 {
		msg["id"] = id
	} else {
		msg["id"] = nil
	}
	if rerr != nil {
		msg["error"] = rerr
	} else {
		msg["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(msg)
}
