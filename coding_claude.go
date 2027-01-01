package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
)

// Claude Code runs with stream-json in and out. With --permission-prompt-tool
// stdio it sends each permission question as a control_request (subtype
// can_use_tool) and waits for a control_response with behavior allow or
// deny. The user's own permission rules and mode still apply first, so only
// the steps they'd be asked about reach Owlbright.

type claudeDriver struct {
	w      *lineWriter
	proc   *codingProc // nil in tests
	sink   codingSink
	folder string
	mu     sync.Mutex
	n      int
	askReq string // request_id of the question on screen
}

func startClaudeCoding(cs codingStart) (codingDriver, error) {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--permission-prompt-tool", "stdio"}
	if cs.autoEdits {
		args = append(args, "--permission-mode", "acceptEdits")
	}
	proc, err := startCodingProc(cs.bin, args, cs.folder)
	if err != nil {
		return nil, err
	}
	d := newClaudeDriver(proc.stdin, cs.sink, cs.folder)
	d.proc = proc
	go func() {
		d.read(proc.stdout)
		proc.wait()
		if !proc.closing.Load() {
			cs.sink.fail(proc.quitMessage("Claude Code"))
		}
	}()
	return d, nil
}

func newClaudeDriver(w io.WriteCloser, sink codingSink, folder string) *claudeDriver {
	d := &claudeDriver{w: newLineWriter(w), sink: sink, folder: folder}
	d.w.send(map[string]any{"type": "control_request", "request_id": d.nextID(), "request": map[string]any{"subtype": "initialize"}})
	return d
}

func (d *claudeDriver) nextID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	return fmt.Sprintf("owl-%d", d.n)
}

func (d *claudeDriver) send(text string) error {
	d.w.send(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
	return nil
}

func (d *claudeDriver) interrupt() {
	d.w.send(map[string]any{"type": "control_request", "request_id": d.nextID(), "request": map[string]any{"subtype": "interrupt"}})
}

func (d *claudeDriver) close() {
	d.w.close()
	if d.proc != nil {
		d.proc.stop()
	}
}

type claudeMsg struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Result  string   `json:"result"`
	IsError bool     `json:"is_error"`
	Errors  []string `json:"errors"`
}

func (d *claudeDriver) read(r io.Reader) {
	readLines(r, func(line []byte) {
		var m claudeMsg
		if json.Unmarshal(line, &m) != nil {
			return
		}
		switch m.Type {
		case "assistant":
			var blocks []struct {
				Type  string         `json:"type"`
				Text  string         `json:"text"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			}
			if json.Unmarshal(m.Message.Content, &blocks) != nil {
				return
			}
			for _, b := range blocks {
				switch b.Type {
				case "text":
					d.sink.entry("text", b.Text, "")
				case "tool_use":
					if b.Name != "AskUserQuestion" {
						d.sink.entry("tool", codingToolLine(b.Name, b.Input), "")
					}
				}
			}
		case "control_request":
			d.controlRequest(m.RequestID, m.Request)
		case "control_cancel_request":
			d.mu.Lock()
			match := d.askReq == m.RequestID
			d.mu.Unlock()
			if match {
				d.sink.cancelAsk()
			}
		case "result":
			if m.Subtype == "success" && !m.IsError {
				d.sink.turnDone(m.Result, "")
				return
			}
			msg := strings.Join(m.Errors, "; ")
			if msg == "" {
				msg = m.Result
			}
			if msg == "" {
				msg = strings.ReplaceAll(m.Subtype, "_", " ")
			}
			if m.Subtype == "error_during_execution" && strings.Contains(strings.ToLower(msg), "interrupt") {
				d.sink.turnDone("Stopped.", "")
				return
			}
			d.sink.turnDone("", msg)
		}
	})
}

func (d *claudeDriver) respond(reqID string, resp map[string]any) {
	d.w.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": resp}})
}

func (d *claudeDriver) controlRequest(reqID string, raw json.RawMessage) {
	var req struct {
		Subtype     string         `json:"subtype"`
		ToolName    string         `json:"tool_name"`
		DisplayName string         `json:"display_name"`
		Input       map[string]any `json:"input"`
		Description string         `json:"description"`
		Suggestions []any          `json:"permission_suggestions"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Subtype != "can_use_tool" {
		d.w.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": reqID, "error": "Owlbright doesn't handle " + req.Subtype}})
		return
	}
	if req.Input == nil {
		req.Input = map[string]any{}
	}
	ask, questions := claudeAsk(req.ToolName, req.DisplayName, req.Description, req.Input, d.folder)
	ask.Session = len(req.Suggestions) > 0
	d.mu.Lock()
	d.askReq = reqID
	d.mu.Unlock()
	d.sink.ask(ask, func(decision, text string) {
		d.mu.Lock()
		if d.askReq == reqID {
			d.askReq = ""
		}
		d.mu.Unlock()
		switch decision {
		case codingAnswer:
			in := map[string]any{}
			for k, v := range req.Input {
				in[k] = v
			}
			answers := map[string]any{}
			for _, q := range questions {
				answers[q] = text
			}
			in["answers"] = answers
			d.respond(reqID, map[string]any{"behavior": "allow", "updatedInput": in})
		case codingAllow:
			d.respond(reqID, map[string]any{"behavior": "allow", "updatedInput": req.Input})
		case codingAllowSession:
			resp := map[string]any{"behavior": "allow", "updatedInput": req.Input}
			if len(req.Suggestions) > 0 {
				resp["updatedPermissions"] = req.Suggestions
			}
			d.respond(reqID, resp)
		default:
			msg := "The user declined this step in Owlbright."
			if text != "" {
				msg += " They said: " + text
			}
			d.respond(reqID, map[string]any{"behavior": "deny", "message": msg, "interrupt": decision == codingStop})
		}
	})
}

// claudeAsk describes a permission question. For AskUserQuestion it also
// returns the question texts, which key the answers.
func claudeAsk(tool, display, desc string, in map[string]any, folder string) (CodingAsk, []string) {
	str := func(k string) string { s, _ := in[k].(string); return s }
	rel := func(p string) string {
		if r, err := filepath.Rel(folder, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
		return p
	}
	switch tool {
	case "AskUserQuestion":
		var qs []string
		var opts []string
		var detail []string
		list, _ := in["questions"].([]any)
		for i, q := range list {
			qm, _ := q.(map[string]any)
			text, _ := qm["question"].(string)
			if text == "" {
				continue
			}
			qs = append(qs, text)
			if i == 0 {
				for _, o := range asSlice(qm["options"]) {
					om, _ := o.(map[string]any)
					if l, _ := om["label"].(string); l != "" {
						opts = append(opts, l)
					}
				}
			} else {
				detail = append(detail, text)
			}
		}
		title := "The agent has a question"
		if len(qs) > 0 {
			title = qs[0]
		}
		return CodingAsk{Kind: "question", Title: title, Detail: strings.Join(detail, "\n"), Options: opts}, qs
	case "Bash":
		d := str("command")
		if x := str("description"); x != "" {
			d = x + "\n\n" + d
		}
		return CodingAsk{Kind: "command", Title: "Run a command", Detail: d}, nil
	case "Write":
		return CodingAsk{Kind: "edit", Title: "Create or replace " + rel(str("file_path")), Detail: str("content")}, nil
	case "Edit":
		return CodingAsk{Kind: "edit", Title: "Edit " + rel(str("file_path")), Detail: diffLines(str("old_string"), str("new_string"))}, nil
	case "MultiEdit":
		var parts []string
		for _, e := range asSlice(in["edits"]) {
			em, _ := e.(map[string]any)
			o, _ := em["old_string"].(string)
			n, _ := em["new_string"].(string)
			parts = append(parts, diffLines(o, n))
		}
		return CodingAsk{Kind: "edit", Title: "Edit " + rel(str("file_path")), Detail: strings.Join(parts, "\n…\n")}, nil
	case "NotebookEdit":
		return CodingAsk{Kind: "edit", Title: "Edit " + rel(str("notebook_path")), Detail: str("new_source")}, nil
	}
	name := display
	if name == "" {
		name = tool
	}
	detail := desc
	if b, err := json.MarshalIndent(in, "", "  "); err == nil && len(in) > 0 {
		if detail != "" {
			detail += "\n\n"
		}
		detail += string(b)
	}
	return CodingAsk{Kind: "tool", Title: "Use " + name, Detail: detail}, nil
}

func asSlice(v any) []any { s, _ := v.([]any); return s }

// diffLines shows a replacement as removed and added lines.
func diffLines(old, new string) string {
	var b strings.Builder
	for _, l := range strings.Split(old, "\n") {
		if old != "" {
			b.WriteString("- " + l + "\n")
		}
	}
	for _, l := range strings.Split(new, "\n") {
		if new != "" {
			b.WriteString("+ " + l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
