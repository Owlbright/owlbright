package main

// Coding agents: Owlbright runs the user's own Claude Code or Codex in a
// project folder they chose, shows what the agent does, and passes its
// approval questions to the Mac window and the paired phone (with a
// notification when the user is away). The agents keep their own sign-in,
// settings and history; Owlbright only answers their questions.
//
// Both agents have a channel for a host program to answer permission
// prompts: Claude Code's stream-json control messages (--permission-prompt-tool
// stdio, the same channel its SDKs use) and Codex's app server (JSON-RPC over
// stdio, the channel its editor extensions use). coding_claude.go and
// coding_codex.go speak them.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// CodingEntry is one line of a session's log.
type CodingEntry struct {
	Kind   string `json:"kind"` // user, text, tool, ask, answer, error, done
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	At     int64  `json:"at"`
}

// CodingAsk is a question the agent is waiting on.
type CodingAsk struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // command, edit, tool, question, permission
	Title   string   `json:"title"`
	Detail  string   `json:"detail,omitempty"`
	Options []string `json:"options,omitempty"` // for questions
	// Session is true when "allow for the rest of this session" applies.
	Session bool `json:"session"`
}

// CodingSession is what the Mac window and the phone show.
type CodingSession struct {
	ID      string        `json:"id"`
	Agent   string        `json:"agent"` // claude-code or codex
	Folder  string        `json:"folder"`
	Title   string        `json:"title"`
	Status  string        `json:"status"` // starting, working, waiting, idle, stopped, error
	Source  string        `json:"source"` // mac or phone
	Error   string        `json:"error,omitempty"`
	Started int64         `json:"started"`
	Updated int64         `json:"updated"`
	Log     []CodingEntry `json:"log"`
	Ask     *CodingAsk    `json:"ask,omitempty"`
}

// Answers to a CodingAsk.
const (
	codingAllow        = "allow"
	codingAllowSession = "allow_session"
	codingDeny         = "deny"
	codingStop         = "stop"
	codingAnswer       = "answer" // a reply to a question, in text
)

const (
	codingMaxLive  = 4
	codingMaxLog   = 300
	codingMaxText  = 4000
	codingMaxKept  = 12 // finished sessions kept in the list
	codingIdleAway = 2 * time.Minute
)

// codingDriver is one running agent.
type codingDriver interface {
	send(text string) error // a new task or a follow-up
	interrupt()             // stop the current turn
	close()                 // end the agent
}

type codingRun struct {
	s     CodingSession
	drv   codingDriver
	reply func(decision, text string)
	auto  bool // AutoEdits when the session started
}

type codingManager struct {
	mu   sync.Mutex
	runs map[string]*codingRun
	// starters are swapped in tests.
	starters map[string]func(ctx codingStart) (codingDriver, error)
}

// codingStart is what a driver needs to start.
type codingStart struct {
	bin       string
	folder    string
	autoEdits bool
	sink      codingSink
}

// codingSink is how a driver reports back.
type codingSink struct {
	a  *App
	id string
}

func newCodingID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// ---- folders ----

// cleanCodingFolders keeps absolute, unique folder paths.
func cleanCodingFolders(in []string) []string {
	var out []string
	for _, f := range in {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		f = filepath.Clean(expandHome(f))
		if !filepath.IsAbs(f) || slices.Contains(out, f) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// codingFolderOK checks that a folder can be a project: an existing folder
// inside the home folder, not the home folder itself, not Library and not a
// hidden folder (where keys and settings live).
func codingFolderOK(dir string) error {
	home, err := codingHome()
	if err != nil {
		return err
	}
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if realHome, err := filepath.EvalSymlinks(home); err == nil {
		home = realHome
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return errors.New("pick a folder inside your home folder (not the home folder itself)")
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return errors.New("hidden folders can't be projects")
		}
	}
	if first := strings.Split(rel, string(filepath.Separator))[0]; first == "Library" {
		return errors.New("folders in Library can't be projects")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return errors.New("that folder doesn't exist")
	}
	return nil
}

// AddCodingFolder shows a folder picker and adds the folder to the projects
// coding agents may work in.
func (a *App) AddCodingFolder() (string, error) {
	p, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Choose a project folder"})
	if err != nil || p == "" {
		return "", err
	}
	if err := codingFolderOK(p); err != nil {
		return "", err
	}
	p = filepath.Clean(p)
	_, err = a.updateSettings(func(st *Settings) {
		if !slices.Contains(st.Coding.Folders, p) {
			st.Coding.Folders = append(slices.Clone(st.Coding.Folders), p)
		}
	})
	return p, err
}

// RemoveCodingFolder takes a folder off the project list.
func (a *App) RemoveCodingFolder(p string) error {
	_, err := a.updateSettings(func(st *Settings) {
		st.Coding.Folders = slices.DeleteFunc(slices.Clone(st.Coding.Folders), func(f string) bool { return f == p })
	})
	return err
}

// ---- agents ----

// CodingAgents lists the coding agents installed on this Mac (no sign-in
// check, so it's quick).
func (a *App) CodingAgents() []string {
	var out []string
	for _, k := range []string{kindClaudeCode, kindCodex} {
		if cliLookPath(cliBinaryName(k)) != "" {
			out = append(out, k)
		}
	}
	return out
}

func codingAgentName(kind string) string {
	if kind == kindCodex {
		return "Codex"
	}
	return "Claude Code"
}

func (m *codingManager) starter(agent string) func(codingStart) (codingDriver, error) {
	if f := m.starters[agent]; f != nil {
		return f
	}
	switch agent {
	case kindClaudeCode:
		return startClaudeCoding
	case kindCodex:
		return startCodexCoding
	}
	return nil
}

// StartCoding starts an agent in a project folder with a first task.
func (a *App) StartCoding(agent, folder, prompt string) (CodingSession, error) {
	return a.startCodingFrom(agent, folder, prompt, "mac")
}

func (a *App) startCodingFrom(agent, folder, prompt, source string) (CodingSession, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return CodingSession{}, errors.New("say what the agent should do")
	}
	st := a.GetSettings()
	folder = filepath.Clean(expandHome(strings.TrimSpace(folder)))
	if !slices.Contains(st.Coding.Folders, folder) {
		return CodingSession{}, errors.New("add that folder to your projects on the Mac first (Settings → Coding)")
	}
	if err := codingFolderOK(folder); err != nil {
		return CodingSession{}, err
	}
	m := &a.coding
	start := m.starter(agent)
	if start == nil {
		return CodingSession{}, fmt.Errorf("unknown coding agent %q", agent)
	}
	bin := ""
	if m.starters[agent] == nil {
		if bin = cliLookPath(cliBinaryName(agent)); bin == "" {
			return CodingSession{}, fmt.Errorf("%s isn't installed on this Mac", codingAgentName(agent))
		}
	}
	m.mu.Lock()
	if m.runs == nil {
		m.runs = map[string]*codingRun{}
	}
	live := 0
	for _, r := range m.runs {
		if r.drv != nil {
			live++
		}
	}
	if live >= codingMaxLive {
		m.mu.Unlock()
		return CodingSession{}, fmt.Errorf("%d agents are already running. Stop one first", codingMaxLive)
	}
	now := time.Now().UnixMilli()
	id := newCodingID()
	run := &codingRun{auto: st.Coding.AutoEdits, s: CodingSession{ID: id, Agent: agent, Folder: folder, Title: clip(firstLine(prompt), 80),
		Status: "starting", Source: source, Started: now, Updated: now}}
	m.runs[id] = run
	m.trimLocked()
	m.mu.Unlock()

	sink := codingSink{a: a, id: id}
	drv, err := start(codingStart{bin: bin, folder: folder, autoEdits: st.Coding.AutoEdits, sink: sink})
	if err != nil {
		sink.fail(err.Error())
		return a.codingGet(id), err
	}
	m.mu.Lock()
	if run.s.Status == "starting" {
		run.drv = drv
	} else {
		// It ended while starting.
		m.mu.Unlock()
		drv.close()
		return a.codingGet(id), errors.New(run.s.Error)
	}
	m.mu.Unlock()
	sink.entry("user", prompt, "")
	sink.status("working")
	if err := drv.send(prompt); err != nil {
		sink.fail(err.Error())
		return a.codingGet(id), err
	}
	return a.codingGet(id), nil
}

// trimLocked drops the oldest finished sessions beyond codingMaxKept.
func (m *codingManager) trimLocked() {
	var done []*codingRun
	for _, r := range m.runs {
		if r.drv == nil && r.s.Status != "starting" {
			done = append(done, r)
		}
	}
	if len(done) <= codingMaxKept {
		return
	}
	slices.SortFunc(done, func(x, y *codingRun) int { return int(x.s.Updated - y.s.Updated) })
	for _, r := range done[:len(done)-codingMaxKept] {
		delete(m.runs, r.s.ID)
	}
}

// CodingSessions lists sessions, newest first, without their logs.
func (a *App) CodingSessions() []CodingSession {
	m := &a.coding
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []CodingSession{}
	for _, r := range m.runs {
		s := r.s
		s.Log = nil
		if n := len(r.s.Log); n > 0 {
			s.Log = []CodingEntry{r.s.Log[n-1]}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y CodingSession) int { return int(y.Started - x.Started) })
	return out
}

// CodingSession returns one session with its log.
func (a *App) CodingSession(id string) (CodingSession, error) {
	m := &a.coding
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[id]
	if r == nil {
		return CodingSession{}, errors.New("that session is gone")
	}
	s := r.s
	s.Log = slices.Clone(r.s.Log)
	return s, nil
}

func (a *App) codingGet(id string) CodingSession {
	s, _ := a.CodingSession(id)
	return s
}

// CodingSend sends a follow-up. While the agent waits on a question, the
// text answers it: yes/no words approve or decline, anything else declines
// the step and passes the text on as an instruction.
func (a *App) CodingSend(id, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("type a message")
	}
	m := &a.coding
	m.mu.Lock()
	r := m.runs[id]
	if r == nil {
		m.mu.Unlock()
		return errors.New("that session is gone")
	}
	drv, ask := r.drv, r.s.Ask
	m.mu.Unlock()
	if drv == nil {
		return errors.New("this session has ended. Start a new one")
	}
	if ask != nil {
		if ask.Kind == "question" {
			return a.CodingAnswer(id, ask.ID, codingAnswer, text)
		}
		switch {
		case allRe.MatchString(text):
			return a.CodingAnswer(id, ask.ID, codingAllowSession, "")
		case yesRe.MatchString(text):
			return a.CodingAnswer(id, ask.ID, codingAllow, "")
		case stopRe.MatchString(text):
			return a.CodingAnswer(id, ask.ID, codingStop, "")
		case noRe.MatchString(text) && len(strings.Fields(text)) <= 2:
			return a.CodingAnswer(id, ask.ID, codingDeny, "")
		default:
			// "No, use make instead": decline and pass the words on.
			return a.CodingAnswer(id, ask.ID, codingDeny, text)
		}
	}
	if stopRe.MatchString(text) {
		drv.interrupt()
		return nil
	}
	sink := codingSink{a: a, id: id}
	sink.entry("user", text, "")
	sink.status("working")
	return drv.send(text)
}

// CodingAnswer answers the question the agent is waiting on.
func (a *App) CodingAnswer(id, askID, decision, text string) error {
	m := &a.coding
	m.mu.Lock()
	r := m.runs[id]
	if r == nil || r.s.Ask == nil || r.s.Ask.ID != askID || r.reply == nil {
		m.mu.Unlock()
		return errors.New("that question was already answered")
	}
	reply, ask, drv := r.reply, r.s.Ask, r.drv
	r.reply, r.s.Ask = nil, nil
	r.s.Status = "working"
	m.mu.Unlock()
	label := map[string]string{codingAllow: "Allowed", codingAllowSession: "Allowed for this session", codingDeny: "Declined", codingStop: "Stopped"}[decision]
	if decision == codingAnswer {
		label = "Answered: " + clip(text, 200)
	} else if decision == codingDeny && text != "" {
		label = "Declined: " + clip(text, 200)
	}
	if label == "" {
		decision, label = codingDeny, "Declined"
	}
	codingSink{a: a, id: id}.entry("answer", label, ask.Title)
	reply(decision, text)
	if decision == codingStop && drv != nil {
		drv.interrupt()
	}
	return nil
}

// CodingStop stops the agent's current work; the session can take a new task.
func (a *App) CodingStop(id string) error {
	m := &a.coding
	m.mu.Lock()
	r := m.runs[id]
	if r == nil || r.drv == nil {
		m.mu.Unlock()
		return nil
	}
	drv, reply := r.drv, r.reply
	r.reply, r.s.Ask = nil, nil
	m.mu.Unlock()
	if reply != nil {
		reply(codingStop, "")
	}
	drv.interrupt()
	return nil
}

// CodingEnd ends the agent and keeps the session in the list.
func (a *App) CodingEnd(id string) error {
	m := &a.coding
	m.mu.Lock()
	r := m.runs[id]
	if r == nil {
		m.mu.Unlock()
		return nil
	}
	drv := r.drv
	r.drv, r.reply, r.s.Ask = nil, nil, nil
	if r.s.Status != "error" {
		r.s.Status = "stopped"
	}
	r.s.Updated = time.Now().UnixMilli()
	m.mu.Unlock()
	if drv != nil {
		drv.close()
	}
	a.emit("coding:update", id)
	return nil
}

// CodingRemove ends a session and takes it off the list.
func (a *App) CodingRemove(id string) error {
	_ = a.CodingEnd(id)
	m := &a.coding
	m.mu.Lock()
	delete(m.runs, id)
	m.mu.Unlock()
	a.emit("coding:update", id)
	return nil
}

func (a *App) closeCoding() {
	m := &a.coding
	m.mu.Lock()
	var ids []string
	for id := range m.runs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = a.CodingEnd(id)
	}
}

// ---- sink ----

func (k codingSink) update(fn func(r *codingRun)) {
	m := &k.a.coding
	m.mu.Lock()
	r := m.runs[k.id]
	if r != nil {
		fn(r)
		r.s.Updated = time.Now().UnixMilli()
	}
	m.mu.Unlock()
	if r != nil {
		k.a.emit("coding:update", k.id)
	}
}

func (k codingSink) entry(kind, text, detail string) {
	text = strings.TrimSpace(text)
	if text == "" && detail == "" {
		return
	}
	k.update(func(r *codingRun) {
		r.s.Log = append(r.s.Log, CodingEntry{Kind: kind, Text: clip(text, codingMaxText), Detail: clip(detail, codingMaxText), At: time.Now().UnixMilli()})
		if n := len(r.s.Log); n > codingMaxLog {
			r.s.Log = slices.Clone(r.s.Log[n-codingMaxLog:])
		}
	})
}

func (k codingSink) status(s string) {
	k.update(func(r *codingRun) {
		if r.s.Status != "stopped" && r.s.Status != "error" {
			r.s.Status = s
		}
	})
}

// autoEdits reports whether edits inside the project are allowed without
// asking for this session.
func (k codingSink) autoEdits() bool {
	m := &k.a.coding
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[k.id]
	return r != nil && r.auto
}

// ask shows a question and calls reply once with the answer.
func (k codingSink) ask(q CodingAsk, reply func(decision, text string)) {
	q.ID = newCodingID()
	q.Title = clip(q.Title, 300)
	q.Detail = clip(q.Detail, codingMaxText)
	var source, agent string
	var once sync.Once
	wrapped := func(d, t string) { once.Do(func() { reply(d, t) }) }
	found := false
	k.update(func(r *codingRun) {
		found = true
		if r.reply != nil {
			// A newer question replaces an unanswered one.
			r.reply(codingDeny, "")
		}
		r.s.Ask, r.reply = &q, wrapped
		r.s.Status = "waiting"
		r.s.Log = append(r.s.Log, CodingEntry{Kind: "ask", Text: q.Title, Detail: clip(q.Detail, 600), At: time.Now().UnixMilli()})
		source, agent = r.s.Source, r.s.Agent
	})
	if !found {
		wrapped(codingDeny, "")
		return
	}
	if k.notifies(source) {
		title, body := "Coding agent needs your OK", "Tap to see what it wants to do."
		if q.Kind == "question" {
			title, body = "Coding agent has a question", "Tap to answer."
		}
		_ = agent
		codingNotify(k.a, title, body, "coding-"+k.id)
	}
}

// turnDone marks the end of a turn; the agent waits for a follow-up.
func (k codingSink) turnDone(result, errText string) {
	var source string
	k.update(func(r *codingRun) {
		if r.reply != nil {
			r.reply(codingDeny, "")
		}
		r.reply, r.s.Ask = nil, nil
		if errText != "" {
			r.s.Log = append(r.s.Log, CodingEntry{Kind: "error", Text: clip(errText, codingMaxText), At: time.Now().UnixMilli()})
		} else {
			// The final reply is usually the last text already shown.
			text := strings.TrimSpace(result)
			if n := len(r.s.Log); n > 0 && r.s.Log[n-1].Kind == "text" && strings.TrimSpace(r.s.Log[n-1].Text) == clip(text, codingMaxText) {
				text = ""
			}
			r.s.Log = append(r.s.Log, CodingEntry{Kind: "done", Text: clip(text, 600), At: time.Now().UnixMilli()})
		}
		if r.s.Status != "stopped" && r.s.Status != "error" {
			r.s.Status = "idle"
		}
		source = r.s.Source
	})
	if k.notifies(source) {
		if errText != "" {
			codingNotify(k.a, "Coding agent ran into a problem", "Tap to see what happened.", "coding-"+k.id)
		} else {
			codingNotify(k.a, "Coding agent finished", "Tap to see the result.", "coding-"+k.id)
		}
	}
}

// fail ends the session with an error (the agent quit or couldn't start).
func (k codingSink) fail(msg string) {
	var drv codingDriver
	var source string
	k.update(func(r *codingRun) {
		if r.reply != nil {
			r.reply(codingDeny, "")
		}
		drv = r.drv
		r.drv, r.reply, r.s.Ask = nil, nil, nil
		if r.s.Status == "stopped" {
			return
		}
		r.s.Status, r.s.Error = "error", clip(msg, 600)
		r.s.Log = append(r.s.Log, CodingEntry{Kind: "error", Text: clip(msg, codingMaxText), At: time.Now().UnixMilli()})
		source = r.s.Source
	})
	if drv != nil {
		go drv.close()
	}
	if source != "" && k.notifies(source) {
		codingNotify(k.a, "Coding agent ran into a problem", "Tap to see what happened.", "coding-"+k.id)
	}
}

// notifies reports whether to notify the phone: sessions started from the
// phone, or any session while nobody has touched the Mac for a while.
func (k codingSink) notifies(source string) bool {
	if source == "phone" {
		return true
	}
	return macIdle() >= codingIdleAway
}

// codingHome and codingNotify are swapped in tests.
var codingHome = os.UserHomeDir

var codingNotify = func(a *App, title, body, tag string) { a.phoneNotify(title, body, tag) }

var hidIdleRe = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

// macIdle is how long since the last keyboard or mouse input. Swapped in tests.
var macIdle = func() time.Duration {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-c", "IOHIDSystem", "-d", "4").Output()
	if err != nil {
		return 0
	}
	m := hidIdleRe.FindSubmatch(out)
	if m == nil {
		return 0
	}
	ns, _ := strconv.ParseInt(string(m[1]), 10, 64)
	return time.Duration(ns)
}

// codingInside reports whether every path is inside the folder.
func codingInside(folder string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(folder, p)
		}
		rel, err := filepath.Rel(folder, filepath.Clean(p))
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return false
		}
	}
	return true
}

// codingToolLine turns a tool call into one readable line.
func codingToolLine(name string, in map[string]any) string {
	str := func(k string) string { s, _ := in[k].(string); return s }
	switch name {
	case "Bash":
		return "Run: " + firstLine(str("command"))
	case "Read":
		return "Read " + filepath.Base(str("file_path"))
	case "Write":
		return "Write " + filepath.Base(str("file_path"))
	case "Edit", "MultiEdit":
		return "Edit " + filepath.Base(str("file_path"))
	case "Grep":
		return "Search for " + str("pattern")
	case "Glob":
		return "Find files " + str("pattern")
	case "WebFetch":
		return "Fetch " + str("url")
	case "WebSearch":
		return "Search the web for " + str("query")
	case "TodoWrite", "TaskCreate", "TaskUpdate":
		return "Update the plan"
	}
	return name
}

// cancelAsk takes a question off screen that the agent withdrew.
func (k codingSink) cancelAsk() {
	k.update(func(r *codingRun) {
		if r.s.Ask != nil {
			r.s.Ask, r.reply = nil, nil
			if r.s.Status == "waiting" {
				r.s.Status = "working"
			}
		}
	})
}
