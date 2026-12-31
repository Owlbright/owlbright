package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PilotClock is how long one step took, part by part. Times are in
// milliseconds; the model ones count from when the request was sent. Nothing
// about the screen is kept: only tool names and times.
type PilotClock struct {
	Task      string   `json:"task,omitempty"` // run id, not the task text
	Step      int      `json:"step"`
	At        int64    `json:"at"`
	Model     string   `json:"model,omitempty"`
	Streamed  bool     `json:"streamed,omitempty"`
	Instant   bool     `json:"instant,omitempty"` // done without the model
	ObserveMs int64    `json:"observeMs"`
	FirstMs   int64    `json:"firstTokenMs,omitempty"`
	ModelMs   int64    `json:"modelMs,omitempty"`
	ActionMs  int64    `json:"firstActionMs,omitempty"`
	DoneMs    int64    `json:"actionDoneMs,omitempty"`
	Tools     []string `json:"tools,omitempty"`
}

const pilotClockMax = 5 << 20 // rotate the timings file at 5 MB

var pilotClockMu sync.Mutex

func (a *App) pilotClockPath() string { return filepath.Join(a.store.Dir(), "pilot-timings.jsonl") }

// writePilotClock appends one step's timings to the local timings file.
func (a *App) writePilotClock(c PilotClock) {
	if a.store == nil {
		return
	}
	appendClock(a.pilotClockPath(), c)
}

func appendClock(path string, c PilotClock) {
	if c.At == 0 {
		c.At = time.Now().UnixMilli()
	}
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	pilotClockMu.Lock()
	defer pilotClockMu.Unlock()
	if fi, err := os.Stat(path); err == nil && fi.Size()+int64(len(b)) > pilotClockMax {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// clockText formats a run's timings for copying.
func clockText(cs []PilotClock) string {
	var b strings.Builder
	b.WriteString("step\tobserve\tfirst token\tmodel\tfirst action\tactions done\ttools\n")
	for _, c := range cs {
		how := ""
		if c.Instant {
			how = " (no model)"
		} else if c.Streamed {
			how = " (streamed)"
		}
		fmt.Fprintf(&b, "%d\t%d ms\t%d ms\t%d ms\t%d ms\t%d ms\t%s%s\n", c.Step, c.ObserveMs, c.FirstMs, c.ModelMs, c.ActionMs, c.DoneMs, strings.Join(c.Tools, ", "), how)
	}
	return b.String()
}
