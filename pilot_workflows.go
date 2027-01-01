package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Saved workflows: the actions of a finished task, kept so they can run
// again without the model. Each step finds its element again by role and
// label, waits for its expected text, and hands over to the model when a
// step can't be done as recorded. Saved encrypted like the history.

// PilotWorkflow is a saved sequence of actions.
type PilotWorkflow struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Task    string        `json:"task"` // what the user first asked
	Created int64         `json:"created"`
	Steps   []PilotAction `json:"steps"`
	// Placeholders are the {names} in the steps' text, filled in each run.
	Placeholders []string `json:"placeholders"`
}

var pilotWorkflowsMu sync.Mutex

func (a *App) pilotWorkflowsPath() string {
	return filepath.Join(a.store.Dir(), "pilot-workflows.json")
}

// PilotWorkflows returns the saved workflows, by name.
func (a *App) PilotWorkflows() ([]PilotWorkflow, error) {
	if a.store == nil {
		return []PilotWorkflow{}, nil
	}
	b, err := a.store.ReadData(a.pilotWorkflowsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []PilotWorkflow{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []PilotWorkflow
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PilotWorkflow{}
	}
	return out, nil
}

func (a *App) writeWorkflows(list []PilotWorkflow) error {
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	if err := a.store.WriteData(a.pilotWorkflowsPath(), list); err != nil {
		return err
	}
	a.emit("pilot:workflows", list)
	return nil
}

// PilotSaveWorkflow saves the actions of a finished run under a name.
func (a *App) PilotSaveWorkflow(runID, name string) (PilotWorkflow, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PilotWorkflow{}, errors.New("give the workflow a name")
	}
	runs, err := a.PilotHistory()
	if err != nil {
		return PilotWorkflow{}, err
	}
	var run *PilotRun
	for i := range runs {
		if runs[i].ID == runID {
			run = &runs[i]
		}
	}
	if run == nil {
		return PilotWorkflow{}, errors.New("that run isn't in the history any more")
	}
	if run.Outcome != "done" {
		return PilotWorkflow{}, errors.New("only finished runs can be saved as a workflow")
	}
	if len(run.Actions) == 0 {
		return PilotWorkflow{}, errors.New("this run has no actions that can be repeated")
	}
	wf := PilotWorkflow{ID: newID(), Name: name, Task: run.Task, Created: time.Now().UnixMilli(), Steps: run.Actions}
	wf.Placeholders = workflowPlaceholders(wf.Steps)
	pilotWorkflowsMu.Lock()
	defer pilotWorkflowsMu.Unlock()
	list, err := a.PilotWorkflows()
	if err != nil {
		list = nil
	}
	for _, w := range list {
		if strings.EqualFold(w.Name, name) {
			return PilotWorkflow{}, fmt.Errorf("there is already a workflow called %q", w.Name)
		}
	}
	list = append(list, wf)
	return wf, a.writeWorkflows(list)
}

// PilotUpdateWorkflow saves changes to a workflow: its name, a step's text
// (with {placeholders}) or a step's expected text, or removed steps.
func (a *App) PilotUpdateWorkflow(wf PilotWorkflow) (PilotWorkflow, error) {
	if strings.TrimSpace(wf.Name) == "" {
		return PilotWorkflow{}, errors.New("give the workflow a name")
	}
	for _, s := range wf.Steps {
		if !replayable[s.Tool] {
			return PilotWorkflow{}, fmt.Errorf("a workflow can't run %q", s.Tool)
		}
		if len(s.Args) > 0 && !json.Valid(s.Args) {
			return PilotWorkflow{}, errors.New("a step's arguments aren't valid")
		}
	}
	wf.Placeholders = workflowPlaceholders(wf.Steps)
	pilotWorkflowsMu.Lock()
	defer pilotWorkflowsMu.Unlock()
	list, err := a.PilotWorkflows()
	if err != nil {
		return PilotWorkflow{}, err
	}
	found := false
	for i := range list {
		if list[i].ID == wf.ID {
			wf.Created = list[i].Created
			list[i] = wf
			found = true
		} else if strings.EqualFold(list[i].Name, wf.Name) {
			return PilotWorkflow{}, fmt.Errorf("there is already a workflow called %q", list[i].Name)
		}
	}
	if !found {
		return PilotWorkflow{}, errors.New("that workflow no longer exists")
	}
	return wf, a.writeWorkflows(list)
}

// PilotDeleteWorkflow removes a workflow.
func (a *App) PilotDeleteWorkflow(id string) error {
	pilotWorkflowsMu.Lock()
	defer pilotWorkflowsMu.Unlock()
	list, err := a.PilotWorkflows()
	if err != nil {
		return err
	}
	out := list[:0]
	for _, w := range list {
		if w.ID != id {
			out = append(out, w)
		}
	}
	return a.writeWorkflows(out)
}

// PilotRunWorkflow runs a saved workflow with values for its placeholders.
func (a *App) PilotRunWorkflow(id string, values map[string]string) error {
	list, err := a.PilotWorkflows()
	if err != nil {
		return err
	}
	for _, w := range list {
		if w.ID == id {
			a.pilot.mu.Lock()
			a.pilot.replay = &workflowRun{wf: w, values: values}
			a.pilot.mu.Unlock()
			err := a.startPilot("run workflow "+w.Name, true, false)
			if err != nil {
				a.pilot.mu.Lock()
				a.pilot.replay = nil
				a.pilot.mu.Unlock()
			}
			return err
		}
	}
	return errors.New("that workflow no longer exists")
}

type workflowRun struct {
	wf     PilotWorkflow
	values map[string]string
}

var placeholderRe = regexp.MustCompile(`\{([A-Za-z][\w ]{0,30})\}`)

func workflowPlaceholders(steps []PilotAction) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range steps {
		for _, m := range placeholderRe.FindAllStringSubmatch(string(s.Args), -1) {
			k := strings.TrimSpace(m[1])
			if !seen[strings.ToLower(k)] {
				seen[strings.ToLower(k)] = true
				out = append(out, k)
			}
		}
	}
	return out
}

// runWorkflowRe also takes "lance le workflow X avec ...", "ejecuta el flujo
// X con ...", "executa o fluxo X com ...", "esegui il flusso X con ..." and
// "starte den Workflow X mit ...".
var runWorkflowRe = regexp.MustCompile(`(?i)^\s*(?:(?:please|por favor|per favore|bitte)\s+)?` +
	`(?:run|replay|do|start|lance|lancer|exécute|exécuter|rejoue|ejecuta|lanza|inicia|executa|execute|roda|rode|esegui|avvia|lancia|starte|führe)\s+` +
	`(?:the\s+|my\s+|le\s+|mon\s+|el\s+|mi\s+|o\s+|meu\s+|il\s+|mio\s+|den\s+|meinen\s+)?` +
	`(?:(?:workflow|flujo(?:\s+de\s+trabajo)?|fluxo(?:\s+de\s+trabalho)?|flusso(?:\s+di\s+lavoro)?)\s+(.+?)|(.+?)\s+workflow)` +
	`(?:\s+(?:with|avec|con|com|mit)\s+(.+?))?(?:\s+aus)?\s*[.!]?\s*$`)

// workflowIsRe splits "amount is 40" in the six languages.
var workflowIsRe = regexp.MustCompile(`(?i)^(.+?)\s+(?:is|est|es|é|è|ist)\s+(.+)$`)

// matchWorkflow finds the workflow a typed or spoken request names, like
// "run workflow invoice with client = Acme".
func matchWorkflow(task string, list []PilotWorkflow) (PilotWorkflow, map[string]string, bool) {
	m := runWorkflowRe.FindStringSubmatch(task)
	if m == nil {
		return PilotWorkflow{}, nil, false
	}
	name := strings.Trim(strings.TrimSpace(m[1]+m[2]), `"'“”`)
	var hit *PilotWorkflow
	for i := range list {
		if strings.EqualFold(list[i].Name, name) {
			hit = &list[i]
			break
		}
	}
	if hit == nil {
		for i := range list {
			if strings.Contains(strings.ToLower(list[i].Name), strings.ToLower(name)) {
				hit = &list[i]
				break
			}
		}
	}
	if hit == nil {
		return PilotWorkflow{}, nil, false
	}
	vals := map[string]string{}
	for _, part := range strings.Split(m[3], ",") {
		part = strings.TrimSpace(part)
		for _, and := range []string{"and ", "et ", "y ", "e ", "und "} {
			part = strings.TrimSpace(strings.TrimPrefix(part, and))
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			if m := workflowIsRe.FindStringSubmatch(part); m != nil {
				k, v, ok = m[1], m[2], true
			}
		}
		if ok && strings.TrimSpace(k) != "" {
			vals[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return *hit, vals, true
}

// errReplayHandOver means a step couldn't be done as recorded; the model
// carries on from there.
type errReplayHandOver struct {
	done int
	step string
	why  string
}

func (e *errReplayHandOver) Error() string { return "step " + e.step + ": " + e.why }

// fillPlaceholders puts values into {name} in every string of the args.
func fillPlaceholders(raw json.RawMessage, values map[string]string) json.RawMessage {
	if len(values) == 0 {
		return raw
	}
	s := placeholderRe.ReplaceAllStringFunc(string(raw), func(m string) string {
		k := strings.ToLower(strings.TrimSpace(m[1 : len(m)-1]))
		if v, ok := values[k]; ok {
			b, _ := json.Marshal(v)
			return string(b[1 : len(b)-1]) // escaped for inside a JSON string
		}
		return m
	})
	return json.RawMessage(s)
}

// findTarget finds an element by role and label in the current tree.
func (g *pilotAgent) findTarget(t *PilotTarget) (int, bool) {
	if g.tree == nil || t == nil || strings.TrimSpace(t.Label) == "" {
		return 0, false
	}
	want := strings.ToLower(strings.TrimSpace(t.Label))
	label := func(n pilotNode) string {
		l := n.Label
		if l == "" {
			l = n.Placeholder
		}
		if l == "" && n.Role != "text field" && n.Role != "text area" {
			l = n.Value
		}
		return strings.ToLower(strings.TrimSpace(l))
	}
	for _, pass := range []int{0, 1, 2} {
		for _, n := range g.tree.Nodes {
			if n.Disabled {
				continue
			}
			l := label(n)
			switch pass {
			case 0:
				if l == want && n.Role == t.Role {
					return n.ID, true
				}
			case 1:
				if l == want {
					return n.ID, true
				}
			case 2:
				if len(want) >= 4 && strings.Contains(l, want) && n.Role == t.Role {
					return n.ID, true
				}
			}
		}
	}
	return 0, false
}

// replay runs a workflow's steps. On a step that can't be done as recorded
// it returns errReplayHandOver.
func (g *pilotAgent) replay(ctx context.Context, wf PilotWorkflow, values map[string]string) (string, error) {
	vals := map[string]string{}
	for k, v := range values {
		vals[strings.ToLower(strings.TrimSpace(k))] = v
	}
	for _, p := range wf.Placeholders {
		k := strings.ToLower(p)
		if _, ok := vals[k]; ok {
			continue
		}
		q := fmt.Sprintf("The workflow \"%s\" needs a value for %s. What should I use?", wf.Name, p)
		g.emit("question", q, 0, "")
		ans, err := g.askUser(ctx, q)
		if err != nil || stopWordRe.MatchString(strings.TrimSpace(ans)) {
			return "", errPilotStopped
		}
		vals[k] = strings.TrimSpace(ans)
	}
	if g.settle == 0 {
		g.settle = 150 * time.Millisecond
	}
	if _, ok := g.io.(*terminalGate); !ok {
		g.io = &terminalGate{inner: g.io, g: g}
	}
	defer g.clearMark()
	for i, st := range wf.Steps {
		if ctx.Err() != nil {
			return "", errPilotStopped
		}
		if err := g.waitForQuiet(ctx); err != nil {
			return "", errPilotStopped
		}
		desc := st.Desc
		if desc == "" {
			desc = st.Tool
		}
		need := func() bool {
			if st.Expect != "" && (g.tree == nil || !strings.Contains(strings.ToLower(formatTree(g.tree, g.selfID)), strings.ToLower(st.Expect))) {
				return true
			}
			for _, t := range []*PilotTarget{st.Target, st.From, st.To} {
				if t != nil {
					if _, ok := g.findTarget(t); !ok {
						return true
					}
				}
			}
			return false
		}
		// The screen may still be loading: look a few times before giving up.
		var missing bool
		for try := 0; try < 6; try++ {
			if _, err := g.observe(ctx); err != nil {
				if ctx.Err() != nil {
					return "", errPilotStopped
				}
				return "", &errReplayHandOver{done: i, step: desc, why: "couldn't read the screen"}
			}
			if missing = need(); !missing {
				break
			}
			if err := g.sleep(ctx, 500*time.Millisecond); err != nil {
				return "", errPilotStopped
			}
		}
		if missing {
			why := "its button or field isn't on screen"
			if st.Expect != "" {
				why = fmt.Sprintf("%q isn't on screen", st.Expect)
			}
			return "", &errReplayHandOver{done: i, step: desc, why: why}
		}
		var args map[string]any
		if err := json.Unmarshal(fillPlaceholders(st.Args, vals), &args); err != nil || args == nil {
			args = map[string]any{}
		}
		if id, ok := g.findTarget(st.Target); ok {
			args["id"] = id
		}
		if id, ok := g.findTarget(st.From); ok {
			args["from_id"] = id
		}
		if id, ok := g.findTarget(st.To); ok {
			args["to_id"] = id
		}
		if st.Tool == "click_at" || st.Tool == "draw" {
			g.wantShot = true
			if _, err := g.observe(ctx); err != nil && ctx.Err() != nil {
				return "", errPilotStopped
			}
		}
		raw, _ := json.Marshal(args)
		res, fin, _, ok, err := g.act(ctx, i+1, oaToolCall{ID: fmt.Sprintf("replay_%d", i), Type: "function", Function: oaFunction{Name: st.Tool, Arguments: string(raw)}})
		if err != nil {
			return "", err
		}
		if fin {
			break
		}
		if !ok {
			return "", &errReplayHandOver{done: i, step: desc, why: clipText(res, 200)}
		}
	}
	return fmt.Sprintf("Ran the workflow \"%s\" (%d steps).", wf.Name, len(wf.Steps)), nil
}

// handOverTask is the task given to the model when a replay stops early.
func handOverTask(wf PilotWorkflow, h *errReplayHandOver) string {
	var done []string
	for i := 0; i < h.done && i < len(wf.Steps); i++ {
		done = append(done, wf.Steps[i].Desc)
	}
	s := fmt.Sprintf("Finish this task: %s\n\nYou are repeating a saved workflow (\"%s\").", wf.Task, wf.Name)
	if len(done) > 0 {
		s += " These steps are already done: " + strings.Join(done, "; ") + "."
	}
	s += fmt.Sprintf(" The next recorded step was %q, but it couldn't be done as recorded (%s). Look at the screen and carry on from there.", h.step, h.why)
	return s
}
