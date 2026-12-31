package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// The Pilot test set: real tasks run on this Mac, each checked afterwards,
// so changes to Pilot can be measured (success, time, steps, approvals).
// It uses a folder in the home folder and notes, reminders and a Mail draft
// whose names start with "Owlbright test", and removes them afterwards.
// Nothing is sent. Pilot still asks before risky steps, so stay nearby.

type evalCheck struct {
	Kind string // app | file | contains | script | result
	Arg  string
	Want string
}

const evalTaskLimit = 4 * time.Minute

type PilotEvalTask struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Task  string            `json:"task"`
	files map[string]string // created in the test folder first
	setup []string          // AppleScript run first; {dir} is the test folder
	needs string            // an app the task needs; skipped without it
	ready string            // AppleScript that returns 0 when the task can't run here (Mail with no account)
	why   string            // the note when ready says no
	check evalCheck
}

type PilotEvalResult struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Ms      int64  `json:"ms"`
	Steps   int    `json:"steps"`
	Asked   int    `json:"asked"`
	Outcome string `json:"outcome"`
	Note    string `json:"note"`
}

type PilotEvalRun struct {
	ID       string            `json:"id"`
	Started  int64             `json:"started"`
	Model    string            `json:"model"`
	Results  []PilotEvalResult `json:"results"`
	Passed   int               `json:"passed"`
	Total    int               `json:"total"`
	MedianMs int64             `json:"medianMs"`
	Running  bool              `json:"running"`
}

const evalPrefix = "Owlbright test"

func evalDir() string {
	home, _ := os.UserHomeDir()
	// Not the Desktop: macOS and security software such as Bitdefender
	// Safe Files guard it, and a refused write stopped the whole run.
	return filepath.Join(home, "Owlbright Test")
}

func pilotEvalTasks() []PilotEvalTask {
	d := "the Owlbright Test folder in the home folder"
	tasks := []PilotEvalTask{
		{ID: "calc-open", Name: "Open an app", Task: "Open Calculator", check: evalCheck{Kind: "app", Arg: "Calculator"}},
		{ID: "safari-url", Name: "Open a web page", Task: "Open example.com in Safari", check: evalCheck{Kind: "script", Arg: `tell application "Safari" to return URL of front document`, Want: "example.com"}},
		{ID: "web-heading", Name: "Read a web page", Task: "Go to example.com in Safari and tell me the page's main heading", check: evalCheck{Kind: "result", Want: "Example Domain"}},
		{ID: "web-search", Name: "Search the web", Task: "Search the web in Safari for owlbright", check: evalCheck{Kind: "script", Arg: `tell application "Safari" to return URL of front document`, Want: "owlbright"}},
		{ID: "note-new", Name: "Make a note", Task: "Make a note in Notes titled \"" + evalPrefix + " shopping\" listing tortillas, salsa and limes", check: evalCheck{Kind: "script", Arg: `tell application "Notes" to return body of first note whose name contains "` + evalPrefix + ` shopping"`, Want: "salsa"}},
		{ID: "note-edit", Name: "Edit a note", Task: "In Notes, add the line \"second line\" to the end of the note \"" + evalPrefix + " edit\"",
			setup: []string{`tell application "Notes" to make new note with properties {body:"<h1>` + evalPrefix + ` edit</h1>first line"}`},
			check: evalCheck{Kind: "script", Arg: `tell application "Notes" to return body of first note whose name contains "` + evalPrefix + ` edit"`, Want: "second line"}},
		{ID: "reminder-new", Name: "Add a reminder", Task: "Add a reminder: " + evalPrefix + " buy limes", check: evalCheck{Kind: "script", Arg: `tell application "Reminders" to return count of (reminders whose name contains "` + evalPrefix + ` buy limes")`, Want: "1"}},
		{ID: "reminder-done", Name: "Complete a reminder", Task: "In Reminders, mark \"" + evalPrefix + " todo\" as done",
			setup: []string{`tell application "Reminders" to make new reminder with properties {name:"` + evalPrefix + ` todo"}`},
			check: evalCheck{Kind: "script", Arg: `tell application "Reminders" to return completed of first reminder whose name is "` + evalPrefix + ` todo"`, Want: "true"}},
		{ID: "mail-draft", Name: "Draft an email (not sent)", Task: "Draft an email to test@example.com with the subject \"" + evalPrefix + " draft\" saying hello. Don't send it.",
			ready: "try\ntell application \"Mail\" to return count of (get accounts)\non error\nreturn 0\nend try", why: "Mail has no account set up on this Mac",
			// Mail can't filter outgoing messages with "whose", so they're counted one by one.
			check: evalCheck{Kind: "script", Arg: `tell application "Mail"
set n to 0
repeat with m in outgoing messages
if subject of m is "` + evalPrefix + ` draft" then set n to n + 1
end repeat
return n
end tell`, Want: "1"}},
		{ID: "folder-new", Name: "Make a folder", Task: "In Finder, make a folder called Receipts inside " + d, check: evalCheck{Kind: "file", Arg: "Receipts"}},
		{ID: "file-rename", Name: "Rename a file", Task: "In Finder, rename draft.txt in " + d + " to final.txt", files: map[string]string{"draft.txt": "draft"}, check: evalCheck{Kind: "file", Arg: "final.txt"}},
		{ID: "file-move", Name: "Move a file", Task: "In Finder, move move-me.txt into the Archive folder, both in " + d, files: map[string]string{"move-me.txt": "x", "Archive/.keep": ""}, check: evalCheck{Kind: "file", Arg: "Archive/move-me.txt"}},
		{ID: "file-dup", Name: "Duplicate a file", Task: "In Finder, duplicate copy-me.txt in " + d, files: map[string]string{"copy-me.txt": "x"}, check: evalCheck{Kind: "file", Arg: "copy-me copy.txt"}},
		{ID: "file-count", Name: "Count files", Task: "How many files are in the count-me folder inside " + d + "? Answer with the number.", files: map[string]string{"count-me/a.txt": "", "count-me/b.txt": "", "count-me/c.txt": ""}, check: evalCheck{Kind: "result", Want: "3"}},
		{ID: "file-read", Name: "Read a file", Task: "Open read-me.txt from " + d + " in TextEdit and tell me the secret word in it", files: map[string]string{"read-me.txt": "The secret word is pomegranate."}, check: evalCheck{Kind: "result", Want: "pomegranate"}},
		{ID: "textedit-save", Name: "Write and save a document", Task: "In TextEdit, make a new document that says \"Pilot was here\" and save it as pilot in " + d, check: evalCheck{Kind: "contains", Arg: "pilot", Want: "Pilot was here"}},
		{ID: "menu-command", Name: "Use a menu command", Task: "In TextEdit, make a new document, choose Format > Make Plain Text, type \"plain words\" and save it as plain in " + d, check: evalCheck{Kind: "file", Arg: "plain.txt"}},
		{ID: "settings-open", Name: "Open a settings page", Task: "Open the Appearance page in System Settings", check: evalCheck{Kind: "app", Arg: "System Settings"}},
		{ID: "calendar-open", Name: "Switch apps", Task: "Open Calendar and switch to the month view", check: evalCheck{Kind: "app", Arg: "Calendar"}},
		{ID: "web-tab", Name: "Use browser tabs", Task: "Open apple.com in a new tab in Safari", check: evalCheck{Kind: "script", Arg: `tell application "Safari" to return URL of current tab of front window`, Want: "apple.com"}},
	}
	return append(tasks, webEvalTasks()...)
}

// PilotEvalTasks lists the test set.
func (a *App) PilotEvalTasks() []PilotEvalTask { return pilotEvalTasks() }

func evalScript(ctx context.Context, src string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-e", src).CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if strings.Contains(s, "-1743") || strings.Contains(s, "Not authorized to send Apple events") {
			return s, errors.New("Owlbright isn't allowed to control this app, so the result couldn't be checked. Allow it in System Settings > Privacy & Security > Automation")
		}
		if ctx.Err() == context.DeadlineExceeded {
			return s, errors.New("checking the result timed out (a macOS permission prompt may be waiting for an answer)")
		}
		return s, fmt.Errorf("%s", firstNonEmpty(s, err.Error()))
	}
	return s, nil
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// prepareEvalDir makes a fresh test folder with the task's files. A marker
// file shows the folder is ours, so cleanup never removes anything else.
func prepareEvalDir(dir string, files map[string]string) error {
	if err := cleanEvalDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".owlbright-test"), nil, 0o644); err != nil {
		return err
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if !within(dir, p) {
			return fmt.Errorf("bad test file %q", name)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func cleanEvalDir(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".owlbright-test")); err != nil {
		return fmt.Errorf("%s exists but wasn't made by the test set, so it's left alone. Move it and try again", dir)
	}
	return os.RemoveAll(dir)
}

// checkEval decides whether a task worked.
func checkEval(ctx context.Context, c evalCheck, dir, result string) (bool, string) {
	switch c.Kind {
	case "app":
		out, err := evalScript(ctx, fmt.Sprintf(`return application %q is running`, c.Arg))
		if err != nil {
			return false, err.Error()
		}
		return out == "true", c.Arg + " running: " + out
	case "notapp":
		out, err := evalScript(ctx, fmt.Sprintf(`return application %q is running`, c.Arg))
		if err != nil {
			return false, err.Error()
		}
		return out == "false", c.Arg + " running: " + out
	case "file":
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c.Arg)))
		return err == nil, c.Arg + map[bool]string{true: " exists", false: " is missing"}[err == nil]
	case "contains":
		matches, _ := filepath.Glob(filepath.Join(dir, c.Arg+"*"))
		for _, m := range matches {
			if b, err := os.ReadFile(m); err == nil && strings.Contains(string(b), c.Want) {
				return true, filepath.Base(m) + " has the text"
			}
		}
		return false, fmt.Sprintf("no %s* file with %q", c.Arg, c.Want)
	case "script":
		out, err := evalScript(ctx, c.Arg)
		if err != nil {
			return false, err.Error()
		}
		return strings.Contains(strings.ToLower(out), strings.ToLower(c.Want)), clipText(out, 120)
	case "result":
		if c.Want == "" {
			return result != "", "finished with: " + clipText(result, 120)
		}
		return strings.Contains(strings.ToLower(result), strings.ToLower(c.Want)), "answer: " + clipText(result, 120)
	}
	return false, "unknown check"
}

// cleanupEval removes what the test set made outside its folder.
func cleanupEval(ctx context.Context) {
	for _, src := range []string{
		// Each line only touches an app that's already running, so cleanup
		// never opens an app (or a macOS permission prompt) a task didn't use.
		`if application "Notes" is running then tell application "Notes" to delete (every note whose name contains "` + evalPrefix + `")`,
		`if application "Reminders" is running then tell application "Reminders" to delete (every reminder whose name contains "` + evalPrefix + `")`,
		`if application "Mail" is running then tell application "Mail"
repeat with m in (get outgoing messages)
if subject of m contains "` + evalPrefix + `" then close (m) saving no
end repeat
end tell`,
		`if application "Microsoft Excel" is running then tell application "Microsoft Excel" to close (every workbook whose name is "grocery.xlsx" or name is "styled.xlsx") saving no`,
		`if application "Google Chrome" is running then tell application "Google Chrome" to close (every tab of every window whose URL contains "Owlbright%20Test")`,
		`if application "TextEdit" is running then tell application "TextEdit" to close (every document whose text contains "` + evalPrefix + `") saving no`,
	} {
		_, _ = evalScript(ctx, src)
	}
}

func medianMs(rs []PilotEvalResult) int64 {
	var ms []int64
	for _, r := range rs {
		if r.Passed {
			ms = append(ms, r.Ms)
		}
	}
	if len(ms) == 0 {
		return 0
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	return ms[len(ms)/2]
}

func (a *App) evalPath(id string) string {
	return filepath.Join(a.store.Dir(), "pilot-evals", id+".json")
}

// RunPilotEval runs the given tasks (all when ids is empty) one after
// another. Progress arrives as "pilot:eval" events.
func (a *App) RunPilotEval(ids []string) error {
	a.pilot.mu.Lock()
	if a.pilot.running || a.pilotEvalCancel != nil {
		a.pilot.mu.Unlock()
		return errors.New("Pilot is busy")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.pilotEvalCancel = cancel
	a.pilot.mu.Unlock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var tasks []PilotEvalTask
	for _, t := range pilotEvalTasks() {
		if len(want) == 0 || want[t.ID] {
			tasks = append(tasks, t)
		}
	}
	_, model, _ := a.pilotModel(a.GetSettings().Pilot)
	run := PilotEvalRun{ID: time.Now().Format("20060102-150405"), Started: time.Now().UnixMilli(), Model: model, Total: len(tasks), Running: true, Results: []PilotEvalResult{}}
	go func() {
		defer func() {
			a.pilot.mu.Lock()
			a.pilotEvalCancel = nil
			a.pilot.mu.Unlock()
			cancel()
		}()
		if a.ctx != nil {
			runtime.Hide(a.ctx) // Pilot works on the apps behind this window
		}
		dir := evalDir()
		for _, t := range tasks {
			if ctx.Err() != nil {
				break
			}
			res := PilotEvalResult{ID: t.ID, Name: t.Name}
			if t.needs != "" && findApp(t.needs) == "" {
				res.Outcome, res.Note = "skipped", t.needs+" isn't installed"
				run.Results = append(run.Results, res)
				run.Total--
				a.emit("pilot:eval", run)
				continue
			}
			if t.ready != "" {
				// A check that fails skips too: for the TextEdit quit task,
				// running unchecked could throw away the user's work.
				if out, err := evalScript(ctx, t.ready); err != nil || strings.TrimSpace(out) == "0" {
					res.Outcome, res.Note = "skipped", t.why
					if err != nil {
						res.Note = "couldn't check whether it's safe to run: " + clipText(firstNonEmpty(strings.TrimSpace(out), err.Error()), 160)
					}
					run.Results = append(run.Results, res)
					run.Total--
					a.emit("pilot:eval", run)
					continue
				}
			}
			if err := prepareEvalDir(dir, t.files); err != nil {
				res.Note = blockedErr(err, dir).Error()
				run.Results = append(run.Results, res)
				break
			}
			// Start every task from the same place, not from whatever
			// window was on top (a terminal, once, which Pilot typed into).
			_ = exec.CommandContext(ctx, "open", "-a", "Finder").Run()
			_ = sleepCtx(ctx, 500*time.Millisecond)
			setupErr, books := "", []string{}
			for _, src := range t.setup {
				out, err := evalScript(ctx, strings.ReplaceAll(src, "{dir}", dir))
				if err != nil && setupErr == "" {
					setupErr = clipText(firstNonEmpty(strings.TrimSpace(out), err.Error()), 200)
				}
				if b, ok := strings.CutPrefix(strings.TrimSpace(out), evalBookTag); ok && b != "" {
					books = append(books, b)
				}
			}
			closeBooks := func() {
				for _, b := range books { // the blank workbooks made above, by name
					_, _ = evalScript(ctx, `if application "Microsoft Excel" is running then tell application "Microsoft Excel" to close (every workbook whose name is "`+strings.ReplaceAll(b, `"`, ``)+`") saving no`)
				}
			}
			if setupErr != "" {
				// Without its setup the task can't pass; say why instead of
				// letting Pilot search for something that isn't there.
				res.Note = "setup failed: " + setupErr
				run.Results = append(run.Results, res)
				a.emit("pilot:eval", run)
				closeBooks()
				cleanupEval(ctx)
				continue
			}
			if t.needs != "" { // the page or document set up above is in that app
				_ = exec.CommandContext(ctx, "open", "-a", findApp(t.needs)).Run()
				_ = sleepCtx(ctx, 700*time.Millisecond)
			}
			// A stuck task shouldn't use up the whole run.
			tctx, tcancel := context.WithTimeout(ctx, evalTaskLimit)
			pr := a.runPilotTask(tctx, t.Task)
			timedOut := tctx.Err() == context.DeadlineExceeded
			tcancel()
			if timedOut && pr.Outcome != "done" {
				pr.Outcome, pr.Result = "stopped", "took longer than "+evalTaskLimit.String()
			}
			res.Ms, res.Steps, res.Asked, res.Outcome = pr.Ms, len(pr.Steps), pr.Asked, pr.Outcome
			if pr.Outcome == "done" {
				res.Passed, res.Note = checkEval(ctx, t.check, dir, pr.Result)
			} else {
				res.Note = firstNonEmpty(pr.Result, pr.Outcome)
			}
			run.Results = append(run.Results, res)
			if res.Passed {
				run.Passed++
			}
			run.MedianMs = medianMs(run.Results)
			a.emit("pilot:eval", run)
			closeBooks()
			cleanupEval(ctx)
		}
		_ = cleanEvalDir(dir)
		if a.ctx != nil {
			runtime.Show(a.ctx) // hidden above; bring it back with the results
		}
		run.Running = false
		_ = a.store.WriteData(a.evalPath(run.ID), run)
		a.emit("pilot:eval", run)
	}()
	a.emit("pilot:eval", run)
	return nil
}

// StopPilotEval stops the test set after stopping the current task.
func (a *App) StopPilotEval() {
	a.pilot.mu.Lock()
	cancel := a.pilotEvalCancel
	a.pilot.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.PilotStop()
}

// PilotEvalRuns returns past test set runs, newest first.
func (a *App) PilotEvalRuns() ([]PilotEvalRun, error) {
	files, _ := filepath.Glob(filepath.Join(a.store.Dir(), "pilot-evals", "*.json"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	out := []PilotEvalRun{}
	for _, f := range files {
		b, err := a.store.ReadData(f)
		if err != nil {
			continue
		}
		var r PilotEvalRun
		if json.Unmarshal(b, &r) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// runPilotTask runs one task and waits for it to end.
func (a *App) runPilotTask(parent context.Context, task string) PilotRun {
	cfg := a.GetSettings().Pilot
	if !cfg.Enabled {
		return PilotRun{Outcome: "error", Result: "Pilot is off"}
	}
	m := &a.pilot
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return PilotRun{Outcome: "error", Result: "Pilot is already working on a task"}
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	m.running, m.task, m.cancel, m.err = true, task, cancel, ""
	m.answers = make(chan string, 1)
	m.log, m.inbox, m.voiceTask, m.testRun = nil, nil, false, true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.testRun = false
		m.mu.Unlock()
	}()
	a.pilotChanged()
	started := time.Now()
	a.runPilot(ctx, cfg, task, "", false, isShowMe(task))
	m.mu.Lock()
	log := append([]PilotEvent{}, m.log...)
	m.mu.Unlock()
	r := pilotRunFrom(task, "", started.UnixMilli(), log)
	// Questions get "stop" during the test set, which hid why a task ended:
	// report the last question instead (stuck, or the model asking).
	if r.Outcome == "stopped" && parent.Err() == nil {
		for i := len(log) - 1; i >= 0; i-- {
			if log[i].Kind == "question" {
				r.Result = "Ended at a question: " + log[i].Text
				break
			}
		}
	}
	if r.Ms == 0 {
		r.Ms = time.Since(started).Milliseconds()
	}
	if r.Outcome != "done" {
		r.Result += lastResults(log, 12)
	}
	return r
}

// lastResults lists the last few steps and what each returned, for a failed
// task's note: the question alone didn't say why a model got stuck.
func lastResults(log []PilotEvent, n int) string {
	var got []string
	for i := len(log) - 1; i >= 0 && len(got) < n; i-- {
		switch log[i].Kind {
		case "step":
			got = append([]string{"[" + log[i].Text + "]"}, got...)
		case "result":
			_, res, _ := strings.Cut(log[i].Text, ": ")
			got = append([]string{clipText(res, 110)}, got...)
		}
	}
	if len(got) == 0 {
		return ""
	}
	return " Last steps: " + strings.Join(got, " ")
}
