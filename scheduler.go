package main

// Scheduled prompts: run a prompt every day at a time, every N minutes, or
// for each new file in a folder. Each run is saved as a chat. Runs only
// happen while the app is open.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type scheduleState struct {
	LastRun    int64            `json:"lastRun"`
	LastStatus string           `json:"lastStatus"`
	Seen       map[string]int64 `json:"seen,omitempty"` // folder schedules: file -> mod time
	Baseline   bool             `json:"baseline,omitempty"`
}

type ScheduleInfo struct {
	ID         string `json:"id"`
	LastRun    int64  `json:"lastRun"`
	LastStatus string `json:"lastStatus"`
	NextRun    int64  `json:"nextRun,omitempty"`
	Running    bool   `json:"running"`
}

type scheduler struct {
	mu      sync.Mutex
	state   map[string]*scheduleState
	running map[string]bool
	loaded  bool
	now     func() time.Time
	notify  func(title, body string)
}

func (a *App) schedStatePath() string { return filepath.Join(a.store.Dir(), "schedule-state.json") }

func (a *App) loadSchedState() {
	s := &a.sched
	if s.loaded {
		return
	}
	s.loaded = true
	s.state = map[string]*scheduleState{}
	s.running = map[string]bool{}
	if b, err := a.store.ReadData(a.schedStatePath()); err == nil {
		_ = json.Unmarshal(b, &s.state)
	}
}

func (a *App) saveSchedState() {
	a.sched.mu.Lock()
	snap := map[string]scheduleState{}
	for k, v := range a.sched.state {
		snap[k] = *v
	}
	a.sched.mu.Unlock()
	_ = a.store.WriteData(a.schedStatePath(), snap)
}

func (a *App) schedNow() time.Time {
	if a.sched.now != nil {
		return a.sched.now()
	}
	return time.Now()
}

// schedulerLoop checks schedules every 30 seconds.
func (a *App) schedulerLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		a.checkSchedules()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// dailyDue returns the most recent scheduled time at or before now, and
// whether a run is due (it hasn't run since then).
func dailyDue(sc Schedule, now time.Time, lastRun int64) (time.Time, bool) {
	h, m := 8, 0
	if parts := strings.Split(sc.Time, ":"); len(parts) == 2 {
		h, _ = strconv.Atoi(parts[0])
		m, _ = strconv.Atoi(parts[1])
	}
	for back := 0; back < 8; back++ {
		day := now.AddDate(0, 0, -back)
		at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, now.Location())
		if at.After(now) {
			continue
		}
		if len(sc.Days) > 0 && !containsInt(sc.Days, int(at.Weekday())) {
			continue
		}
		// Only catch up on today's run, not days the app was closed.
		due := lastRun < at.UnixMilli() && now.Sub(at) < 12*time.Hour
		return at, due
	}
	return time.Time{}, false
}

func nextDaily(sc Schedule, now time.Time) time.Time {
	h, m := 8, 0
	if parts := strings.Split(sc.Time, ":"); len(parts) == 2 {
		h, _ = strconv.Atoi(parts[0])
		m, _ = strconv.Atoi(parts[1])
	}
	for ahead := 0; ahead < 8; ahead++ {
		day := now.AddDate(0, 0, ahead)
		at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, now.Location())
		if !at.After(now) {
			continue
		}
		if len(sc.Days) > 0 && !containsInt(sc.Days, int(at.Weekday())) {
			continue
		}
		return at
	}
	return time.Time{}
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// newFolderFiles lists text files that are new or changed since last time.
// The first scan only records what's there.
func newFolderFiles(dir string, st *scheduleState) []string {
	root := expandHome(dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	if st.Seen == nil {
		st.Seen = map[string]int64{}
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(root, e.Name())
		mod := fi.ModTime().UnixNano()
		if old, ok := st.Seen[p]; ok && old == mod {
			continue
		}
		// skip files still being written (changed in the last 5 seconds)
		if time.Since(fi.ModTime()) < 5*time.Second {
			continue
		}
		st.Seen[p] = mod
		if st.Baseline {
			out = append(out, p)
		}
	}
	st.Baseline = true
	sort.Strings(out)
	return out
}

func (a *App) checkSchedules() {
	st := a.GetSettings()
	now := a.schedNow()
	a.sched.mu.Lock()
	a.loadSchedState()
	type job struct {
		sc   Schedule
		file string
	}
	var jobs []job
	changed := false
	for _, sc := range st.Schedules {
		if !sc.Enabled || a.sched.running[sc.ID] {
			continue
		}
		state := a.sched.state[sc.ID]
		if state == nil {
			state = &scheduleState{}
			a.sched.state[sc.ID] = state
		}
		switch sc.Kind {
		case "daily":
			if _, due := dailyDue(sc, now, state.LastRun); due {
				jobs = append(jobs, job{sc: sc})
			}
		case "interval":
			if state.LastRun == 0 || now.Sub(time.UnixMilli(state.LastRun)) >= time.Duration(sc.IntervalMinutes)*time.Minute {
				jobs = append(jobs, job{sc: sc})
			}
		case "folder":
			files := newFolderFiles(sc.Folder, state)
			changed = true
			for i, f := range files {
				if i >= 5 {
					break // the rest are picked up on the next check
				}
				jobs = append(jobs, job{sc: sc, file: f})
			}
		}
	}
	for _, j := range jobs {
		a.sched.running[j.sc.ID] = true
		a.sched.state[j.sc.ID].LastRun = now.UnixMilli() // don't fire twice while running
	}
	a.sched.mu.Unlock()
	if changed || len(jobs) > 0 {
		a.saveSchedState()
	}
	if len(jobs) == 0 {
		return
	}
	go func() {
		for _, j := range jobs {
			a.runSchedule(j.sc, j.file)
		}
		a.sched.mu.Lock()
		for _, j := range jobs {
			delete(a.sched.running, j.sc.ID)
		}
		a.sched.mu.Unlock()
		a.emit("schedules:changed", nil)
	}()
}

// RunScheduleNow runs a schedule once, now.
func (a *App) RunScheduleNow(id string) error {
	for _, sc := range a.GetSettings().Schedules {
		if sc.ID == id {
			a.sched.mu.Lock()
			a.loadSchedState()
			if a.sched.running[id] {
				a.sched.mu.Unlock()
				return errors.New("it's already running")
			}
			a.sched.running[id] = true
			a.sched.mu.Unlock()
			go func() {
				a.runSchedule(sc, "")
				a.sched.mu.Lock()
				delete(a.sched.running, id)
				a.sched.mu.Unlock()
				a.emit("schedules:changed", nil)
			}()
			return nil
		}
	}
	return errors.New("schedule not found")
}

func (a *App) ScheduleInfo() []ScheduleInfo {
	st := a.GetSettings()
	now := a.schedNow()
	a.sched.mu.Lock()
	defer a.sched.mu.Unlock()
	a.loadSchedState()
	out := []ScheduleInfo{}
	for _, sc := range st.Schedules {
		info := ScheduleInfo{ID: sc.ID, Running: a.sched.running[sc.ID]}
		if s := a.sched.state[sc.ID]; s != nil {
			info.LastRun, info.LastStatus = s.LastRun, s.LastStatus
		}
		if sc.Enabled {
			switch sc.Kind {
			case "daily":
				if t := nextDaily(sc, now); !t.IsZero() {
					info.NextRun = t.UnixMilli()
				}
			case "interval":
				next := time.UnixMilli(info.LastRun).Add(time.Duration(sc.IntervalMinutes) * time.Minute)
				if info.LastRun == 0 || next.Before(now) {
					next = now
				}
				info.NextRun = next.UnixMilli()
			}
		}
		out = append(out, info)
	}
	return out
}

// runSchedule runs one prompt and saves the result as a chat.
func (a *App) runSchedule(sc Schedule, file string) {
	now := a.schedNow()
	status := "ok"
	defer func() {
		a.sched.mu.Lock()
		if s := a.sched.state[sc.ID]; s != nil {
			s.LastRun, s.LastStatus = now.UnixMilli(), status
		}
		a.sched.mu.Unlock()
		a.saveSchedState()
	}()
	if sc.Action == "pilot" {
		// Pilot tasks run on the screen; the result lands in Pilot's history.
		if err := a.startPilotFrom(sc.Prompt, "schedule", false, isShowMe(sc.Prompt)); err != nil {
			status = err.Error()
		}
		return
	}
	ep, err := a.endpoint(sc.EndpointID)
	if err != nil {
		ep, err = a.endpoint(a.GetSettings().ActiveEndpoint)
	}
	if err != nil {
		status = err.Error()
		return
	}
	model := sc.Model
	if model == "" {
		model = ep.Model
	}
	user := Message{ID: newID(), Role: "user", Content: sc.Prompt, CreatedAt: now.UnixMilli()}
	if file != "" {
		b, err := os.ReadFile(file)
		switch {
		case err != nil:
			status = err.Error()
			return
		case len(b) > 400*1024 || !looksText(b):
			user.Content = sc.Prompt + "\n\n(New file: " + filepath.Base(file) + ". It isn't a text file, so its contents weren't included.)"
		default:
			user.Attachments = []Attachment{{Name: filepath.Base(file), Content: string(b), Size: len(b)}}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	reply := Message{ID: newID(), Role: "assistant", ParentID: user.ID, Model: model, CreatedAt: time.Now().UnixMilli()}
	release, err := a.prepareEndpoint(ctx, ep, func(string) {})
	if err != nil {
		reply.Error = err.Error()
	} else {
		system := a.GetSettings().SystemPrompt
		if sc.ProjectID != "" {
			if p, err := a.store.GetProject(sc.ProjectID); err == nil {
				system = strings.TrimSpace(system + "\n\n" + projectContext(p))
			}
		}
		p := a.resolveParams(ep, model, nil)
		opt := chatOptions{Model: model, Temperature: p.Temperature, MaxTokens: p.MaxTokens, Thinking: p.Thinking, Kind: ep.Kind, ContextTokens: ep.ContextTokens}
		col := &collector{}
		done := NewChatService(col.emit).run(ctx, ep, opt, buildMessages(withLanguage(withToday(system, time.Now()), a.replyLanguage()), []Message{user}), "schedule")
		release()
		reply.Content, reply.Stats, reply.Error = col.text(), done.Stats, done.Error
		if done.Model != "" {
			reply.Model = done.Model
		}
	}
	reply.Segments = []Segment{{Content: reply.Content}}
	if reply.Error != "" {
		status = reply.Error
	}
	title := sc.Name + " · " + now.Format("Jan 2, 15:04")
	if file != "" {
		title = sc.Name + " · " + filepath.Base(file)
	}
	conv := Conversation{ID: newID(), Title: title, TitleSet: true, EndpointID: ep.ID, Model: model, ProjectID: sc.ProjectID,
		LeafID: reply.ID, CreatedAt: now.UnixMilli(), UpdatedAt: time.Now().UnixMilli(), Messages: []Message{user, reply}}
	if err := a.store.SaveConversation(conv); err != nil {
		status = err.Error()
		return
	}
	a.emit("conversations:changed", conv.ID)
	if sc.Notify {
		body := truncate(strings.Join(strings.Fields(reply.Content), " "), 180)
		if reply.Error != "" {
			body = "Failed: " + reply.Error
		}
		a.notify(sc.Name, body)
	}
}

// notify shows a macOS notification.
func (a *App) notify(title, body string) {
	if a.sched.notify != nil {
		a.sched.notify(title, body)
		return
	}
	// Pass text as arguments so quotes in it can't break the script.
	_ = exec.Command("osascript", "-e", "on run argv", "-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run", "Owlbright: "+title, body).Run()
}

