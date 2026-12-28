package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// MCPManager keeps one connection per enabled MCP server and exposes their
// tools to the chat loop.
type MCPManager struct {
	emit   Emitter
	logDir string

	mu      sync.Mutex
	servers map[string]MCPServer
	clients map[string]*mcpClient
	status  map[string]*MCPServerStatus
	gen     map[string]int // bumps on every (re)connect so stale dials are dropped
	exposed map[string]exposedTool
}

type exposedTool struct {
	ServerID   string
	ServerName string
	Tool       mcpTool
}

func NewMCPManager(emit Emitter, logDir string) *MCPManager {
	_ = os.MkdirAll(logDir, 0o755)
	return &MCPManager{
		emit:    emit,
		logDir:  logDir,
		servers: map[string]MCPServer{},
		clients: map[string]*mcpClient{},
		status:  map[string]*MCPServerStatus{},
		gen:     map[string]int{},
		exposed: map[string]exposedTool{},
	}
}

func (m *MCPManager) logPath(id string) string { return filepath.Join(m.logDir, id+".log") }

// connKey covers the fields that need a reconnect when they change.
func connKey(s MCPServer) string {
	b, _ := json.Marshal([]any{s.Transport, s.Command, s.Args, s.Env, s.Cwd, s.URL, s.Headers})
	return string(b)
}

// Sync applies the saved server list: connects new or changed servers and
// disconnects removed or disabled ones.
func (m *MCPManager) Sync(list []MCPServer) {
	m.mu.Lock()
	want := map[string]MCPServer{}
	for _, s := range list {
		want[s.ID] = s
	}
	var toClose []*mcpClient
	var toDial []MCPServer
	for id, old := range m.servers {
		nw, ok := want[id]
		if !ok || !nw.Enabled || connKey(nw) != connKey(old) || !old.Enabled {
			if c := m.clients[id]; c != nil {
				toClose = append(toClose, c)
			}
			delete(m.clients, id)
			m.gen[id]++
			if !ok {
				delete(m.status, id)
			}
		}
	}
	for id, s := range want {
		old, had := m.servers[id]
		if !s.Enabled {
			m.status[id] = &MCPServerStatus{ID: id, State: "off"}
			continue
		}
		if !had || !old.Enabled || connKey(old) != connKey(s) || m.status[id] == nil {
			toDial = append(toDial, s)
		}
	}
	m.servers = want
	m.rebuildExposedLocked()
	m.mu.Unlock()

	for _, c := range toClose {
		go c.c.close()
	}
	for _, s := range toDial {
		m.dial(s)
	}
	m.emitStatus()
}

func (m *MCPManager) Reconnect(id string) error {
	m.mu.Lock()
	s, ok := m.servers[id]
	c := m.clients[id]
	delete(m.clients, id)
	m.gen[id]++
	m.mu.Unlock()
	if !ok {
		return errors.New("unknown server")
	}
	if c != nil {
		go c.c.close()
	}
	if !s.Enabled {
		return errors.New("this server is turned off")
	}
	m.dial(s)
	return nil
}

func (m *MCPManager) dial(s MCPServer) {
	m.mu.Lock()
	m.gen[s.ID]++
	g := m.gen[s.ID]
	m.status[s.ID] = &MCPServerStatus{ID: s.ID, State: "connecting", Message: "Connecting…"}
	m.mu.Unlock()
	m.emitStatus()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cl, err := dialMCP(ctx, s, m.logPath(s.ID))
		m.mu.Lock()
		if m.gen[s.ID] != g {
			m.mu.Unlock()
			if cl != nil {
				cl.c.close()
			}
			return
		}
		st := &MCPServerStatus{ID: s.ID}
		if err != nil {
			st.State = "error"
			st.Message = err.Error()
		} else {
			m.clients[s.ID] = cl
			st.State = "connected"
			st.Protocol = "2025-11-25 or older"
			if cl.modern {
				st.Protocol = mcpModernVersion
			}
			st.Message = fmt.Sprintf("%d tools", len(cl.tools))
			if len(cl.skipped) > 0 {
				st.Message += fmt.Sprintf(" (%d skipped: %s)", len(cl.skipped), strings.Join(cl.skipped, "; "))
			}
			// watch stdio processes for exits
			if sc, ok := cl.c.(*stdioConn); ok {
				go func() {
					<-sc.done
					m.mu.Lock()
					if m.gen[s.ID] == g && m.clients[s.ID] == cl {
						delete(m.clients, s.ID)
						m.status[s.ID] = &MCPServerStatus{ID: s.ID, State: "error", Message: sc.exitError().Error()}
						m.rebuildExposedLocked()
						m.mu.Unlock()
						m.emitStatus()
						return
					}
					m.mu.Unlock()
				}()
			}
		}
		m.status[s.ID] = st
		m.rebuildExposedLocked()
		m.mu.Unlock()
		m.emitStatus()
	}()
}

var nameRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func sanitizeName(s string, max int) string {
	s = strings.Trim(nameRe.ReplaceAllString(s, "_"), "_")
	if len(s) > max {
		s = s[:max]
	}
	if s == "" {
		s = "x"
	}
	return s
}

// rebuildExposedLocked gives every tool a unique, model-safe name such as
// "github__create_issue". Callers hold m.mu.
func (m *MCPManager) rebuildExposedLocked() {
	m.exposed = map[string]exposedTool{}
	ids := make([]string, 0, len(m.clients))
	for id := range m.clients {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cl := m.clients[id]
		srv := m.servers[id]
		prefix := sanitizeName(srv.Name, 24)
		for _, t := range cl.tools {
			if contains(srv.DisabledTools, t.Name) {
				continue
			}
			base := prefix + "__" + sanitizeName(t.Name, 64-len(prefix)-2)
			name := base
			for i := 2; ; i++ {
				if _, taken := m.exposed[name]; !taken {
					break
				}
				suffix := fmt.Sprintf("_%d", i)
				if len(base)+len(suffix) > 64 {
					name = base[:64-len(suffix)] + suffix
				} else {
					name = base + suffix
				}
			}
			m.exposed[name] = exposedTool{ServerID: id, ServerName: srv.Name, Tool: t}
		}
	}
	// keep status tool lists in sync
	for id, st := range m.status {
		if st.State != "connected" {
			st.Tools = nil
			continue
		}
		st.Tools = nil
		if cl := m.clients[id]; cl != nil {
			for _, t := range cl.tools {
				st.Tools = append(st.Tools, MCPToolInfo{Name: t.Name, Description: t.Description, Disabled: contains(m.servers[id].DisabledTools, t.Name)})
			}
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (m *MCPManager) Statuses() []MCPServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []MCPServerStatus{}
	for _, st := range m.status {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *MCPManager) emitStatus() { m.emit("mcp:status", m.Statuses()) }

// ToolDefs lists the tools to offer the model.
func (m *MCPManager) ToolDefs() []ToolDef {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.exposed))
	for n := range m.exposed {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]ToolDef, 0, len(names))
	for _, n := range names {
		e := m.exposed[n]
		params := e.Tool.InputSchema
		if len(params) == 0 || string(params) == "null" {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		desc := e.Tool.Description
		if e.Tool.Title != "" && !strings.Contains(desc, e.Tool.Title) {
			desc = e.Tool.Title + ". " + desc
		}
		out = append(out, ToolDef{Name: n, Description: fmt.Sprintf("[%s] %s", e.ServerName, desc), Parameters: params})
	}
	return out
}

func (m *MCPManager) Lookup(exposed string) (exposedTool, MCPServer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.exposed[exposed]
	if !ok {
		return exposedTool{}, MCPServer{}, false
	}
	return e, m.servers[e.ServerID], true
}

func (m *MCPManager) Call(ctx context.Context, exposed, args string) (string, bool, error) {
	m.mu.Lock()
	e, ok := m.exposed[exposed]
	var cl *mcpClient
	if ok {
		cl = m.clients[e.ServerID]
	}
	m.mu.Unlock()
	if !ok || cl == nil {
		return "", true, fmt.Errorf("the tool %q isn't available (its server may have disconnected)", exposed)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return cl.callTool(cctx, e.Tool.Name, args)
}

func (m *MCPManager) Log(id string) string {
	b, err := os.ReadFile(m.logPath(id))
	if err != nil {
		return ""
	}
	if len(b) > 64*1024 {
		b = b[len(b)-64*1024:]
	}
	return string(b)
}

func (m *MCPManager) CloseAll() {
	m.mu.Lock()
	cls := make([]*mcpClient, 0, len(m.clients))
	for id, c := range m.clients {
		cls = append(cls, c)
		m.gen[id]++
	}
	m.clients = map[string]*mcpClient{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range cls {
		wg.Add(1)
		go func(c *mcpClient) { defer wg.Done(); c.c.close() }(c)
	}
	wg.Wait()
}

// ParseMCPConfig reads the "mcpServers" JSON used by Claude Desktop, Cursor
// and others, or a bare map of servers.
func ParseMCPConfig(text string) ([]MCPServer, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &root); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if inner, ok := root["mcpServers"]; ok {
		root = nil
		if err := json.Unmarshal(inner, &root); err != nil {
			return nil, fmt.Errorf("mcpServers is not an object: %w", err)
		}
	} else if inner, ok := root["servers"]; ok { // VS Code style
		root = nil
		if err := json.Unmarshal(inner, &root); err != nil {
			return nil, fmt.Errorf("servers is not an object: %w", err)
		}
	}
	names := make([]string, 0, len(root))
	for n := range root {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []MCPServer
	for _, name := range names {
		var c struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Cwd     string            `json:"cwd"`
			URL     string            `json:"url"`
			Type    string            `json:"type"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(root[name], &c); err != nil {
			return nil, fmt.Errorf("server %q: %w", name, err)
		}
		s := MCPServer{ID: sanitizeName(strings.ToLower(name), 40) + "-" + newID()[14:], Name: name, Enabled: true, Command: c.Command, Args: c.Args, Env: c.Env, Cwd: c.Cwd, URL: c.URL, Headers: c.Headers}
		switch {
		case c.URL != "":
			s.Transport = "http"
		case c.Command != "":
			s.Transport = "stdio"
		default:
			return nil, fmt.Errorf("server %q has neither a command nor a url", name)
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("no servers found in that JSON")
	}
	return out, nil
}

// LoginShellPath returns the PATH a Terminal session would have. Apps opened
// from Finder get a minimal PATH, so commands like npx or uvx would not be
// found without this.
func LoginShellPath() string {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, sh, "-ilc", `printf '__DS4PATH__%s__DS4PATH__' "$PATH"`).Output()
	p := ""
	if err == nil {
		s := string(out)
		if i := strings.Index(s, "__DS4PATH__"); i >= 0 {
			rest := s[i+len("__DS4PATH__"):]
			if j := strings.Index(rest, "__DS4PATH__"); j >= 0 {
				p = rest[:j]
			}
		}
	}
	parts := strings.Split(p, ":")
	if p == "" {
		parts = strings.Split(os.Getenv("PATH"), ":")
	}
	home, _ := os.UserHomeDir()
	for _, extra := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local/bin"), "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		if !contains(parts, extra) {
			parts = append(parts, extra)
		}
	}
	return strings.Join(parts, ":")
}
