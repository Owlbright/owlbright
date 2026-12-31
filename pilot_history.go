package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// PilotRun is one finished Pilot task, kept so you can see what Pilot did.
// Saved encrypted like chats.
type PilotRun struct {
	ID      string         `json:"id"`
	Task    string         `json:"task"`
	Started int64          `json:"started"`
	Ms      int64          `json:"ms"`
	Outcome string         `json:"outcome"` // done | error | stopped
	Result  string         `json:"result"`
	Model   string         `json:"model"`
	Asked   int            `json:"asked"` // approvals asked for
	Steps   []PilotRunStep `json:"steps"`
	// Actions are the actions that worked, for saving as a workflow.
	Actions []PilotAction `json:"actions,omitempty"`
	// Timings are each step's times, for the Copy timings button.
	Timings []PilotClock `json:"timings,omitempty"`
	Mode    string       `json:"mode,omitempty"`
}

type PilotRunStep struct {
	Text string `json:"text"`
	Ms   int64  `json:"ms,omitempty"`
}

const pilotHistoryMax = 100

func (a *App) pilotHistoryPath() string { return filepath.Join(a.store.Dir(), "pilot-history.json") }

// PilotHistory returns past Pilot tasks, newest first.
func (a *App) PilotHistory() ([]PilotRun, error) {
	if a.store == nil {
		return []PilotRun{}, nil
	}
	b, err := a.store.ReadData(a.pilotHistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return []PilotRun{}, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []PilotRun
	if err := json.Unmarshal(b, &runs); err != nil {
		return nil, err
	}
	if runs == nil {
		runs = []PilotRun{}
	}
	return runs, nil
}

// ClearPilotHistory deletes the saved Pilot tasks.
func (a *App) ClearPilotHistory() error {
	a.pilotHistMu.Lock()
	defer a.pilotHistMu.Unlock()
	if err := os.Remove(a.pilotHistoryPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.emit("pilot:history", []PilotRun{})
	return nil
}

func (a *App) savePilotRun(r PilotRun) {
	if a.store == nil {
		return
	}
	a.pilotHistMu.Lock()
	defer a.pilotHistMu.Unlock()
	runs, err := a.PilotHistory()
	if err != nil {
		runs = nil // unreadable history: start again rather than lose the new run
	}
	runs = append([]PilotRun{r}, runs...)
	if len(runs) > pilotHistoryMax {
		runs = runs[:pilotHistoryMax]
	}
	if err := a.store.WriteData(a.pilotHistoryPath(), runs); err == nil {
		a.emit("pilot:history", runs)
	}
}

// pilotRunFrom turns the task's log into a history entry.
func pilotRunFrom(task, model string, started int64, log []PilotEvent) PilotRun {
	r := PilotRun{ID: newID(), Task: task, Started: started, Model: model, Steps: []PilotRunStep{}}
	for _, ev := range log {
		switch ev.Kind {
		case "step":
			r.Steps = append(r.Steps, PilotRunStep{Text: ev.Text, Ms: ev.Ms})
		case "ask":
			r.Asked++
		case "done":
			r.Outcome, r.Result, r.Ms = "done", ev.Text, ev.Ms
		case "error":
			r.Outcome, r.Result = "error", ev.Text
		case "stopped":
			r.Outcome, r.Result = "stopped", "Stopped."
		}
	}
	if r.Outcome == "" {
		r.Outcome = "stopped"
	}
	return r
}

// isLocalEndpoint reports whether a model server runs on this Mac.
func isLocalEndpoint(ep Endpoint) bool {
	if ep.Managed {
		return true
	}
	u, err := url.Parse(ep.BaseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
