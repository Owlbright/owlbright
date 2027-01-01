package main

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync"
)

// Codex runs as `codex app-server`: JSON-RPC 2.0 over stdio, one JSON
// object per line. Owlbright starts a thread in the project folder with the
// "untrusted" approval policy and the workspace-write sandbox, so Codex asks
// before commands that aren't known to be safe and before file changes. It
// sends those as requests (item/commandExecution/requestApproval,
// item/fileChange/requestApproval, ...) and waits for the answer.

type codexDriver struct {
	w         *lineWriter
	proc      *codingProc
	sink      codingSink
	folder    string
	autoEdits bool

	mu      sync.Mutex
	n       int
	pending map[int]func(json.RawMessage, *rpcError) // our requests awaiting a reply
	thread  string
	turn    string
	queued  []string                 // tasks sent before the thread started
	changes map[string][]codexChange // fileChange item id -> changes
	lastMsg string
	askReq  string // JSON of the request id on screen
	failed  bool
}

type codexChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

func startCodexCoding(cs codingStart) (codingDriver, error) {
	proc, err := startCodingProc(cs.bin, []string{"app-server"}, cs.folder)
	if err != nil {
		return nil, err
	}
	d := newCodexDriver(proc.stdin, cs.sink, cs.folder, cs.autoEdits)
	d.proc = proc
	go func() {
		d.read(proc.stdout)
		proc.wait()
		if !proc.closing.Load() {
			cs.sink.fail(proc.quitMessage("Codex"))
		}
	}()
	return d, nil
}

func newCodexDriver(w io.WriteCloser, sink codingSink, folder string, autoEdits bool) *codexDriver {
	d := &codexDriver{w: newLineWriter(w), sink: sink, folder: folder, autoEdits: autoEdits,
		pending: map[int]func(json.RawMessage, *rpcError){}, changes: map[string][]codexChange{}}
	d.call("initialize", map[string]any{"clientInfo": map[string]any{"name": "owlbright", "title": "Owlbright", "version": appVersion}}, func(_ json.RawMessage, e *rpcError) {
		if e != nil {
			d.fail("Codex didn't start: " + e.Message)
			return
		}
		d.w.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"})
		d.call("thread/start", map[string]any{"cwd": folder, "approvalPolicy": "untrusted", "sandbox": "workspace-write"}, func(res json.RawMessage, e *rpcError) {
			if e != nil {
				d.fail("Codex couldn't start a session: " + e.Message)
				return
			}
			var r struct {
				Thread struct {
					ID string `json:"id"`
				} `json:"thread"`
			}
			_ = json.Unmarshal(res, &r)
			d.mu.Lock()
			d.thread = r.Thread.ID
			q := d.queued
			d.queued = nil
			d.mu.Unlock()
			for _, t := range q {
				_ = d.send(t)
			}
		})
	})
	return d
}

func (d *codexDriver) fail(msg string) {
	d.mu.Lock()
	if d.failed {
		d.mu.Unlock()
		return
	}
	d.failed = true
	d.mu.Unlock()
	d.sink.fail(msg)
}

func (d *codexDriver) call(method string, params any, done func(json.RawMessage, *rpcError)) {
	d.mu.Lock()
	d.n++
	id := d.n
	if done != nil {
		d.pending[id] = done
	}
	d.mu.Unlock()
	d.w.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func codexInput(text string) []any {
	return []any{map[string]any{"type": "text", "text": text}}
}

func (d *codexDriver) send(text string) error {
	d.mu.Lock()
	thread, turn := d.thread, d.turn
	if thread == "" {
		d.queued = append(d.queued, text)
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	report := func(_ json.RawMessage, e *rpcError) {
		if e != nil {
			d.sink.turnDone("", "Codex: "+e.Message)
		}
	}
	if turn != "" {
		d.call("turn/steer", map[string]any{"threadId": thread, "expectedTurnId": turn, "input": codexInput(text)}, report)
		return nil
	}
	d.call("turn/start", map[string]any{"threadId": thread, "input": codexInput(text)}, func(res json.RawMessage, e *rpcError) {
		if e != nil {
			report(nil, e)
			return
		}
		var r struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(res, &r) == nil && r.Turn.ID != "" {
			d.mu.Lock()
			if d.turn == "" {
				d.turn = r.Turn.ID
			}
			d.mu.Unlock()
		}
	})
	return nil
}

func (d *codexDriver) interrupt() {
	d.mu.Lock()
	thread, turn := d.thread, d.turn
	d.mu.Unlock()
	if thread != "" && turn != "" {
		d.call("turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil)
	}
}

func (d *codexDriver) close() {
	d.w.close()
	if d.proc != nil {
		d.proc.stop()
	}
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (d *codexDriver) read(r io.Reader) {
	readLines(r, func(line []byte) {
		var m rpcMsg
		if json.Unmarshal(line, &m) != nil {
			return
		}
		switch {
		case m.Method == "" && len(m.ID) > 0:
			var id int
			if json.Unmarshal(m.ID, &id) != nil {
				return
			}
			d.mu.Lock()
			done := d.pending[id]
			delete(d.pending, id)
			d.mu.Unlock()
			if done != nil {
				done(m.Result, m.Error)
			}
		case len(m.ID) > 0:
			d.serverRequest(m.ID, m.Method, m.Params)
		default:
			d.notification(m.Method, m.Params)
		}
	})
}

type codexItem struct {
	Type           string        `json:"type"`
	ID             string        `json:"id"`
	Text           string        `json:"text"`
	Command        string        `json:"command"`
	CommandActions []codexAction `json:"commandActions"`
	Changes        []codexChange `json:"changes"`
	Status         string        `json:"status"`
	Tool           string        `json:"tool"`
	Server         string        `json:"server"`
	Query          string        `json:"query"`
}

type codexAction struct {
	Command string `json:"command"`
}

// codexCommand is the command as the user would type it, without Codex's
// shell wrapper.
func codexCommand(cmd string, actions []codexAction) string {
	if len(actions) > 0 && actions[0].Command != "" {
		parts := make([]string, 0, len(actions))
		for _, a := range actions {
			parts = append(parts, a.Command)
		}
		return strings.Join(parts, " && ")
	}
	for _, p := range []string{"/bin/bash -lc ", "/bin/zsh -lc ", "bash -lc ", "zsh -lc "} {
		if rest, ok := strings.CutPrefix(cmd, p); ok {
			return strings.Trim(rest, `'"`)
		}
	}
	return cmd
}

func (d *codexDriver) rel(p string) string {
	if r, err := filepath.Rel(d.folder, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

func (d *codexDriver) notification(method string, raw json.RawMessage) {
	var p struct {
		Item    codexItem `json:"item"`
		Message string    `json:"message"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
		WillRetry bool `json:"willRetry"`
		Turn      struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
		RequestID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &p)
	switch method {
	case "turn/started":
		d.mu.Lock()
		d.turn, d.lastMsg = p.Turn.ID, ""
		d.mu.Unlock()
	case "item/started":
		switch p.Item.Type {
		case "commandExecution":
			d.sink.entry("tool", "Run: "+firstLine(codexCommand(p.Item.Command, p.Item.CommandActions)), "")
		case "fileChange":
			d.mu.Lock()
			d.changes[p.Item.ID] = p.Item.Changes
			d.mu.Unlock()
		}
	case "item/completed":
		switch p.Item.Type {
		case "agentMessage":
			d.mu.Lock()
			d.lastMsg = p.Item.Text
			d.mu.Unlock()
			d.sink.entry("text", p.Item.Text, "")
		case "fileChange":
			d.mu.Lock()
			delete(d.changes, p.Item.ID)
			d.mu.Unlock()
			if p.Item.Status == "completed" {
				var names []string
				for _, c := range p.Item.Changes {
					names = append(names, filepath.Base(c.Path))
				}
				d.sink.entry("tool", "Edit "+strings.Join(names, ", "), "")
			}
		case "mcpToolCall":
			d.sink.entry("tool", "Use "+p.Item.Server+" "+p.Item.Tool, "")
		case "webSearch":
			d.sink.entry("tool", "Search the web for "+p.Item.Query, "")
		}
	case "turn/completed":
		d.mu.Lock()
		d.turn = ""
		last := d.lastMsg
		d.mu.Unlock()
		switch p.Turn.Status {
		case "failed":
			msg := "the turn failed"
			if p.Turn.Error != nil && p.Turn.Error.Message != "" {
				msg = p.Turn.Error.Message
			}
			d.sink.turnDone("", msg)
		case "interrupted":
			d.sink.turnDone("Stopped.", "")
		default:
			d.sink.turnDone(last, "")
		}
	case "error":
		if !p.WillRetry && p.Error != nil && p.Error.Message != "" {
			d.sink.entry("error", p.Error.Message, "")
		}
	case "serverRequest/resolved":
		d.mu.Lock()
		match := d.askReq != "" && d.askReq == string(p.RequestID)
		if match {
			d.askReq = ""
		}
		d.mu.Unlock()
		if match {
			d.sink.cancelAsk()
		}
	}
}

func (d *codexDriver) reply(id json.RawMessage, result any) {
	d.w.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (d *codexDriver) serverRequest(id json.RawMessage, method string, raw json.RawMessage) {
	var p struct {
		ItemID         string          `json:"itemId"`
		Command        string          `json:"command"`
		CommandActions []codexAction   `json:"commandActions"`
		Cwd            string          `json:"cwd"`
		Reason         string          `json:"reason"`
		Permissions    json.RawMessage `json:"permissions"`
		Questions      []struct {
			ID       string `json:"id"`
			Question string `json:"question"`
			Options  []struct {
				Label string `json:"label"`
			} `json:"options"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(raw, &p)
	decide := func(decision string) string {
		switch decision {
		case codingAllow:
			return "accept"
		case codingAllowSession:
			return "acceptForSession"
		case codingStop:
			return "cancel"
		}
		return "decline"
	}
	ask := func(q CodingAsk, answer func(decision, text string)) {
		d.mu.Lock()
		d.askReq = string(id)
		d.mu.Unlock()
		d.sink.ask(q, func(decision, text string) {
			d.mu.Lock()
			if d.askReq == string(id) {
				d.askReq = ""
			}
			d.mu.Unlock()
			answer(decision, text)
			// A declined step with words: pass them on as an instruction.
			if decision == codingDeny && text != "" {
				_ = d.send(text)
			}
		})
	}
	switch method {
	case "item/commandExecution/requestApproval":
		detail := codexCommand(p.Command, p.CommandActions)
		if p.Reason != "" {
			detail = p.Reason + "\n\n" + detail
		}
		ask(CodingAsk{Kind: "command", Title: "Run a command", Detail: detail, Session: true}, func(decision, _ string) {
			d.reply(id, map[string]any{"decision": decide(decision)})
		})
	case "item/fileChange/requestApproval":
		d.mu.Lock()
		changes := d.changes[p.ItemID]
		d.mu.Unlock()
		var paths, names, diffs []string
		for _, c := range changes {
			paths = append(paths, c.Path)
			names = append(names, d.rel(c.Path))
			diffs = append(diffs, d.rel(c.Path)+"\n"+c.Diff)
		}
		if d.autoEdits && codingInside(d.folder, paths) {
			d.reply(id, map[string]any{"decision": "accept"})
			return
		}
		title := "Change files"
		if len(names) > 0 {
			title = "Edit " + strings.Join(names, ", ")
		}
		detail := strings.Join(diffs, "\n\n")
		if p.Reason != "" {
			detail = p.Reason + "\n\n" + detail
		}
		ask(CodingAsk{Kind: "edit", Title: title, Detail: detail, Session: true}, func(decision, _ string) {
			d.reply(id, map[string]any{"decision": decide(decision)})
		})
	case "item/tool/requestUserInput":
		if len(p.Questions) == 0 {
			d.reply(id, map[string]any{"answers": map[string]any{}})
			return
		}
		var opts, more []string
		for _, o := range p.Questions[0].Options {
			opts = append(opts, o.Label)
		}
		for _, q := range p.Questions[1:] {
			more = append(more, q.Question)
		}
		ask(CodingAsk{Kind: "question", Title: p.Questions[0].Question, Detail: strings.Join(more, "\n"), Options: opts}, func(decision, text string) {
			answers := map[string]any{}
			if decision == codingAnswer {
				for _, q := range p.Questions {
					answers[q.ID] = map[string]any{"answers": []string{text}}
				}
			}
			d.reply(id, map[string]any{"answers": answers})
		})
	case "item/permissions/requestApproval":
		detail := p.Reason
		if len(p.Permissions) > 0 {
			var pretty any
			if json.Unmarshal(p.Permissions, &pretty) == nil {
				b, _ := json.MarshalIndent(pretty, "", "  ")
				detail = strings.TrimSpace(detail + "\n\n" + string(b))
			}
		}
		ask(CodingAsk{Kind: "permission", Title: "Give the agent more access", Detail: detail, Session: true}, func(decision, _ string) {
			switch decision {
			case codingAllow, codingAllowSession:
				scope := "turn"
				if decision == codingAllowSession {
					scope = "session"
				}
				d.reply(id, map[string]any{"permissions": p.Permissions, "scope": scope})
			default:
				d.reply(id, map[string]any{"permissions": map[string]any{}})
			}
		})
	case "mcpServer/elicitation/request":
		d.sink.entry("error", "An MCP server asked for input, which Owlbright doesn't support yet. Declined.", "")
		d.reply(id, map[string]any{"action": "decline"})
	default:
		d.w.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "Owlbright doesn't handle " + method}})
	}
}
