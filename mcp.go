package main

// A small MCP client. It speaks the current stateless protocol (2026-07-28)
// and falls back to the older initialize-based protocol (2025-11-25 and
// earlier) for servers that have not moved yet. Transports: stdio and
// Streamable HTTP. Only tools are used.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	mcpModernVersion = "2026-07-28"
	mcpLegacyVersion = "2025-11-25"
	mcpClientName    = "owlbright"
	mcpClientVersion = "0.2.0"
	maxToolResult    = 100_000 // characters of tool output sent back to the model
)

var legacyVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// ---------- JSON-RPC ----------

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

// Error codes the 2026-07-28 spec reserves for itself. Seeing one of these
// means the server speaks the modern protocol.
func isModernError(code int) bool {
	return code == -32020 || code == -32021 || code == -32022
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func modernMeta() map[string]any {
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcpModernVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": mcpClientName, "version": mcpClientVersion},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
}

func withMeta(params map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range params {
		out[k] = v
	}
	out["_meta"] = modernMeta()
	return out
}

// conn is one transport to one server.
type conn interface {
	call(ctx context.Context, method string, params map[string]any, extra http.Header) (json.RawMessage, error)
	notify(method string, params map[string]any) error
	close()
}

// ---------- stdio ----------

type stdioConn struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	wmu     sync.Mutex
	pmu     sync.Mutex
	pending map[int64]chan rpcMessage
	nextID  atomic.Int64
	done    chan struct{}
	exitErr error
	logPath string
}

func startStdio(srv MCPServer, logPath string) (*stdioConn, error) {
	if strings.TrimSpace(srv.Command) == "" {
		return nil, errors.New("no command set")
	}
	path, err := resolveCommand(srv.Command)
	if err != nil {
		return nil, notFoundError(strings.TrimSpace(srv.Command))
	}
	cmd := exec.Command(path, srv.Args...)
	cmd.Env = append(os.Environ(), "PATH="+pathWithExtras())
	for k, v := range srv.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if srv.Cwd != "" {
		cmd.Dir = expandHome(srv.Cwd)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	logf, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(logf, "$ %s %s\n", srv.Command, strings.Join(srv.Args, " "))
	cmd.Stderr = logf
	if err := cmd.Start(); err != nil {
		logf.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, notFoundError(srv.Command)
		}
		return nil, err
	}
	s := &stdioConn{cmd: cmd, stdin: stdin, pending: map[int64]chan rpcMessage{}, done: make(chan struct{}), logPath: logPath}
	go s.readLoop(stdout)
	go func() {
		err := cmd.Wait()
		logf.Close()
		s.pmu.Lock()
		s.exitErr = err
		for id, ch := range s.pending {
			close(ch)
			delete(s.pending, id)
		}
		s.pmu.Unlock()
		close(s.done)
	}()
	return s, nil
}

func (s *stdioConn) write(msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.stdin.Write(append(b, '\n'))
	return err
}

func (s *stdioConn) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 256*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var m rpcMessage
			if json.Unmarshal(line, &m) == nil {
				s.handle(m)
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *stdioConn) handle(m rpcMessage) {
	if m.Method != "" {
		if len(m.ID) == 0 || string(m.ID) == "null" {
			return // notification from the server; nothing to do
		}
		// A request from an older server (ping, sampling, roots...).
		if m.Method == "ping" {
			_ = s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
			return
		}
		_ = s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "Method not supported by Owlbright"}})
		return
	}
	id, err := strconv.ParseInt(strings.Trim(string(m.ID), `"`), 10, 64)
	if err != nil {
		return
	}
	s.pmu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.pmu.Unlock()
	if ch != nil {
		ch <- m
	}
}

func (s *stdioConn) call(ctx context.Context, method string, params map[string]any, _ http.Header) (json.RawMessage, error) {
	id := s.nextID.Add(1)
	ch := make(chan rpcMessage, 1)
	s.pmu.Lock()
	select {
	case <-s.done:
		s.pmu.Unlock()
		return nil, s.exitError()
	default:
	}
	s.pending[id] = ch
	s.pmu.Unlock()
	if err := s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		s.pmu.Lock()
		delete(s.pending, id)
		s.pmu.Unlock()
		return nil, s.exitError()
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, s.exitError()
		}
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-ctx.Done():
		s.pmu.Lock()
		delete(s.pending, id)
		s.pmu.Unlock()
		_ = s.notify("notifications/cancelled", map[string]any{"requestId": id, "reason": "cancelled by user"})
		return nil, ctx.Err()
	}
}

func (s *stdioConn) notify(method string, params map[string]any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return s.write(msg)
}

func (s *stdioConn) exitError() error {
	msg := "the server process exited"
	s.pmu.Lock()
	if s.exitErr != nil {
		msg += ": " + s.exitErr.Error()
	}
	s.pmu.Unlock()
	if tail := lastLines(s.logPath, 3); tail != "" {
		msg += ". Log: " + tail
	}
	return errors.New(msg)
}

func (s *stdioConn) close() {
	_ = s.stdin.Close()
	select {
	case <-s.done:
		return
	case <-time.After(2 * time.Second):
	}
	if s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	}
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
}

// ---------- Streamable HTTP ----------

type httpConn struct {
	url     string
	headers map[string]string
	client  *http.Client
	nextID  atomic.Int64

	modern        bool
	legacyVersion string
	mu            sync.Mutex
	sessionID     string
}

// httpStatusError carries a non-2xx response so connect() can tell a modern
// server's error from a legacy one.
type httpStatusError struct {
	Status int
	RPC    *rpcError
	Body   string
}

func (e *httpStatusError) Error() string {
	if e.RPC != nil {
		return fmt.Sprintf("HTTP %d: %s", e.Status, e.RPC.Error())
	}
	b := strings.TrimSpace(e.Body)
	if len(b) > 200 {
		b = b[:200] + "…"
	}
	return fmt.Sprintf("HTTP %d %s", e.Status, b)
}

func (h *httpConn) post(ctx context.Context, msg map[string]any, method string, extra http.Header) (*rpcMessage, error) {
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", h.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}
	for k, vs := range extra {
		for _, v := range vs {
			req.Header.Set(k, v)
		}
	}
	if h.modern {
		req.Header.Set("MCP-Protocol-Version", mcpModernVersion)
		req.Header.Set("Mcp-Method", method)
	} else {
		h.mu.Lock()
		if h.sessionID != "" {
			req.Header.Set("Mcp-Session-Id", h.sessionID)
		}
		if h.legacyVersion != "" && method != "initialize" {
			req.Header.Set("MCP-Protocol-Version", h.legacyVersion)
		}
		h.mu.Unlock()
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" && !h.modern {
		h.mu.Lock()
		h.sessionID = sid
		h.mu.Unlock()
	}
	if resp.StatusCode == http.StatusAccepted {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		se := &httpStatusError{Status: resp.StatusCode, Body: string(raw)}
		var m rpcMessage
		if json.Unmarshal(raw, &m) == nil && m.Error != nil {
			se.RPC = m.Error
		}
		return nil, se
	}
	wantID := fmt.Sprint(msg["id"])
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		var found *rpcMessage
		err := parseSSEData(resp.Body, func(data string) bool {
			var m rpcMessage
			if json.Unmarshal([]byte(data), &m) != nil {
				return false
			}
			if m.Method == "" && strings.Trim(string(m.ID), `"`) == wantID {
				found = &m
				return true
			}
			return false
		})
		if found != nil {
			return found, nil
		}
		if err == nil {
			err = errors.New("the server closed the stream without a response")
		}
		return nil, err
	}
	var m rpcMessage
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("bad response from server: %w", err)
	}
	return &m, nil
}

// parseSSEData calls fn for each event's data until fn returns true.
func parseSSEData(r io.Reader, fn func(string) bool) error {
	br := bufio.NewReaderSize(r, 256*1024)
	var data strings.Builder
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
			if data.Len() > 0 {
				d := data.String()
				data.Reset()
				if fn(d) {
					return nil
				}
			}
		}
		if err != nil {
			if data.Len() > 0 && fn(data.String()) {
				return nil
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func (h *httpConn) call(ctx context.Context, method string, params map[string]any, extra http.Header) (json.RawMessage, error) {
	id := h.nextID.Add(1)
	m, err := h.post(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}, method, extra)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("the server accepted the request but sent no response")
	}
	if m.Error != nil {
		return nil, m.Error
	}
	return m.Result, nil
}

func (h *httpConn) notify(method string, params map[string]any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := h.post(ctx, msg, method, nil)
	return err
}

func (h *httpConn) close() {
	h.mu.Lock()
	sid := h.sessionID
	h.mu.Unlock()
	if !h.modern && sid != "" {
		// Older servers end sessions with DELETE.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "DELETE", h.url, nil)
		req.Header.Set("Mcp-Session-Id", sid)
		for k, v := range h.headers {
			req.Header.Set(k, v)
		}
		if resp, err := h.client.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

// ---------- header encoding (2026-07-28 Streamable HTTP) ----------

func encodeHeaderValue(v string) string {
	safe := v == strings.TrimSpace(v)
	for _, r := range v {
		if !(r == '\t' || (r >= 0x20 && r <= 0x7e)) {
			safe = false
			break
		}
	}
	if strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?=") {
		safe = false
	}
	if safe {
		return v
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
}

var tokenRe = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

type headerParam struct {
	path   []string
	header string
}

func countKey(v any, key string) int {
	n := 0
	switch t := v.(type) {
	case map[string]any:
		for k, c := range t {
			if k == key {
				n++
			}
			n += countKey(c, key)
		}
	case []any:
		for _, c := range t {
			n += countKey(c, key)
		}
	}
	return n
}

// headerParams finds x-mcp-header annotations in a tool's input schema. It
// returns an error when an annotation breaks the spec's rules; such tools
// must be left out on HTTP.
func headerParams(schema json.RawMessage) ([]headerParam, error) {
	if len(schema) == 0 {
		return nil, nil
	}
	var root map[string]any
	if err := json.Unmarshal(schema, &root); err != nil {
		return nil, nil
	}
	total := countKey(root, "x-mcp-header")
	if total == 0 {
		return nil, nil
	}
	var out []headerParam
	seen := map[string]bool{}
	var walk func(node map[string]any, path []string) error
	walk = func(node map[string]any, path []string) error {
		props, _ := node["properties"].(map[string]any)
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pm, ok := props[k].(map[string]any)
			if !ok {
				continue
			}
			p := append(append([]string{}, path...), k)
			if h, ok := pm["x-mcp-header"]; ok {
				name, _ := h.(string)
				if name == "" || !tokenRe.MatchString(name) {
					return fmt.Errorf("invalid x-mcp-header %q", name)
				}
				if seen[strings.ToLower(name)] {
					return fmt.Errorf("duplicate x-mcp-header %q", name)
				}
				typ, _ := pm["type"].(string)
				if typ != "string" && typ != "integer" && typ != "boolean" {
					return fmt.Errorf("x-mcp-header %q is on a %q parameter", name, typ)
				}
				seen[strings.ToLower(name)] = true
				out = append(out, headerParam{path: p, header: name})
			}
			if err := walk(pm, p); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root, nil); err != nil {
		return nil, err
	}
	if len(out) != total {
		return nil, errors.New("x-mcp-header used outside plain properties")
	}
	return out, nil
}

func headerValues(params []headerParam, args map[string]any) http.Header {
	h := http.Header{}
	for _, p := range params {
		var cur any = args
		for _, k := range p.path {
			m, ok := cur.(map[string]any)
			if !ok {
				cur = nil
				break
			}
			cur = m[k]
		}
		var s string
		switch v := cur.(type) {
		case nil:
			continue
		case string:
			s = v
		case bool:
			s = strconv.FormatBool(v)
		case json.Number:
			s = v.String()
		case float64:
			s = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			continue
		}
		h.Set("Mcp-Param-"+p.header, encodeHeaderValue(s))
	}
	return h
}

// ---------- client ----------

type mcpTool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type mcpClient struct {
	srv     MCPServer
	c       conn
	modern  bool
	tools   []mcpTool
	headers map[string][]headerParam // tool name -> mirrored params (HTTP only)
	skipped []string
}

func dialMCP(ctx context.Context, srv MCPServer, logPath string) (*mcpClient, error) {
	cl := &mcpClient{srv: srv, headers: map[string][]headerParam{}}
	switch srv.Transport {
	case "http":
		if strings.TrimSpace(srv.URL) == "" {
			return nil, errors.New("no URL set")
		}
		h := &httpConn{url: strings.TrimSpace(srv.URL), headers: srv.Headers, client: &http.Client{}, modern: true}
		cl.c = h
		_, err := h.call(ctx, "server/discover", withMeta(nil), nil)
		var se *httpStatusError
		var re *rpcError
		switch {
		case err == nil:
			cl.modern = true
		case errors.As(err, &se) && (se.Status == 401 || se.Status == 403) && (se.RPC == nil || !isModernError(se.RPC.Code)):
			return nil, fmt.Errorf("the server needs sign-in (HTTP %d). Add an Authorization header for it in Settings", se.Status)
		case errors.As(err, &se) && se.RPC != nil && isModernError(se.RPC.Code):
			v, ok := pickLegacy(se.RPC)
			if !ok {
				return nil, fmt.Errorf("server rejected the request: %s", se.RPC.Message)
			}
			h.modern = false
			if err := legacyInit(ctx, h, v); err != nil {
				return nil, err
			}
		case errors.As(err, &re) && isModernError(re.Code):
			v, ok := pickLegacy(re)
			if !ok {
				return nil, fmt.Errorf("server rejected the request: %s", re.Message)
			}
			h.modern = false
			if err := legacyInit(ctx, h, v); err != nil {
				return nil, err
			}
		case errors.As(err, &se) || errors.As(err, &re):
			// Not a modern error: an older server. Use the initialize handshake.
			h.modern = false
			if err := legacyInit(ctx, h, mcpLegacyVersion); err != nil {
				return nil, fmt.Errorf("couldn't connect (tried both protocol versions): %w", err)
			}
		default:
			return nil, fmt.Errorf("can't reach %s: %w", srv.URL, err)
		}
	default:
		s, err := startStdio(srv, logPath)
		if err != nil {
			return nil, err
		}
		cl.c = s
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err = s.call(pctx, "server/discover", withMeta(nil), nil)
		cancel()
		var re *rpcError
		switch {
		case err == nil:
			cl.modern = true
		case errors.As(err, &re) && isModernError(re.Code):
			v, ok := pickLegacy(re)
			if !ok {
				s.close()
				return nil, fmt.Errorf("server rejected the request: %s", re.Message)
			}
			if err := legacyInit(ctx, s, v); err != nil {
				s.close()
				return nil, err
			}
		default:
			select {
			case <-s.done:
				return nil, s.exitError()
			default:
			}
			if err := legacyInit(ctx, s, mcpLegacyVersion); err != nil {
				s.close()
				return nil, err
			}
		}
	}
	if err := cl.loadTools(ctx); err != nil {
		cl.c.close()
		return nil, fmt.Errorf("couldn't list tools: %w", err)
	}
	return cl, nil
}

// pickLegacy reads an UnsupportedProtocolVersionError and returns the newest
// older version the server supports.
func pickLegacy(e *rpcError) (string, bool) {
	if e.Code != -32022 {
		return "", false
	}
	var d struct {
		Supported []string `json:"supported"`
	}
	_ = json.Unmarshal(e.Data, &d)
	for _, lv := range legacyVersions {
		for _, s := range d.Supported {
			if s == lv {
				return lv, true
			}
		}
	}
	return "", false
}

func legacyInit(ctx context.Context, c conn, version string) error {
	// A local server can take a while on its first run: uvx and npx download
	// packages before the server answers. Remote servers get 30 seconds.
	timeout := 30 * time.Second
	if _, ok := c.(*stdioConn); ok {
		timeout = 3 * time.Minute
	}
	ictx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := c.call(ictx, "initialize", map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": mcpClientName, "version": mcpClientVersion},
	}, nil)
	if err != nil {
		return fmt.Errorf("initialize failed: %w", err)
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(res, &r)
	if h, ok := c.(*httpConn); ok {
		h.mu.Lock()
		h.legacyVersion = r.ProtocolVersion
		if h.legacyVersion == "" {
			h.legacyVersion = version
		}
		h.mu.Unlock()
	}
	return c.notify("notifications/initialized", nil)
}

func (cl *mcpClient) request(ctx context.Context, method string, params map[string]any, extra http.Header) (json.RawMessage, error) {
	if cl.modern {
		params = withMeta(params)
	} else if params == nil {
		params = map[string]any{}
	}
	return cl.c.call(ctx, method, params, extra)
}

func (cl *mcpClient) loadTools(ctx context.Context) error {
	var all []mcpTool
	cursor := ""
	for page := 0; page < 50; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := cl.request(lctx, "tools/list", params, nil)
		cancel()
		if err != nil {
			return err
		}
		var r struct {
			Tools      []mcpTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		all = append(all, r.Tools...)
		if r.NextCursor == "" {
			break
		}
		cursor = r.NextCursor
	}
	_, isHTTP := cl.c.(*httpConn)
	cl.tools = nil
	cl.skipped = nil
	for _, t := range all {
		if t.Name == "" {
			continue
		}
		if isHTTP && cl.modern {
			hp, err := headerParams(t.InputSchema)
			if err != nil {
				cl.skipped = append(cl.skipped, t.Name+": "+err.Error())
				continue
			}
			cl.headers[t.Name] = hp
		}
		cl.tools = append(cl.tools, t)
	}
	return nil
}

// callTool runs a tool and turns the result into text for the model.
func (cl *mcpClient) callTool(ctx context.Context, name string, argsJSON string) (string, bool, error) {
	args := map[string]any{}
	if strings.TrimSpace(argsJSON) != "" {
		dec := json.NewDecoder(strings.NewReader(argsJSON))
		dec.UseNumber()
		if err := dec.Decode(&args); err != nil {
			return "", true, fmt.Errorf("the model sent arguments that aren't valid JSON: %v", err)
		}
	}
	var extra http.Header
	if cl.modern {
		extra = headerValues(cl.headers[name], args)
		extra.Set("Mcp-Name", encodeHeaderValue(name))
	}
	raw, err := cl.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, extra)
	if err != nil {
		var re *rpcError
		var se *httpStatusError
		if (errors.As(err, &re) && re.Code == -32021) || (errors.As(err, &se) && se.RPC != nil && se.RPC.Code == -32021) {
			return "", true, errors.New("this tool needs to ask you for input (a form, confirmation or sign-in), which Owlbright doesn't support yet")
		}
		return "", true, err
	}
	return toolResultText(raw)
}

func toolResultText(raw json.RawMessage) (string, bool, error) {
	var r struct {
		ResultType string `json:"resultType"`
		Content    []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MimeType string `json:"mimeType"`
			URI      string `json:"uri"`
			Name     string `json:"name"`
			Resource *struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", true, fmt.Errorf("couldn't read tool result: %w", err)
	}
	if r.ResultType == "input_required" {
		return "", true, errors.New("this tool asked for extra input (such as a confirmation or sign-in), which Owlbright doesn't support yet")
	}
	var parts []string
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			parts = append(parts, c.Text)
		case "image", "audio":
			parts = append(parts, fmt.Sprintf("[%s (%s) returned; not shown to the model]", c.Type, c.MimeType))
		case "resource":
			if c.Resource != nil {
				if c.Resource.Text != "" {
					parts = append(parts, c.Resource.Text)
				} else {
					parts = append(parts, "[resource "+c.Resource.URI+"]")
				}
			}
		case "resource_link":
			parts = append(parts, fmt.Sprintf("[link %s %s]", c.Name, c.URI))
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" && len(r.StructuredContent) > 0 && string(r.StructuredContent) != "null" {
		text = string(r.StructuredContent)
	}
	if text == "" {
		text = "(the tool returned no content)"
	}
	if len(text) > maxToolResult {
		text = text[:maxToolResult] + fmt.Sprintf("\n[truncated: %d more characters]", len(text)-maxToolResult)
	}
	return text, r.IsError, nil
}
