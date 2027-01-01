package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeAgent plays the agent's side of the pipes.
type fakeAgent struct {
	t     *testing.T
	in    chan map[string]any // what the driver wrote
	out   io.WriteCloser      // what the agent says
	outMu sync.Mutex
}

func newFakeAgent(t *testing.T) (*fakeAgent, io.WriteCloser, io.Reader) {
	toAgentR, toAgentW := io.Pipe()
	fromAgentR, fromAgentW := io.Pipe()
	f := &fakeAgent{t: t, in: make(chan map[string]any, 64), out: fromAgentW}
	go func() {
		sc := bufio.NewScanner(toAgentR)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				f.in <- m
			}
		}
		close(f.in)
	}()
	t.Cleanup(func() { fromAgentW.Close(); toAgentR.Close() })
	return f, toAgentW, fromAgentR
}

func (f *fakeAgent) say(v any) {
	f.outMu.Lock()
	defer f.outMu.Unlock()
	b, _ := json.Marshal(v)
	_, _ = f.out.Write(append(b, '\n'))
}

func (f *fakeAgent) next() map[string]any {
	f.t.Helper()
	select {
	case m, ok := <-f.in:
		if !ok {
			f.t.Fatal("driver closed its input")
		}
		return m
	case <-time.After(5 * time.Second):
		f.t.Fatal("timed out waiting for the driver")
	}
	return nil
}

func codingWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for " + what)
}

// codingTestApp has a project folder inside a fake home folder.
func codingTestApp(t *testing.T, autoEdits bool) (*App, string) {
	home := t.TempDir()
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	oldHome, oldNotify, oldIdle := codingHome, codingNotify, macIdle
	codingHome = func() (string, error) { return home, nil }
	testIdle.Store(0)
	macIdle = func() time.Duration { return time.Duration(testIdle.Load()) }
	t.Cleanup(func() { codingHome, codingNotify, macIdle = oldHome, oldNotify, oldIdle })
	proj := filepath.Join(home, "Projects", "app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t)
	if _, err := a.updateSettings(func(st *Settings) {
		st.Coding.Folders = []string{proj}
		st.Coding.AutoEdits = autoEdits
	}); err != nil {
		t.Fatal(err)
	}
	return a, proj
}

var testIdle atomic.Int64

type notes struct {
	mu   sync.Mutex
	list []string
}

func (n *notes) capture() {
	codingNotify = func(_ *App, title, _, tag string) {
		n.mu.Lock()
		n.list = append(n.list, title+"|"+tag)
		n.mu.Unlock()
	}
}

func (n *notes) has(s string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, x := range n.list {
		if strings.HasPrefix(x, s) {
			return true
		}
	}
	return false
}

func TestCodingClaudeApproval(t *testing.T) {
	a, proj := codingTestApp(t, false)
	var n notes
	n.capture()
	var agent *fakeAgent
	a.coding.starters = map[string]func(codingStart) (codingDriver, error){
		kindClaudeCode: func(cs codingStart) (codingDriver, error) {
			f, w, r := newFakeAgent(t)
			agent = f
			d := newClaudeDriver(w, cs.sink, cs.folder)
			go d.read(r)
			return d, nil
		},
	}
	s, err := a.startCodingFrom(kindClaudeCode, proj, "Add a README", "phone")
	if err != nil {
		t.Fatal(err)
	}
	if m := agent.next(); m["type"] != "control_request" {
		t.Fatalf("want initialize first, got %v", m)
	}
	if m := agent.next(); m["type"] != "user" {
		t.Fatalf("want the task, got %v", m)
	}
	agent.say(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "I'll write it."},
		map[string]any{"type": "tool_use", "name": "Write", "input": map[string]any{"file_path": filepath.Join(proj, "README.md")}},
	}}})
	agent.say(map[string]any{"type": "control_request", "request_id": "r1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Write", "input": map[string]any{"file_path": filepath.Join(proj, "README.md"), "content": "# App"},
		"permission_suggestions": []any{map[string]any{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}}})
	codingWait(t, "the question", func() bool { x, _ := a.CodingSession(s.ID); return x.Ask != nil })
	x, _ := a.CodingSession(s.ID)
	if x.Status != "waiting" || x.Ask.Kind != "edit" || x.Ask.Title != "Create or replace README.md" || !x.Ask.Session {
		t.Fatalf("bad ask: %+v %+v", x.Status, x.Ask)
	}
	if !n.has("Coding agent needs your OK|coding-" + s.ID) {
		t.Fatalf("no notification for a phone session: %v", n.list)
	}
	// A spoken "yes, for all of them" allows for the session.
	if err := a.CodingSend(s.ID, "allow all"); err != nil {
		t.Fatal(err)
	}
	resp := agent.next()
	r := resp["response"].(map[string]any)["response"].(map[string]any)
	if r["behavior"] != "allow" || r["updatedPermissions"] == nil {
		t.Fatalf("want allow with the session rule, got %v", resp)
	}
	// A second question, declined with words.
	agent.say(map[string]any{"type": "control_request", "request_id": "r2", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "rm -rf build"}}})
	codingWait(t, "the second question", func() bool { x, _ := a.CodingSession(s.ID); return x.Ask != nil && x.Ask.Kind == "command" })
	if err := a.CodingSend(s.ID, "use make clean instead"); err != nil {
		t.Fatal(err)
	}
	r = agent.next()["response"].(map[string]any)["response"].(map[string]any)
	if r["behavior"] != "deny" || !strings.Contains(r["message"].(string), "use make clean instead") || r["interrupt"] != false {
		t.Fatalf("want deny with the words, got %v", r)
	}
	// A question with options, answered from the options.
	agent.say(map[string]any{"type": "control_request", "request_id": "r3", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "input": map[string]any{"questions": []any{
			map[string]any{"question": "Which license?", "options": []any{map[string]any{"label": "MIT"}, map[string]any{"label": "Apache"}}}}}}})
	codingWait(t, "the question with options", func() bool { x, _ := a.CodingSession(s.ID); return x.Ask != nil && x.Ask.Kind == "question" })
	x, _ = a.CodingSession(s.ID)
	if len(x.Ask.Options) != 2 || x.Ask.Title != "Which license?" {
		t.Fatalf("bad question: %+v", x.Ask)
	}
	if err := a.CodingAnswer(s.ID, x.Ask.ID, codingAnswer, "MIT"); err != nil {
		t.Fatal(err)
	}
	r = agent.next()["response"].(map[string]any)["response"].(map[string]any)
	ans := r["updatedInput"].(map[string]any)["answers"].(map[string]any)
	if r["behavior"] != "allow" || ans["Which license?"] != "MIT" {
		t.Fatalf("want the answer, got %v", r)
	}
	agent.say(map[string]any{"type": "result", "subtype": "success", "result": "Added README.md."})
	codingWait(t, "idle", func() bool { x, _ := a.CodingSession(s.ID); return x.Status == "idle" })
	if !n.has("Coding agent finished") {
		t.Fatal("no finished notification")
	}
	x, _ = a.CodingSession(s.ID)
	var kinds []string
	for _, e := range x.Log {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); got != "user,text,tool,ask,answer,ask,answer,ask,answer,done" {
		t.Fatalf("log kinds: %s", got)
	}
	// Follow-up goes to the agent as a new message.
	if err := a.CodingSend(s.ID, "now add a license file"); err != nil {
		t.Fatal(err)
	}
	if m := agent.next(); m["type"] != "user" {
		t.Fatalf("want a follow-up, got %v", m)
	}
	// Stop sends an interrupt.
	_ = a.CodingStop(s.ID)
	if m := agent.next(); m["request"].(map[string]any)["subtype"] != "interrupt" {
		t.Fatalf("want an interrupt, got %v", m)
	}
	_ = a.CodingEnd(s.ID)
	if x, _ := a.CodingSession(s.ID); x.Status != "stopped" {
		t.Fatalf("status after end: %s", x.Status)
	}
}

func TestCodingCodexApproval(t *testing.T) {
	a, proj := codingTestApp(t, true)
	var n notes
	n.capture()
	var agent *fakeAgent
	a.coding.starters = map[string]func(codingStart) (codingDriver, error){
		kindCodex: func(cs codingStart) (codingDriver, error) {
			f, w, r := newFakeAgent(t)
			agent = f
			d := newCodexDriver(w, cs.sink, cs.folder, cs.autoEdits)
			go d.read(r)
			return d, nil
		},
	}
	s, err := a.startCodingFrom(kindCodex, proj, "Fix the build", "mac")
	if err != nil {
		t.Fatal(err)
	}
	m := agent.next()
	if m["method"] != "initialize" {
		t.Fatalf("want initialize, got %v", m)
	}
	agent.say(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{}})
	if m = agent.next(); m["method"] != "initialized" {
		t.Fatalf("want initialized, got %v", m)
	}
	m = agent.next()
	p := m["params"].(map[string]any)
	if m["method"] != "thread/start" || p["approvalPolicy"] != "untrusted" || p["sandbox"] != "workspace-write" || p["cwd"] != proj {
		t.Fatalf("bad thread/start: %v", m)
	}
	agent.say(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"thread": map[string]any{"id": "th1"}}})
	m = agent.next()
	if m["method"] != "turn/start" || m["params"].(map[string]any)["threadId"] != "th1" {
		t.Fatalf("want the queued task, got %v", m)
	}
	agent.say(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"turn": map[string]any{"id": "tu1"}}})
	agent.say(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"turn": map[string]any{"id": "tu1"}}})
	// An edit inside the project is accepted without asking (AutoEdits).
	agent.say(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "fileChange", "id": "fc1",
		"changes": []any{map[string]any{"path": filepath.Join(proj, "main.go"), "diff": "@@\n-a\n+b\n"}}}}})
	agent.say(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "item/fileChange/requestApproval", "params": map[string]any{"itemId": "fc1"}})
	m = agent.next()
	if m["id"] != float64(7) || m["result"].(map[string]any)["decision"] != "accept" {
		t.Fatalf("want an automatic accept, got %v", m)
	}
	// An edit outside the project still asks.
	agent.say(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "fileChange", "id": "fc2",
		"changes": []any{map[string]any{"path": "/etc/hosts", "diff": "@@\n+x\n"}}}}})
	agent.say(map[string]any{"jsonrpc": "2.0", "id": "req-8", "method": "item/fileChange/requestApproval", "params": map[string]any{"itemId": "fc2"}})
	codingWait(t, "the edit question", func() bool { x, _ := a.CodingSession(s.ID); return x.Ask != nil })
	x, _ := a.CodingSession(s.ID)
	if x.Ask.Kind != "edit" || !strings.Contains(x.Ask.Detail, "/etc/hosts") {
		t.Fatalf("bad ask: %+v", x.Ask)
	}
	if n.has("Coding agent") {
		t.Fatal("a Mac session notified while the user is at the Mac")
	}
	if err := a.CodingAnswer(s.ID, x.Ask.ID, codingDeny, ""); err != nil {
		t.Fatal(err)
	}
	if m = agent.next(); m["id"] != "req-8" || m["result"].(map[string]any)["decision"] != "decline" {
		t.Fatalf("want decline, got %v", m)
	}
	// A command, declined with words: declined, then the words steer the turn.
	testIdle.Store(int64(time.Hour))
	agent.say(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "item/commandExecution/requestApproval", "params": map[string]any{
		"command": "/bin/bash -lc 'npm publish'", "commandActions": []any{map[string]any{"command": "npm publish"}}}})
	codingWait(t, "the command question", func() bool { x, _ := a.CodingSession(s.ID); return x.Ask != nil })
	x, _ = a.CodingSession(s.ID)
	if x.Ask.Detail != "npm publish" {
		t.Fatalf("command shown as %q", x.Ask.Detail)
	}
	if !n.has("Coding agent needs your OK") {
		t.Fatal("no notification while the Mac is idle")
	}
	if err := a.CodingSend(s.ID, "don't publish, just build"); err != nil {
		t.Fatal(err)
	}
	if m = agent.next(); m["result"].(map[string]any)["decision"] != "decline" {
		t.Fatalf("want decline, got %v", m)
	}
	m = agent.next()
	if m["method"] != "turn/steer" || m["params"].(map[string]any)["expectedTurnId"] != "tu1" {
		t.Fatalf("want the words as a steer, got %v", m)
	}
	agent.say(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "agentMessage", "text": "Built it."}}})
	agent.say(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": "tu1", "status": "completed"}}})
	codingWait(t, "idle", func() bool { x, _ := a.CodingSession(s.ID); return x.Status == "idle" })
	x, _ = a.CodingSession(s.ID)
	// The final reply shows once, as text; the done line doesn't repeat it.
	if last, prev := x.Log[len(x.Log)-1], x.Log[len(x.Log)-2]; last.Kind != "done" || last.Text != "" || prev.Kind != "text" || prev.Text != "Built it." {
		t.Fatalf("last entries: %+v %+v", prev, last)
	}
	// Unknown server requests get an error, not silence.
	agent.say(map[string]any{"jsonrpc": "2.0", "id": 10, "method": "attestation/generate", "params": map[string]any{}})
	if m = agent.next(); m["error"] == nil {
		t.Fatalf("want an error reply, got %v", m)
	}
	_ = a.CodingEnd(s.ID)
}

func TestCodingFolders(t *testing.T) {
	a, proj := codingTestApp(t, false)
	home, _ := codingHome()
	for _, bad := range []string{home, filepath.Join(home, "Library", "x"), filepath.Join(home, ".ssh"), "/tmp", filepath.Join(home, "missing")} {
		if bad != filepath.Join(home, "missing") {
			_ = os.MkdirAll(bad, 0o755)
		}
		if codingFolderOK(bad) == nil {
			t.Errorf("%s accepted as a project", bad)
		}
	}
	if err := codingFolderOK(proj); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, "Projects", "other")
	_ = os.MkdirAll(other, 0o755)
	if _, err := a.startCodingFrom(kindClaudeCode, other, "hi", "phone"); err == nil || !strings.Contains(err.Error(), "add that folder") {
		t.Fatalf("a folder not on the list was accepted: %v", err)
	}
	if got := cleanCodingFolders([]string{" " + proj + "/ ", proj, "", "relative/x"}); len(got) != 1 || got[0] != proj {
		t.Fatalf("cleanCodingFolders: %v", got)
	}
	if !codingInside(proj, []string{filepath.Join(proj, "a.go"), "b/c.go"}) || codingInside(proj, []string{filepath.Join(proj, "../x")}) {
		t.Fatal("codingInside")
	}
}

func TestPhoneCodingGate(t *testing.T) {
	a, _ := codingTestApp(t, false)
	rec := httptest.NewRecorder()
	a.phoneCoding(rec, httptest.NewRequest("GET", "/api/coding", nil), PairedDevice{})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("coding from the phone should be off by default, got %d", rec.Code)
	}
	_, _ = a.updateSettings(func(st *Settings) { st.Phone.AllowCoding = true })
	rec = httptest.NewRecorder()
	a.phoneCoding(rec, httptest.NewRequest("GET", "/api/coding", nil), PairedDevice{})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"folders"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

// TestCodingLive runs the real Claude Code and Codex on a tiny task in a
// scratch folder: OWLBRIGHT_CODING_LIVE=1 go test -run TestCodingLive -v .
// It uses the signed-in plans. Approvals are answered by the test.
func TestCodingLive(t *testing.T) {
	if os.Getenv("OWLBRIGHT_CODING_LIVE") == "" {
		t.Skip("set OWLBRIGHT_CODING_LIVE=1 to run the real agents")
	}
	for _, agent := range []string{kindClaudeCode, kindCodex} {
		t.Run(agent, func(t *testing.T) {
			if cliLookPath(cliBinaryName(agent)) == "" {
				t.Skip("not installed")
			}
			a, proj := codingTestApp(t, false)
			s, err := a.startCodingFrom(agent, proj, "Create a file named hello.txt containing the word hi. Then run the shell command `touch done.flag`. Then stop.", "mac")
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(3 * time.Minute)
			asked := 0
			for time.Now().Before(deadline) {
				x, _ := a.CodingSession(s.ID)
				if x.Ask != nil {
					asked++
					t.Logf("ask: %s | %s", x.Ask.Title, firstLine(x.Ask.Detail))
					_ = a.CodingAnswer(s.ID, x.Ask.ID, codingAllow, "")
				}
				if x.Status == "idle" || x.Status == "error" {
					for _, e := range x.Log {
						t.Logf("%s: %s", e.Kind, firstLine(e.Text))
					}
					if x.Status == "error" {
						t.Fatal(x.Error)
					}
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			_ = a.CodingEnd(s.ID)
			b, err := os.ReadFile(filepath.Join(proj, "hello.txt"))
			if err != nil || !strings.Contains(string(b), "hi") {
				t.Fatalf("hello.txt: %q %v", b, err)
			}
			if _, err := os.Stat(filepath.Join(proj, "done.flag")); err != nil {
				t.Fatal("done.flag missing")
			}
			if asked == 0 {
				t.Fatal("the agent never asked, so approvals weren't exercised")
			}
		})
	}
}
