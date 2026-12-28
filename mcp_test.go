package main

import (
	"context"
	"encoding/json"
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

// ---------- fake stdio servers (python) ----------

const fakeStdio = `
import sys, json, time
mode = sys.argv[1]
initialized = False
def send(o):
    sys.stdout.write(json.dumps(o) + "\n"); sys.stdout.flush()
def meta_ok(p):
    return isinstance(p, dict) and p.get("_meta", {}).get("io.modelcontextprotocol/protocolVersion") == "2026-07-28"
TOOLS1 = [{"name": "echo", "description": "Echo text", "inputSchema": {"type": "object", "properties": {"text": {"type": "string"}}}}]
TOOLS2 = [{"name": "add", "description": "Add numbers", "inputSchema": {"type": "object", "properties": {"a": {"type": "number"}, "b": {"type": "number"}}}},
          {"name": "slow", "description": "Sleeps", "inputSchema": {"type": "object"}}]
for line in sys.stdin:
    m = json.loads(line)
    mid, method, p = m.get("id"), m.get("method"), m.get("params") or {}
    if "result" in m or "error" in m:
        sys.stderr.write("client replied: %s\n" % line.strip()); continue
    if method == "notifications/cancelled":
        sys.stderr.write("CANCELLED %s\n" % p.get("requestId")); sys.stderr.flush(); continue
    if method == "notifications/initialized":
        initialized = True
        send({"jsonrpc": "2.0", "id": "srv-1", "method": "ping"})
        continue
    if mode == "modern":
        if not meta_ok(p):
            send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32600, "message": "missing _meta"}}); continue
        if method == "server/discover":
            send({"jsonrpc": "2.0", "id": mid, "result": {"resultType": "complete", "supportedVersions": ["2026-07-28"], "capabilities": {"tools": {}}, "serverInfo": {"name": "fake", "version": "1"}}}); continue
    else:
        if method == "server/discover":
            if mode == "silent":
                continue
            send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "Method not found"}}); continue
        if method == "initialize":
            send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}}, "serverInfo": {"name": "legacy", "version": "1"}}}); continue
        if not initialized:
            send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32002, "message": "not initialized"}}); continue
    if method == "tools/list":
        if p.get("cursor") == "page2":
            send({"jsonrpc": "2.0", "id": mid, "result": {"tools": TOOLS2}})
        else:
            send({"jsonrpc": "2.0", "id": mid, "result": {"tools": TOOLS1, "nextCursor": "page2"}})
        continue
    if method == "tools/call":
        name, args = p["name"], p.get("arguments", {})
        if name == "echo":
            send({"jsonrpc": "2.0", "id": mid, "result": {"content": [{"type": "text", "text": "echo: " + args.get("text", "")}]}})
        elif name == "add":
            send({"jsonrpc": "2.0", "id": mid, "result": {"content": [], "structuredContent": {"sum": args["a"] + args["b"]}}})
        elif name == "slow":
            pass  # never answer; the client must cancel
        continue
    send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "Method not found"}})
`

func writeFake(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "fake_mcp.py")
	if err := os.WriteFile(p, []byte(fakeStdio), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStdioModernAndLegacy(t *testing.T) {
	script := writeFake(t)
	for _, mode := range []string{"modern", "legacy", "silent"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "silent" && testing.Short() {
				t.Skip()
			}
			logp := filepath.Join(t.TempDir(), "log.txt")
			srv := MCPServer{ID: "s", Name: "Fake", Transport: "stdio", Command: "python3", Args: []string{script, mode}}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cl, err := dialMCP(ctx, srv, logp)
			if err != nil {
				t.Fatalf("dial: %v (log: %s)", err, lastLines(logp, 5))
			}
			defer cl.c.close()
			if cl.modern != (mode == "modern") {
				t.Fatalf("modern=%v", cl.modern)
			}
			if len(cl.tools) != 3 {
				t.Fatalf("tools (pagination): %+v", cl.tools)
			}
			out, isErr, err := cl.callTool(ctx, "echo", `{"text":"hi"}`)
			if err != nil || isErr || out != "echo: hi" {
				t.Fatalf("echo: %q %v %v", out, isErr, err)
			}
			out, _, err = cl.callTool(ctx, "add", `{"a":2,"b":40}`)
			if err != nil || !strings.Contains(strings.ReplaceAll(out, " ", ""), `"sum":42`) {
				t.Fatalf("add: %q %v", out, err)
			}
			// cancellation sends notifications/cancelled
			cctx, ccancel := context.WithTimeout(ctx, 300*time.Millisecond)
			_, _, err = cl.callTool(cctx, "slow", `{}`)
			ccancel()
			if err == nil {
				t.Fatal("slow call should have been cancelled")
			}
			time.Sleep(300 * time.Millisecond)
			wantCancels := 1
			if mode == "silent" {
				wantCancels = 2 // the timed-out probe was cancelled too
			}
			if strings.Count(lastLines(logp, 10), "CANCELLED") < wantCancels {
				t.Fatalf("server never saw cancel: %s", lastLines(logp, 10))
			}
			if mode == "legacy" && !strings.Contains(lastLines(logp, 10), `"result": {}`) && !strings.Contains(lastLines(logp, 10), `"result":{}`) {
				t.Fatalf("client didn't answer ping: %s", lastLines(logp, 10))
			}
		})
	}
}

func TestStdioMissingCommand(t *testing.T) {
	_, err := dialMCP(context.Background(), MCPServer{Transport: "stdio", Command: "definitely-not-a-cmd-xyz"}, filepath.Join(t.TempDir(), "l"))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("got %v", err)
	}
}

func TestStdioCrash(t *testing.T) {
	_, err := dialMCP(context.Background(), MCPServer{Transport: "stdio", Command: "sh", Args: []string{"-c", "echo boom >&2; exit 3"}}, filepath.Join(t.TempDir(), "l"))
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("got %v", err)
	}
}

// ---------- fake HTTP servers ----------

func jsonRPC(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var httpTools = []map[string]any{
	{"name": "echo", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}},
	{"name": "query", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{
		"region": map[string]any{"type": "string", "x-mcp-header": "Region"},
		"opts":   map[string]any{"type": "object", "properties": map[string]any{"limit": map[string]any{"type": "integer", "x-mcp-header": "Limit"}}},
	}}},
	{"name": "bad", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{
		"list": map[string]any{"type": "array", "items": map[string]any{"type": "string", "x-mcp-header": "Item"}},
	}}},
}

func modernHTTP(t *testing.T, seen *sync.Map) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m rpcMessage
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		var p map[string]any
		_ = json.Unmarshal(m.Params, &p)
		meta, _ := p["_meta"].(map[string]any)
		if r.Header.Get("MCP-Protocol-Version") != "2026-07-28" || r.Header.Get("Mcp-Method") != m.Method || meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
			jsonRPC(w, 400, map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32020, "message": "header mismatch"}})
			return
		}
		switch m.Method {
		case "server/discover":
			jsonRPC(w, 200, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"resultType": "complete"}})
		case "tools/list":
			jsonRPC(w, 200, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"tools": httpTools, "ttlMs": 0, "cacheScope": "private"}})
		case "tools/call":
			if r.Header.Get("Mcp-Name") != p["name"] {
				jsonRPC(w, 400, map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32020, "message": "name mismatch"}})
				return
			}
			seen.Store("Mcp-Param-Region", r.Header.Get("Mcp-Param-Region"))
			seen.Store("Mcp-Param-Limit", r.Header.Get("Mcp-Param-Limit"))
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1}}`)
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"resultType": "complete", "content": []any{map[string]any{"type": "text", "text": "ok " + string(body[:0]) + fmt.Sprint(p["arguments"])}}}})
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
		default:
			jsonRPC(w, 404, map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "nope"}})
		}
	}))
}

func legacyHTTP(t *testing.T) *httptest.Server {
	var mu sync.Mutex
	initialized := false
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			w.WriteHeader(200)
			return
		}
		var m rpcMessage
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		if m.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sess-123")
			jsonRPC(w, 200, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}}})
			return
		}
		if r.Header.Get("Mcp-Session-Id") != "sess-123" {
			w.WriteHeader(400)
			fmt.Fprint(w, "Bad Request: No valid session ID provided")
			return
		}
		if r.Header.Get("MCP-Protocol-Version") != "2025-11-25" {
			w.WriteHeader(400)
			fmt.Fprint(w, "bad protocol header")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch m.Method {
		case "notifications/initialized":
			initialized = true
			w.WriteHeader(202)
		case "tools/list":
			if !initialized {
				w.WriteHeader(400)
				return
			}
			jsonRPC(w, 200, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"tools": httpTools[:1]}})
		case "tools/call":
			w.Header().Set("Content-Type", "text/event-stream")
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "legacy ok"}}, "isError": false}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
	}))
}

func TestHTTPModern(t *testing.T) {
	var seen sync.Map
	srv := modernHTTP(t, &seen)
	defer srv.Close()
	cl, err := dialMCP(context.Background(), MCPServer{Transport: "http", URL: srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !cl.modern {
		t.Fatal("expected modern")
	}
	if len(cl.tools) != 2 || len(cl.skipped) != 1 {
		t.Fatalf("tools=%v skipped=%v (the 'bad' x-mcp-header tool must be dropped)", cl.tools, cl.skipped)
	}
	out, isErr, err := cl.callTool(context.Background(), "query", `{"region":"us-west1","opts":{"limit":42}}`)
	if err != nil || isErr || !strings.HasPrefix(out, "ok ") {
		t.Fatalf("%q %v %v", out, isErr, err)
	}
	if v, _ := seen.Load("Mcp-Param-Region"); v != "us-west1" {
		t.Fatalf("region header %v", v)
	}
	if v, _ := seen.Load("Mcp-Param-Limit"); v != "42" {
		t.Fatalf("limit header %v", v)
	}
}

func TestHTTPLegacy(t *testing.T) {
	srv := legacyHTTP(t)
	defer srv.Close()
	cl, err := dialMCP(context.Background(), MCPServer{Transport: "http", URL: srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	if cl.modern || len(cl.tools) != 1 {
		t.Fatalf("modern=%v tools=%v", cl.modern, cl.tools)
	}
	out, _, err := cl.callTool(context.Background(), "echo", `{"text":"x"}`)
	if err != nil || out != "legacy ok" {
		t.Fatalf("%q %v", out, err)
	}
	cl.c.close()
}

func TestHTTPVersionFallback(t *testing.T) {
	// A dual-era server that only offers older versions answers with -32022.
	legacy := legacyHTTP(t)
	defer legacy.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("MCP-Protocol-Version") == "2026-07-28" {
			jsonRPC(w, 400, map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32022, "message": "Unsupported protocol version", "data": map[string]any{"supported": []string{"2025-06-18", "2025-11-25"}}}})
			return
		}
		// proxy everything else to the legacy server
		req, _ := http.NewRequest(r.Method, legacy.URL, r.Body)
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	cl, err := dialMCP(context.Background(), MCPServer{Transport: "http", URL: srv.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	if cl.modern {
		t.Fatal("should have fallen back")
	}
}

func TestHTTPAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			return
		}
		jsonRPC(w, 200, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"tools": []any{}}})
	}))
	defer srv.Close()
	_, err := dialMCP(context.Background(), MCPServer{Transport: "http", URL: srv.URL}, "")
	if err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Fatalf("got %v", err)
	}
	_, err = dialMCP(context.Background(), MCPServer{Transport: "http", URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer secret"}}, "")
	if err != nil {
		t.Fatalf("with header: %v", err)
	}
}

func TestHeaderEncoding(t *testing.T) {
	cases := map[string]string{
		"us-west1":           "us-west1",
		"Hello, 世界":          "=?base64?SGVsbG8sIOS4lueVjA==?=",
		" padded ":           "=?base64?IHBhZGRlZCA=?=",
		"line1\nline2":       "=?base64?bGluZTEKbGluZTI=?=",
		"=?base64?literal?=": "=?base64?PT9iYXNlNjQ/bGl0ZXJhbD89?=",
	}
	for in, want := range cases {
		if got := encodeHeaderValue(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestParseMCPConfig(t *testing.T) {
	list, err := ParseMCPConfig(`{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_TOKEN":"x"}},"remote":{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer t"}}}}`)
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %v", list, err)
	}
	if list[0].Name != "github" || list[0].Transport != "stdio" || list[0].Env["GITHUB_TOKEN"] != "x" || !list[0].Enabled {
		t.Fatalf("%+v", list[0])
	}
	if list[1].Transport != "http" || list[1].Headers["Authorization"] != "Bearer t" {
		t.Fatalf("%+v", list[1])
	}
	if _, err := ParseMCPConfig(`{"mcpServers":{"x":{}}}`); err == nil {
		t.Fatal("expected error for empty server")
	}
	if _, err := ParseMCPConfig(`not json`); err == nil {
		t.Fatal("expected error")
	}
}

func TestManager(t *testing.T) {
	script := writeFake(t)
	legacy := legacyHTTP(t)
	defer legacy.Close()
	var mu sync.Mutex
	var last []MCPServerStatus
	m := NewMCPManager(func(name string, data any) {
		if s, ok := data.([]MCPServerStatus); ok {
			mu.Lock()
			last = s
			mu.Unlock()
		}
	}, t.TempDir())
	servers := []MCPServer{
		{ID: "a", Name: "Local Fake", Enabled: true, Transport: "stdio", Command: "python3", Args: []string{script, "modern"}},
		{ID: "b", Name: "Remote", Enabled: true, Transport: "http", URL: legacy.URL, DisabledTools: []string{}},
		{ID: "c", Name: "Off", Enabled: false, Transport: "stdio", Command: "python3"},
	}
	m.Sync(servers)
	waitFor := func(cond func([]MCPServerStatus) bool) {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if cond(m.Statuses()) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout; statuses: %+v", m.Statuses())
	}
	waitFor(func(s []MCPServerStatus) bool {
		n := 0
		for _, x := range s {
			if x.State == "connected" {
				n++
			}
		}
		return n == 2
	})
	defs := m.ToolDefs()
	names := []string{}
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if strings.Join(names, ",") != "Local_Fake__add,Local_Fake__echo,Local_Fake__slow,Remote__echo" {
		t.Fatalf("names: %v", names)
	}
	out, _, err := m.Call(context.Background(), "Remote__echo", `{}`)
	if err != nil || out != "legacy ok" {
		t.Fatalf("%q %v", out, err)
	}
	out, _, err = m.Call(context.Background(), "Local_Fake__echo", `{"text":"yo"}`)
	if err != nil || out != "echo: yo" {
		t.Fatalf("%q %v", out, err)
	}
	// disable one tool, then turn a server off
	servers[0].DisabledTools = []string{"slow"}
	m.Sync(servers)
	if len(m.ToolDefs()) != 3 {
		t.Fatalf("disabled tool still offered: %v", m.ToolDefs())
	}
	servers[1].Enabled = false
	m.Sync(servers)
	waitFor(func(s []MCPServerStatus) bool {
		for _, x := range s {
			if x.ID == "b" {
				return x.State == "off"
			}
		}
		return false
	})
	if _, _, err := m.Call(context.Background(), "Remote__echo", `{}`); err == nil {
		t.Fatal("call to disabled server should fail")
	}
	mu.Lock()
	if len(last) == 0 {
		t.Fatal("no status events emitted")
	}
	mu.Unlock()
	m.CloseAll()
}

// ---------- chat loop with tools ----------

type fakeTools struct {
	approve bool
	calls   []string
	always  []string
}

func (f *fakeTools) ToolDefs() []ToolDef {
	return []ToolDef{{Name: "calc__add", Description: "[calc] add", Parameters: json.RawMessage(`{"type":"object","properties":{"a":{"type":"number"}}}`)}}
}
func (f *fakeTools) Describe(n string) (string, string, bool) { return "calc", "add", n == "calc__add" }
func (f *fakeTools) NeedsApproval(string) bool                { return f.approve }
func (f *fakeTools) AlwaysAllow(n string)                     { f.always = append(f.always, n) }
func (f *fakeTools) CallTool(ctx context.Context, n, args string) (string, bool, error) {
	f.calls = append(f.calls, args)
	return "42", false, nil
}

func toolModel(t *testing.T, bodies *[]map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		*bodies = append(*bodies, body)
		msgs := body["messages"].([]any)
		lastMsg := msgs[len(msgs)-1].(map[string]any)
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s); fl.Flush() }
		if lastMsg["role"] != "tool" {
			send(`{"choices":[{"delta":{"reasoning_content":"need a tool"}}]}`)
			send(`{"choices":[{"delta":{"content":"Let me check."}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"calc__add","arguments":""}}]}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"a\":"}}]}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`)
			send(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		} else {
			send(fmt.Sprintf(`{"choices":[{"delta":{"content":"Result is %s"}}]}`, lastMsg["content"]))
			send(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		}
		send("[DONE]")
	}))
}

type evRec struct {
	mu     sync.Mutex
	events []string
	tools  []ToolCall
	text   strings.Builder
	done   chan DoneEvent
	onTool func(ToolEvent)
}

func (r *evRec) emit(name string, data any) {
	r.mu.Lock()
	r.events = append(r.events, name)
	var cb func(ToolEvent)
	switch d := data.(type) {
	case DeltaEvent:
		r.text.WriteString(d.Content)
	case ToolEvent:
		r.tools = append(r.tools, d.Call)
		cb = r.onTool
	}
	r.mu.Unlock()
	if cb != nil {
		go cb(data.(ToolEvent))
	}
	if d, ok := data.(DoneEvent); ok {
		r.done <- d
	}
}

func TestChatToolLoop(t *testing.T) {
	for _, decision := range []string{"none", "allow", "always", "deny"} {
		t.Run(decision, func(t *testing.T) {
			var bodies []map[string]any
			srv := toolModel(t, &bodies)
			defer srv.Close()
			rec := &evRec{done: make(chan DoneEvent, 1)}
			cs := NewChatService(rec.emit)
			ft := &fakeTools{approve: decision != "none"}
			rec.onTool = func(e ToolEvent) {
				if e.Call.Status == "awaiting_approval" {
					if !cs.Resolve("s1", e.Call.ID, decision) {
						t.Error("resolve failed")
					}
				}
			}
			err := cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{Tools: ft}, ChatRequest{StreamID: "s1", Messages: []Message{{Role: "user", Content: "add"}}})
			if err != nil {
				t.Fatal(err)
			}
			d := <-rec.done
			if d.Error != "" {
				t.Fatal(d.Error)
			}
			if len(bodies) != 2 {
				t.Fatalf("expected 2 model requests, got %d", len(bodies))
			}
			if _, ok := bodies[0]["tools"]; !ok {
				t.Fatal("tools not sent")
			}
			second := bodies[1]["messages"].([]any)
			asst := second[len(second)-2].(map[string]any)
			tool := second[len(second)-1].(map[string]any)
			tc := asst["tool_calls"].([]any)[0].(map[string]any)
			if tc["id"] != "call_1" || tc["function"].(map[string]any)["arguments"] != `{"a":1}` || asst["reasoning_content"] != "need a tool" || asst["content"] != "Let me check." {
				t.Fatalf("assistant replay: %v", asst)
			}
			if tool["tool_call_id"] != "call_1" {
				t.Fatalf("tool msg: %v", tool)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			final := rec.tools[len(rec.tools)-1]
			switch decision {
			case "deny":
				if final.Status != "denied" || len(ft.calls) != 0 || !strings.Contains(rec.text.String(), "declined") {
					t.Fatalf("deny: %+v calls=%v text=%q", final, ft.calls, rec.text.String())
				}
			default:
				if final.Status != "done" || final.Result != "42" || final.Server != "calc" || ft.calls[0] != `{"a":1}` || !strings.HasSuffix(rec.text.String(), "Result is 42") {
					t.Fatalf("%s: %+v calls=%v text=%q", decision, final, ft.calls, rec.text.String())
				}
			}
			if decision == "always" && len(ft.always) != 1 {
				t.Fatal("always-allow not recorded")
			}
			seg := 0
			for _, e := range rec.events {
				if e == "chat:segment" {
					seg++
				}
			}
			if seg != 1 {
				t.Fatalf("segments=%d events=%v", seg, rec.events)
			}
		})
	}
}

func TestChatStopDuringApproval(t *testing.T) {
	var bodies []map[string]any
	srv := toolModel(t, &bodies)
	defer srv.Close()
	rec := &evRec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(rec.emit)
	rec.onTool = func(e ToolEvent) {
		if e.Call.Status == "awaiting_approval" {
			cs.Stop("s9")
		}
	}
	cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{Tools: &fakeTools{approve: true}}, ChatRequest{StreamID: "s9", Messages: []Message{{Role: "user", Content: "x"}}})
	select {
	case d := <-rec.done:
		if !d.Stopped {
			t.Fatalf("%+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stuck waiting for approval after stop")
	}
}

func TestBuildMessagesWithSegments(t *testing.T) {
	msgs := buildMessages("", []Message{
		{Role: "user", Content: "q"},
		{Role: "assistant", Content: "Checking.Answer", Segments: []Segment{
			{Content: "Checking.", Reasoning: "r", ToolCalls: []ToolCall{{ID: "c1", Name: "t__x", Arguments: "{}", Result: "res", Status: "done"}, {ID: "c2", Name: "t__y", Arguments: "{}", Status: "denied"}}},
			{Content: "Answer"},
		}},
		{Role: "user", Content: "next"},
	})
	b, _ := json.Marshal(msgs)
	s := string(b)
	for _, want := range []string{`"content":"res","tool_call_id":"c1"`, `"tool_call_id":"c2"`, `declined`, `"content":"Answer"`, `"reasoning_content":"r"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if len(msgs) != 6 {
		t.Fatalf("expected 6 messages, got %d: %s", len(msgs), s)
	}
}
