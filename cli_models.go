package main

// Models through the user's own command line tools, signed in with their own
// plan instead of an API key:
//
//   - kind "claude-code": the Claude Code CLI (`claude`), signed in with a
//     Claude plan.
//   - kind "codex": OpenAI's Codex CLI (`codex`), signed in with ChatGPT.
//
// Owlbright only uses them as a model: every built-in tool, MCP server,
// plugin, hook and project file of the CLI is turned off, each call runs in
// an empty temporary folder, and nothing is saved as a session. Tool calls
// (for Pilot and chat tools) are done by asking for one JSON object, since
// the CLIs don't take tool definitions from outside.
//
// claude flags (from `claude --help`, Claude Code 2.1.358):
//
//	-p --input-format stream-json --output-format stream-json --verbose
//	--include-partial-messages   text arrives as stream_event deltas
//	--tools ""                   no built-in tools
//	--strict-mcp-config --mcp-config '{"mcpServers":{}}'   no MCP servers
//	--safe-mode                  no CLAUDE.md, skills, plugins, hooks; sign-in works normally
//	--no-chrome --disable-slash-commands --no-session-persistence
//	--system-prompt <text> --model <alias or id> [--effort low]
//
// codex flags (OpenAI's Codex docs, "Non-interactive mode" and "Command line
// options", learn.chatgpt.com/docs/non-interactive-mode and
// developers.openai.com/codex/cli/reference):
//
//	codex exec --json              JSON Lines events (item.completed with an
//	                               agent_message item, turn.completed, turn.failed, error)
//	--ephemeral                    don't save session files
//	--skip-git-repo-check          run outside a git repository (an empty temp folder)
//	--sandbox read-only            the default for exec, set explicitly
//	-m <model>, -i <image file>    model and attached images
//
// Codex has no documented switch to turn its shell tool off or replace its
// instructions, so the instructions go at the top of the prompt, it runs in
// an empty folder with a read-only sandbox, and any command it runs is
// ignored.

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	kindClaudeCode = "claude-code"
	kindCodex      = "codex"
)

// isCLIModel is true for endpoints served by a command line tool.
func isCLIModel(ep Endpoint) bool { return ep.Kind == kindClaudeCode || ep.Kind == kindCodex }

func cliBinaryName(kind string) string {
	if kind == kindCodex {
		return "codex"
	}
	return "claude"
}

// cliModels is the model menu. Claude Code takes aliases for the newest
// models; Codex picks its own default unless told otherwise.
func cliModels(ep Endpoint) []string {
	if ep.Kind == kindCodex {
		return []string{"default"}
	}
	return []string{"haiku", "sonnet", "opus"}
}

// cliSearchDirs are places the CLIs are installed that a Mac app's minimal
// PATH (/usr/bin:/bin:/usr/sbin:/sbin) doesn't include.
func cliSearchDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{
		filepath.Join(home, ".local/bin"),
		filepath.Join(home, ".claude/local"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
		filepath.Join(home, ".npm-global/bin"),
		filepath.Join(home, ".bun/bin"),
		filepath.Join(home, ".volta/bin"),
		filepath.Join(home, "Library/pnpm"),
		// The ChatGPT app ships the Codex CLI inside its bundle.
		"/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin",
	}
	if m, _ := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin")); len(m) > 0 {
		dirs = append(dirs, m...)
	}
	return dirs
}

// cliLookPath is swapped in tests.
var cliLookPath = func(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range cliSearchDirs() {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// cliEnv is the environment for a CLI: the app's own, without variables that
// would switch it from the user's plan to an API key or make it think it runs
// inside another session, and with the usual tool folders on PATH (Codex is
// a Node script and needs `node`).
func cliEnv(bin string) []string {
	var env []string
	path := ""
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case k == "PATH":
			path = v
			continue
		case k == "CLAUDECODE", strings.HasPrefix(k, "CLAUDE_CODE_"),
			k == "ANTHROPIC_API_KEY", k == "ANTHROPIC_AUTH_TOKEN",
			k == "CODEX_API_KEY", k == "OPENAI_API_KEY":
			continue
		}
		env = append(env, kv)
	}
	dirs := []string{filepath.Dir(bin)}
	dirs = append(dirs, cliSearchDirs()...)
	if path != "" {
		dirs = append(dirs, path)
	}
	return append(env, "PATH="+strings.Join(dirs, ":"))
}

// ---- status for Settings ----

// CLIStatus says whether a CLI is installed and signed in. It never holds a
// token or the account's email.
type CLIStatus struct {
	Kind      string `json:"kind"`
	Installed bool   `json:"installed"`
	Path      string `json:"path"`
	SignedIn  bool   `json:"signedIn"`
	Checked   bool   `json:"checked"` // false when the sign-in state couldn't be read
	Detail    string `json:"detail"`
	Install   string `json:"install"` // command to run in Terminal
	SignIn    string `json:"signIn"`
}

// CLIModelStatus reports whether the Claude Code or Codex CLI is ready.
func (a *App) CLIModelStatus(kind string) CLIStatus {
	return cliStatus(context.Background(), kind)
}

func cliStatus(ctx context.Context, kind string) CLIStatus {
	st := CLIStatus{Kind: kind}
	if kind == kindCodex {
		st.Install, st.SignIn = "npm install -g @openai/codex", "codex login"
	} else {
		kind = kindClaudeCode
		st.Kind = kind
		st.Install, st.SignIn = "curl -fsSL https://claude.ai/install.sh | bash", "claude  (then type /login)"
	}
	bin := cliLookPath(cliBinaryName(kind))
	if bin == "" {
		st.Detail = "Not installed."
		return st
	}
	st.Installed, st.Path = true, bin
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if kind == kindCodex {
		// `codex login status` exits 0 when credentials are present.
		cmd := exec.CommandContext(ctx, bin, "login", "status")
		cmd.Env = cliEnv(bin)
		cmd.Dir = os.TempDir()
		err := cmd.Run()
		var ee *exec.ExitError
		switch {
		case err == nil:
			st.Checked, st.SignedIn, st.Detail = true, true, "Signed in."
		case errors.As(err, &ee):
			st.Checked, st.Detail = true, "Not signed in."
		default:
			st.Detail = "Couldn't check the sign-in: " + err.Error()
		}
		return st
	}
	// `claude auth status --json` prints loggedIn and authMethod among other
	// fields; only those two are read.
	cmd := exec.CommandContext(ctx, bin, "auth", "status", "--json")
	cmd.Env = cliEnv(bin)
	cmd.Dir = os.TempDir()
	out, err := cmd.Output()
	var s struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if jerr := json.Unmarshal(out, &s); jerr != nil {
		if err != nil {
			st.Detail = "Couldn't check the sign-in: " + err.Error()
		} else {
			st.Detail = "Couldn't read the sign-in state."
		}
		return st
	}
	st.Checked, st.SignedIn = true, s.LoggedIn
	switch {
	case !s.LoggedIn:
		st.Detail = "Not signed in."
	case s.AuthMethod == "claude.ai":
		st.Detail = "Signed in with a Claude plan."
	case s.AuthMethod != "":
		st.Detail = "Signed in (" + s.AuthMethod + "). Requests are billed to that account, not a Claude plan."
	default:
		st.Detail = "Signed in."
	}
	return st
}

// ---- conversation into one prompt ----

// cliPart is one piece of the prompt: text, or an image.
type cliPart struct {
	Text      string
	MediaType string // image only
	Data      []byte // image only
}

// normContent turns any content shape ([]any, []map[string]any, structs)
// into plain JSON values.
func normContent(c any) any {
	switch c.(type) {
	case nil, string:
		return c
	case *string:
		return contentText(c)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return fmt.Sprint(c)
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return string(b)
	}
	return v
}

func dataURLImage(u string) (string, []byte, bool) {
	rest, ok := strings.CutPrefix(u, "data:")
	if !ok {
		return "", nil, false
	}
	mt, data, ok := strings.Cut(rest, ";base64,")
	if !ok {
		return "", nil, false
	}
	if mt == "image/jpg" {
		mt = "image/jpeg"
	}
	switch mt {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return "", nil, false
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(b) == 0 {
		return "", nil, false
	}
	return mt, b, true
}

// contentParts splits content into text and images, images first.
func contentParts(c any) []cliPart {
	c = normContent(c)
	list, ok := c.([]any)
	if !ok {
		if t := contentText(c); strings.TrimSpace(t) != "" {
			return []cliPart{{Text: t}}
		}
		return nil
	}
	var images, texts []cliPart
	for _, p := range list {
		m, _ := p.(map[string]any)
		switch m["type"] {
		case "text":
			if s, _ := m["text"].(string); strings.TrimSpace(s) != "" {
				texts = append(texts, cliPart{Text: s})
			}
		case "image_url":
			iu, _ := m["image_url"].(map[string]any)
			u, _ := iu["url"].(string)
			if mt, b, ok := dataURLImage(u); ok {
				images = append(images, cliPart{MediaType: mt, Data: b})
			}
		}
	}
	return append(images, texts...)
}

// cliPrompt flattens a conversation into a system prompt and one user turn,
// since the CLIs take a single new message per run. Only the latest turn's
// images are kept; older screenshots are replaced by a note, which matches
// what Pilot sends anyway.
func cliPrompt(msgs []oaMessage, tools []ToolDef) (system string, parts []cliPart) {
	var sys []string
	var rest []oaMessage
	for _, m := range msgs {
		if m.Role == "system" && len(rest) == 0 {
			if t := contentText(normContent(m.Content)); strings.TrimSpace(t) != "" {
				sys = append(sys, t)
			}
			continue
		}
		rest = append(rest, m)
	}
	if len(tools) > 0 {
		sys = append(sys, toolInstructions(tools))
	}
	system = strings.Join(sys, "\n\n")

	lastImages := -1
	for i, m := range rest {
		for _, p := range contentParts(m.Content) {
			if p.Data != nil {
				lastImages = i
			}
		}
	}
	single := len(rest) == 1 && rest[0].Role == "user"
	if !single && len(rest) > 0 {
		parts = append(parts, cliPart{Text: "The conversation so far, oldest first. Write the assistant's next reply."})
	}
	for i, m := range rest {
		var head string
		switch m.Role {
		case "user":
			head = "[User]"
		case "assistant":
			head = "[Assistant]"
		case "tool":
			head = "[Tool result for call " + m.ToolCallID + "]"
		case "system":
			head = "[Note]"
		default:
			head = "[" + m.Role + "]"
		}
		var text []string
		for _, p := range contentParts(m.Content) {
			if p.Data != nil {
				if i == lastImages {
					parts = append(parts, p)
				} else {
					text = append(text, "(an earlier screenshot, left out)")
				}
				continue
			}
			text = append(text, p.Text)
		}
		for _, tc := range m.ToolCalls {
			b, _ := json.Marshal(map[string]any{"tool_calls": []map[string]any{{"id": tc.ID, "name": tc.Function.Name, "arguments": json.RawMessage(validJSON(tc.Function.Arguments))}}})
			text = append(text, string(b))
		}
		body := strings.Join(text, "\n")
		if single {
			if body != "" {
				parts = append(parts, cliPart{Text: body})
			}
			continue
		}
		parts = append(parts, cliPart{Text: head + "\n" + body})
	}
	if len(parts) == 0 {
		parts = []cliPart{{Text: "Continue."}}
	}
	return system, parts
}

func validJSON(s string) string {
	if json.Valid([]byte(s)) {
		return s
	}
	return "{}"
}

func toolInstructions(tools []ToolDef) string {
	var b strings.Builder
	b.WriteString("You can call tools. Reply with exactly one JSON object and nothing else, no code fences:\n")
	b.WriteString(`- to call tools: {"tool_calls":[{"name":"<tool name>","arguments":{...}}]} (one or more calls, run in order)` + "\n")
	b.WriteString(`- to answer without a tool: {"text":"<your answer>"}` + "\n")
	b.WriteString("Arguments must match the tool's JSON schema. Use only these tools:\n")
	for _, t := range tools {
		b.WriteString("\n## " + t.Name + "\n")
		if t.Description != "" {
			b.WriteString(t.Description + "\n")
		}
		params := strings.TrimSpace(string(t.Parameters))
		if params == "" || params == "null" {
			params = `{"type":"object","properties":{}}`
		}
		b.WriteString("Schema: " + params + "\n")
	}
	return b.String()
}

// ---- reading the JSON reply ----

var fenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)```")

// firstJSONObject finds the first complete JSON object in s.
func firstJSONObject(s string) (string, bool) {
	if m := fenceRe.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	for start := strings.IndexByte(s, '{'); start >= 0; {
		dec := json.NewDecoder(strings.NewReader(s[start:]))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err == nil && len(raw) > 0 && raw[0] == '{' {
			return string(raw), true
		}
		next := strings.IndexByte(s[start+1:], '{')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return "", false
}

// parseToolReply reads the model's JSON reply into a turn, checking tool
// names and arguments against the schemas.
func parseToolReply(reply string, tools []ToolDef) (modelTurn, error) {
	obj, ok := firstJSONObject(reply)
	if !ok {
		return modelTurn{}, errors.New(`the reply wasn't a JSON object; reply with {"tool_calls":[...]} or {"text":"..."} only`)
	}
	var r struct {
		ToolCalls []struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"tool_calls"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal([]byte(obj), &r); err != nil {
		return modelTurn{}, fmt.Errorf("the reply couldn't be read as JSON: %v", err)
	}
	if len(r.ToolCalls) == 0 {
		if r.Text == nil {
			// A bare arguments object: accept it when exactly one tool fits.
			if def, ok := onlyFittingTool(obj, tools); ok {
				return modelTurn{Finish: "tool_calls", Calls: []oaToolCall{{ID: "call_0_" + newID(), Type: "function", Function: oaFunction{Name: def.Name, Arguments: obj}}}}, nil
			}
			return modelTurn{}, errors.New(`the JSON object had neither "tool_calls" nor "text"`)
		}
		return modelTurn{Content: *r.Text, Finish: "stop"}, nil
	}
	byName := map[string]ToolDef{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	t := modelTurn{Finish: "tool_calls"}
	if r.Text != nil {
		t.Content = *r.Text
	}
	for i, c := range r.ToolCalls {
		def, ok := byName[c.Name]
		if !ok {
			return modelTurn{}, fmt.Errorf("there is no tool named %q", c.Name)
		}
		args := strings.TrimSpace(string(c.Arguments))
		// Arguments may come as a JSON string holding the object.
		var enc string
		if strings.HasPrefix(args, `"`) && json.Unmarshal(c.Arguments, &enc) == nil {
			args = strings.TrimSpace(enc)
		}
		if args == "" || args == "null" {
			args = "{}"
		}
		if err := checkArgs(def, args); err != nil {
			return modelTurn{}, fmt.Errorf("%s: %v", c.Name, err)
		}
		t.Calls = append(t.Calls, oaToolCall{ID: fmt.Sprintf("call_%d_%s", i, newID()), Type: "function", Function: oaFunction{Name: c.Name, Arguments: args}})
	}
	return t, nil
}

// onlyFittingTool finds the single tool whose required arguments are all in
// obj and whose schema obj passes.
func onlyFittingTool(obj string, tools []ToolDef) (ToolDef, bool) {
	var got map[string]any
	if json.Unmarshal([]byte(obj), &got) != nil || len(got) == 0 {
		return ToolDef{}, false
	}
	var fit []ToolDef
	for _, t := range tools {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if json.Unmarshal(t.Parameters, &schema) != nil || len(schema.Properties) == 0 {
			continue
		}
		known := true
		for k := range got {
			if _, ok := schema.Properties[k]; !ok {
				known = false
			}
		}
		if known && checkArgs(t, obj) == nil {
			fit = append(fit, t)
		}
	}
	if len(fit) != 1 {
		return ToolDef{}, false
	}
	return fit[0], true
}

// checkArgs checks arguments against the top level of a tool's schema:
// an object, required fields present, and simple types right.
func checkArgs(def ToolDef, args string) error {
	var got map[string]any
	if err := json.Unmarshal([]byte(args), &got); err != nil {
		return errors.New("arguments must be a JSON object")
	}
	var schema struct {
		Properties map[string]struct {
			Type any   `json:"type"`
			Enum []any `json:"enum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if len(def.Parameters) == 0 || json.Unmarshal(def.Parameters, &schema) != nil {
		return nil
	}
	for _, r := range schema.Required {
		if _, ok := got[r]; !ok {
			return fmt.Errorf("missing required argument %q", r)
		}
	}
	for k, v := range got {
		p, ok := schema.Properties[k]
		if !ok {
			continue
		}
		var types []string
		switch t := p.Type.(type) {
		case string:
			types = []string{t}
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok {
					types = append(types, s)
				}
			}
		}
		if len(types) > 0 && !typeMatches(v, types) {
			return fmt.Errorf("argument %q should be %s", k, strings.Join(types, " or "))
		}
		if len(p.Enum) > 0 {
			found := false
			for _, e := range p.Enum {
				if fmt.Sprint(e) == fmt.Sprint(v) {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("argument %q must be one of %v", k, p.Enum)
			}
		}
	}
	return nil
}

func typeMatches(v any, types []string) bool {
	for _, t := range types {
		switch t {
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "number":
			if _, ok := v.(float64); ok {
				return true
			}
		case "integer":
			if f, ok := v.(float64); ok && f == float64(int64(f)) {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		}
	}
	return false
}

// ---- running the CLIs ----

// cliResult is one finished run.
type cliResult struct {
	Text, Reasoning string
	Model           string
	InTokens        int
	OutTokens       int
}

// cliTimeout bounds one run.
var cliTimeout = 5 * time.Minute

// cliRun runs one request. onText gets streamed text as it arrives (Claude
// Code streams; Codex gives the whole answer at the end).
func cliRun(ctx context.Context, ep Endpoint, opt chatOptions, system string, parts []cliPart, onText, onReasoning func(string)) (cliResult, error) {
	bin := cliLookPath(cliBinaryName(ep.Kind))
	if bin == "" {
		if ep.Kind == kindCodex {
			return cliResult{}, errors.New("The Codex CLI isn't installed. In Terminal run: npm install -g @openai/codex, then: codex login")
		}
		return cliResult{}, errors.New("The Claude Code CLI isn't installed. In Terminal run: curl -fsSL https://claude.ai/install.sh | bash, then: claude, and type /login")
	}
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	model := opt.Model
	if model == "" {
		model = ep.Model
	}
	if model == "default" {
		model = ""
	}
	if ep.Kind == kindCodex {
		return codexRun(ctx, bin, model, system, parts, opt.toolNames, onText, onReasoning)
	}
	return claudeCodeRun(ctx, bin, model, opt.Thinking, system, parts, onText, onReasoning)
}

func claudeCodeArgs(model, thinking, system string) []string {
	args := []string{"-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages",
		"--tools", "",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--safe-mode", "--no-chrome", "--disable-slash-commands", "--no-session-persistence",
		"--system-prompt", system,
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if thinking == "off" {
		args = append(args, "--effort", "low")
	}
	return args
}

// cliProc is a started CLI waiting for its one message on stdin.
type cliProc struct {
	key     string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *os.File
	stderr  *lockedBuffer
	started time.Time
	exited  chan struct{} // closed when the process has exited
}

type lockedBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.b) < 64<<10 {
		l.b = append(l.b, p...)
	}
	return len(p), nil
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

func startCLI(bin string, args []string, key string) (*cliProc, error) {
	dir, err := os.MkdirTemp("", "owlbright-cli-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = cliEnv(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &cliProc{key: key, cmd: cmd, stderr: &lockedBuffer{}, started: time.Now(), exited: make(chan struct{})}
	cmd.Stderr = p.stderr
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	// A plain pipe rather than StdoutPipe, so the one goroutine below can
	// Wait while a reader is still reading.
	r, w, err := os.Pipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		os.RemoveAll(dir)
		return nil, err
	}
	w.Close()
	p.stdout = r
	go func() {
		_ = cmd.Wait()
		close(p.exited)
		os.RemoveAll(dir)
	}()
	return p, nil
}

// kill stops the process group. Safe to call more than once.
func (p *cliProc) kill() {
	select {
	case <-p.exited:
	default:
		killGroup(p.cmd)
	}
}

// close kills the process and releases its output pipe.
func (p *cliProc) close() {
	p.kill()
	<-p.exited
	p.stdout.Close()
}

func (p *cliProc) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// ---- a warm Claude Code process ----
//
// Starting the CLI takes a second or two. After each run one more process is
// started with the same settings and left waiting for its message, so the
// next request (Pilot's next step) skips the start-up. It is stopped after
// 60 idle seconds.

// cliWarmIdle is read and set under cliWarm.mu.
var cliWarmIdle = 60 * time.Second

// cliWarmPending counts spare processes being started, so stopWarmCLI can
// wait for them.
var cliWarmPending sync.WaitGroup

var cliWarm struct {
	mu    sync.Mutex
	proc  *cliProc
	timer *time.Timer
}

func takeWarm(key string) *cliProc {
	cliWarm.mu.Lock()
	defer cliWarm.mu.Unlock()
	p := cliWarm.proc
	if p == nil || p.key != key || time.Since(p.started) > cliWarmIdle {
		return nil
	}
	cliWarm.proc = nil
	if cliWarm.timer != nil {
		cliWarm.timer.Stop()
	}
	if !p.alive() {
		p.close()
		return nil
	}
	return p
}

func keepWarm(bin string, args []string, key string) {
	p, err := startCLI(bin, args, key)
	if err != nil {
		return
	}
	cliWarm.mu.Lock()
	old := cliWarm.proc
	cliWarm.proc = p
	if cliWarm.timer != nil {
		cliWarm.timer.Stop()
	}
	cliWarm.timer = time.AfterFunc(cliWarmIdle, func() {
		cliWarm.mu.Lock()
		mine := cliWarm.proc == p
		if mine {
			cliWarm.proc = nil
		}
		cliWarm.mu.Unlock()
		if mine {
			p.close()
		}
	})
	cliWarm.mu.Unlock()
	if old != nil {
		old.close()
	}
}

// stopWarmCLI stops the waiting process, at quit.
func stopWarmCLI() {
	cliWarmPending.Wait()
	cliWarm.mu.Lock()
	p := cliWarm.proc
	cliWarm.proc = nil
	cliWarm.mu.Unlock()
	if p != nil {
		p.close()
	}
}

func claudeCodeRun(ctx context.Context, bin, model, thinking, system string, parts []cliPart, onText, onReasoning func(string)) (cliResult, error) {
	args := claudeCodeArgs(model, thinking, system)
	key := bin + "\x00" + strings.Join(args, "\x00")
	p := takeWarm(key)
	waited := p != nil
	if p == nil {
		var err error
		if p, err = startCLI(bin, args, key); err != nil {
			return cliResult{}, err
		}
	}
	defer p.close()
	defer func() {
		cliWarmPending.Add(1)
		go func() {
			defer cliWarmPending.Done()
			keepWarm(bin, args, key)
		}()
	}()

	var blocks []map[string]any
	for _, pt := range parts {
		if pt.Data != nil {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": pt.MediaType, "data": base64.StdEncoding.EncodeToString(pt.Data),
			}})
		} else {
			blocks = append(blocks, map[string]any{"type": "text", "text": pt.Text})
		}
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": blocks}})
	stop := context.AfterFunc(ctx, p.kill)
	defer stop()
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		if waited {
			// The waiting process went away; try once with a fresh one.
			return claudeCodeRunFresh(ctx, bin, args, key, line, onText, onReasoning)
		}
		return cliResult{}, cliErr(ctx, "Claude Code", err, p.stderr.String())
	}
	p.stdin.Close()
	return readClaudeCode(ctx, p, onText, onReasoning)
}

func claudeCodeRunFresh(ctx context.Context, bin string, args []string, key string, line []byte, onText, onReasoning func(string)) (cliResult, error) {
	p, err := startCLI(bin, args, key)
	if err != nil {
		return cliResult{}, err
	}
	defer p.close()
	stop := context.AfterFunc(ctx, p.kill)
	defer stop()
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		return cliResult{}, cliErr(ctx, "Claude Code", err, p.stderr.String())
	}
	p.stdin.Close()
	return readClaudeCode(ctx, p, onText, onReasoning)
}

func readClaudeCode(ctx context.Context, p *cliProc, onText, onReasoning func(string)) (cliResult, error) {
	var res cliResult
	var streamed, full strings.Builder
	var resultErr string
	gotResult := false
	sc := bufio.NewScanner(p.stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			Event   struct {
				Type  string `json:"type"`
				Delta struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"delta"`
			} `json:"event"`
			Message struct {
				Model   string `json:"model"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
			Model   string   `json:"model"`
			Result  string   `json:"result"`
			IsError bool     `json:"is_error"`
			Errors  []string `json:"errors"`
			Usage   struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
				CacheRead    int `json:"cache_read_input_tokens"`
				CacheWrite   int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "system":
			if ev.Model != "" {
				res.Model = ev.Model
			}
		case "stream_event":
			if ev.Event.Type == "content_block_delta" {
				switch ev.Event.Delta.Type {
				case "text_delta":
					streamed.WriteString(ev.Event.Delta.Text)
					if onText != nil && ev.Event.Delta.Text != "" {
						onText(ev.Event.Delta.Text)
					}
				case "thinking_delta":
					res.Reasoning += ev.Event.Delta.Thinking
					if onReasoning != nil && ev.Event.Delta.Thinking != "" {
						onReasoning(ev.Event.Delta.Thinking)
					}
				}
			}
		case "assistant":
			if ev.Message.Model != "" {
				res.Model = ev.Message.Model
			}
			for _, c := range ev.Message.Content {
				if c.Type == "text" {
					full.WriteString(c.Text)
				}
			}
		case "result":
			gotResult = true
			res.InTokens = ev.Usage.InputTokens + ev.Usage.CacheRead + ev.Usage.CacheWrite
			res.OutTokens = ev.Usage.OutputTokens
			if ev.IsError || (ev.Subtype != "" && ev.Subtype != "success") {
				resultErr = ev.Result
				if resultErr == "" && len(ev.Errors) > 0 {
					resultErr = strings.Join(ev.Errors, "; ")
				}
				if resultErr == "" {
					resultErr = ev.Subtype
				}
			} else if ev.Result != "" {
				res.Text = ev.Result
			}
		}
	}
	<-p.exited
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if resultErr != "" {
		return res, claudeCodeError(resultErr)
	}
	if res.Text == "" {
		if full.Len() > 0 {
			res.Text = full.String()
		} else {
			res.Text = streamed.String()
		}
	}
	if !gotResult && res.Text == "" {
		return res, cliErr(ctx, "Claude Code", errors.New("it stopped without an answer"), p.stderr.String())
	}
	if onText != nil && streamed.Len() == 0 && res.Text != "" {
		onText(res.Text)
	}
	return res, nil
}

func claudeCodeError(s string) error {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "login") || strings.Contains(l, "log in") || strings.Contains(l, "not authenticated") || strings.Contains(l, "oauth"):
		return errors.New("Claude Code isn't signed in. In Terminal run: claude, then type /login. (" + firstLine(s) + ")")
	case strings.Contains(l, "limit"):
		return errors.New("Claude Code says: " + firstLine(s) + ". Your plan's usage limit may be reached.")
	}
	return errors.New("Claude Code: " + firstLine(s))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

func cliErr(ctx context.Context, name string, err error, stderr string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s := firstLine(stderr); s != "" {
		return fmt.Errorf("%s: %v (%s)", name, err, s)
	}
	return fmt.Errorf("%s: %v", name, err)
}

// codexQuietFlags keep Codex a plain model: no web search, no subagents,
// no saved memories or rules. Newer CLIs only (0.180 has them), so each is
// passed only when `codex exec --help` lists it.
var codexQuietFlags = [][]string{
	{"--web-search", "disabled"},
	{"--no-subagents"},
	{"--no-read-memories"},
	{"--ignore-rules"},
	// The user's own config.toml can add MCP servers; leave it out.
	{"--ignore-user-config"},
}

// codexToolFeatures give Codex tools of its own (shell, code mode, the
// ChatGPT apps connector that browses the web, plugins, browser and computer
// use). Seen live with codex-cli 0.180: without turning these off it opened
// web pages itself instead of using Owlbright's tools. Each is turned off
// only when `codex features list` names it.
var codexToolFeatures = []string{
	"apps", "shell_tool", "code_mode_host", "plugins", "browser_use",
	"browser_use_external", "computer_use", "image_generation", "hooks",
	"goals", "sleep_tool", "tool_suggest", "multi_agent",
}

var codexFeatures sync.Map // binary path -> `codex features list` text

// codexFeatureList is swapped in tests.
var codexFeatureList = func(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, "features", "list").CombinedOutput()
	return string(out)
}

func codexDisableFlags(bin string) []string {
	h, ok := codexFeatures.Load(bin)
	if !ok {
		h = codexFeatureList(bin)
		codexFeatures.Store(bin, h)
	}
	known := map[string]bool{}
	for _, line := range strings.Split(h.(string), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			known[f[0]] = true
		}
	}
	var flags []string
	for _, f := range codexToolFeatures {
		if known[f] {
			flags = append(flags, "--disable", f)
		}
	}
	return flags
}

var codexHelp sync.Map // binary path -> exec --help text

// codexExecHelp is swapped in tests.
var codexExecHelp = func(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, "exec", "--help").CombinedOutput()
	return string(out)
}

// codexHasFlag reports whether `codex exec --help` lists a flag.
func codexHasFlag(bin, flag string) bool {
	h, ok := codexHelp.Load(bin)
	if !ok {
		h = codexExecHelp(bin)
		codexHelp.Store(bin, h)
	}
	return strings.Contains(h.(string), flag+" ") || strings.Contains(h.(string), flag+"\n")
}

func codexSupported(bin string) []string {
	flags := codexDisableFlags(bin)
	for _, f := range codexQuietFlags {
		if codexHasFlag(bin, f[0]) {
			flags = append(flags, f...)
		}
	}
	return flags
}

// codexReplySchema is the tool-call reply format as a strict JSON schema.
// Strict schemas can't hold free-form objects, so arguments are a JSON
// string here; parseToolReply accepts both.
func codexReplySchema(toolNames []string) []byte {
	b, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tool_calls": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name":      map[string]any{"type": "string", "enum": toolNames},
						"arguments": map[string]any{"type": "string", "description": "the arguments as a JSON object, encoded as a string"},
					},
					"required":             []string{"name", "arguments"},
					"additionalProperties": false,
				},
			},
			"text": map[string]any{"type": "string", "description": "an answer without a tool, or empty"},
		},
		"required":             []string{"tool_calls", "text"},
		"additionalProperties": false,
	})
	return b
}

func codexArgs(model string, images []string, prompt string, extra ...string) []string {
	args := []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only"}
	args = append(args, extra...)
	if model != "" {
		args = append(args, "-m", model)
	}
	for _, im := range images {
		args = append(args, "-i", im)
	}
	return append(args, "--", prompt)
}

func codexRun(ctx context.Context, bin, model, system string, parts []cliPart, toolNames []string, onText, onReasoning func(string)) (cliResult, error) {
	dir, err := os.MkdirTemp("", "owlbright-codex-img-")
	if err != nil {
		return cliResult{}, err
	}
	defer os.RemoveAll(dir)
	var images, text []string
	if strings.TrimSpace(system) != "" {
		text = append(text, "Instructions (follow them; don't run commands or use any tools of your own):\n"+system, "---")
	}
	for _, p := range parts {
		if p.Data != nil {
			ext := strings.TrimPrefix(p.MediaType, "image/")
			f := filepath.Join(dir, fmt.Sprintf("image%d.%s", len(images)+1, ext))
			if err := os.WriteFile(f, p.Data, 0o600); err != nil {
				return cliResult{}, err
			}
			images = append(images, f)
			continue
		}
		text = append(text, p.Text)
	}
	prompt := strings.Join(text, "\n\n")
	extra := codexSupported(bin)
	// With tools, hold the reply to the tool-call format (Codex follows a
	// schema strictly; without it it sometimes sent bare arguments).
	if len(toolNames) > 0 && codexHasFlag(bin, "--output-schema") {
		f := filepath.Join(dir, "reply-schema.json")
		if err := os.WriteFile(f, codexReplySchema(toolNames), 0o600); err != nil {
			return cliResult{}, err
		}
		extra = append(extra, "--output-schema", f)
	}
	p, err := startCLI(bin, codexArgs(model, images, prompt, extra...), "")
	if err != nil {
		return cliResult{}, err
	}
	defer p.close()
	p.stdin.Close()
	stop := context.AfterFunc(ctx, p.kill)
	defer stop()

	var res cliResult
	res.Model = model
	var msgs []string
	var failure string
	sc := bufio.NewScanner(p.stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.completed":
			switch ev.Item.Type {
			case "agent_message":
				msgs = append(msgs, ev.Item.Text)
				if onText != nil {
					onText(ev.Item.Text)
				}
			case "reasoning":
				res.Reasoning += ev.Item.Text
				if onReasoning != nil {
					onReasoning(ev.Item.Text)
				}
			}
		case "turn.completed":
			res.InTokens, res.OutTokens = ev.Usage.InputTokens, ev.Usage.OutputTokens
		case "turn.failed":
			failure = ev.Error.Message
		case "error":
			if ev.Message != "" {
				failure = ev.Message
			} else if ev.Error.Message != "" {
				failure = ev.Error.Message
			}
		}
	}
	<-p.exited
	werr := p.cmd.ProcessState.ExitCode()
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	res.Text = strings.Join(msgs, "\n\n")
	if failure != "" && res.Text == "" {
		l := strings.ToLower(failure)
		if strings.Contains(l, "login") || strings.Contains(l, "auth") || strings.Contains(l, "401") {
			return res, errors.New("Codex isn't signed in. In Terminal run: codex login. (" + firstLine(failure) + ")")
		}
		return res, errors.New("Codex: " + firstLine(failure))
	}
	if res.Text == "" {
		err := errors.New("it stopped without an answer")
		if werr != 0 {
			err = fmt.Errorf("it exited with code %d", werr)
		}
		return res, cliErr(ctx, "Codex", err, p.stderr.String())
	}
	return res, nil
}

// ---- hooks used by chat.go ----

// cliComplete answers once. With tools it asks for the JSON reply, checks
// it, sends the problem back once if it's wrong, then gives up.
func (c *ChatService) cliComplete(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef) (modelTurn, error) {
	t, _, err := cliCompleteTools(ctx, ep, opt, msgs, tools)
	return t, err
}

// cliRunFunc is swapped in tests.
var cliRunFunc = cliRun

func cliCompleteTools(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef) (modelTurn, cliResult, error) {
	system, parts := cliPrompt(msgs, tools)
	for _, t := range tools {
		opt.toolNames = append(opt.toolNames, t.Name)
	}
	res, err := cliRunFunc(ctx, ep, opt, system, parts, nil, nil)
	if err != nil {
		return modelTurn{}, res, err
	}
	if len(tools) == 0 {
		return modelTurn{Content: res.Text, Reasoning: res.Reasoning, Finish: "stop"}, res, nil
	}
	turn, perr := parseToolReply(res.Text, tools)
	if perr == nil {
		turn.Reasoning = res.Reasoning
		return turn, res, nil
	}
	retry := append(parts, cliPart{Text: "[Your previous reply]\n" + res.Text},
		cliPart{Text: "That reply couldn't be used: " + perr.Error() + ". Send the corrected reply now: exactly one JSON object, nothing else."})
	res2, err := cliRunFunc(ctx, ep, opt, system, retry, nil, nil)
	if err != nil {
		return modelTurn{}, res2, err
	}
	turn, perr = parseToolReply(res2.Text, tools)
	if perr != nil {
		return modelTurn{}, res2, fmt.Errorf("%s didn't answer in the format Owlbright needs for tools (%v). Try again, or pick another model", ep.Name, perr)
	}
	turn.Reasoning = res2.Reasoning
	return turn, res2, nil
}

// cliStream runs one round of a chat reply. Without tools the text streams
// into the chat; with tools the JSON reply is read first and its text shown
// after.
func (c *ChatService) cliStream(ctx context.Context, ep Endpoint, opt chatOptions, msgs []oaMessage, tools []ToolDef, id string) roundResult {
	var res roundResult
	start := time.Now()
	var first time.Time
	mark := func() {
		if first.IsZero() {
			first = time.Now()
		}
	}
	if len(tools) > 0 {
		turn, r, err := cliCompleteTools(ctx, ep, opt, msgs, tools)
		if err != nil {
			if ctx.Err() == nil {
				res.err = err.Error()
			}
			return res
		}
		mark()
		if turn.Content != "" {
			c.emit("chat:delta", DeltaEvent{StreamID: id, Content: turn.Content})
		}
		res.content, res.reasoning, res.finish, res.model = turn.Content, turn.Reasoning, turn.Finish, r.Model
		for _, tc := range turn.Calls {
			res.calls = append(res.calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
		}
		res.promptTokens, res.completionTokens = r.InTokens, r.OutTokens
	} else {
		system, parts := cliPrompt(msgs, nil)
		r, err := cliRunFunc(ctx, ep, opt, system, parts,
			func(s string) { mark(); c.emit("chat:delta", DeltaEvent{StreamID: id, Content: s}) },
			func(s string) { mark(); c.emit("chat:delta", DeltaEvent{StreamID: id, Reasoning: s}) })
		if err != nil {
			if ctx.Err() == nil {
				res.err = err.Error()
			}
			return res
		}
		res.content, res.reasoning, res.finish, res.model = r.Text, r.Reasoning, "stop", r.Model
		res.promptTokens, res.completionTokens = r.InTokens, r.OutTokens
	}
	if !first.IsZero() {
		res.ttft = first.Sub(start)
		res.genTime = time.Since(first)
	}
	return res
}
