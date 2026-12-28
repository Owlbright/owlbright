package main

// Memory monitor: how much RAM is free, which models are loaded where, and
// whether a model will fit before it's loaded.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type LoadedModel struct {
	Source     string `json:"source"` // ds4 | lmstudio | ollama
	EndpointID string `json:"endpointId"`
	Name       string `json:"name"`
	ID         string `json:"id"` // what to pass to UnloadModel
	Bytes      int64  `json:"bytes"`
	CanUnload  bool   `json:"canUnload"`
	Note       string `json:"note,omitempty"`
}

type MemoryStatus struct {
	TotalBytes     int64         `json:"totalBytes"`
	UsedBytes      int64         `json:"usedBytes"`
	AvailableBytes int64         `json:"availableBytes"`
	Pressure       string        `json:"pressure"` // normal | warning | critical | unknown
	Models         []LoadedModel `json:"models"`
	Error          string        `json:"error,omitempty"`
}

type FitCheck struct {
	Fits           bool          `json:"fits"`
	Loaded         bool          `json:"loaded"` // already in memory
	NeedBytes      int64         `json:"needBytes"`
	AvailableBytes int64         `json:"availableBytes"`
	Others         []LoadedModel `json:"others"` // models that could be unloaded to make room
	Message        string        `json:"message,omitempty"`
}

// sysMem reads totals from macOS. Tests replace it.
var sysMem = func() (total, available int64, pressure string, err error) {
	out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, 0, "unknown", err
	}
	total, _ = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	vm, err := exec.Command("vm_stat").Output()
	if err != nil {
		return total, 0, "unknown", err
	}
	available = parseVMStat(string(vm))
	pressure = "unknown"
	if p, err := exec.Command("sysctl", "-n", "kern.memorystatus_vm_pressure_level").Output(); err == nil {
		switch strings.TrimSpace(string(p)) {
		case "1":
			pressure = "normal"
		case "2":
			pressure = "warning"
		case "4":
			pressure = "critical"
		}
	}
	return total, available, pressure, nil
}

var pageSizeRe = regexp.MustCompile(`page size of (\d+) bytes`)

// parseVMStat estimates memory that can be handed to a new model: free,
// inactive, speculative and purgeable pages (file cache macOS gives back).
func parseVMStat(s string) int64 {
	pageSize := int64(16384)
	if m := pageSizeRe.FindStringSubmatch(s); m != nil {
		pageSize, _ = strconv.ParseInt(m[1], 10, 64)
	}
	var pages int64
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), "."), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			pages += n
		}
	}
	return pages * pageSize
}

// processRSS returns the resident memory of a process in bytes.
var processRSS = func(pid int) int64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kb * 1024
}

// ds4ModelBytes is the size of the model file ds4-server loads by default.
func ds4ModelBytes(ds4Dir string) int64 {
	dir := expandHome(ds4Dir)
	for _, name := range []string{"ds4flash.gguf", filepath.Join("gguf", "ds4flash.gguf")} {
		p := filepath.Join(dir, name)
		if real, err := filepath.EvalSymlinks(p); err == nil {
			if fi, err := os.Stat(real); err == nil {
				return fi.Size()
			}
		}
	}
	var biggest int64
	for _, pattern := range []string{filepath.Join(dir, "*.gguf"), filepath.Join(dir, "gguf", "*.gguf")} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			if fi, err := os.Stat(m); err == nil && fi.Size() > biggest {
				biggest = fi.Size()
			}
		}
	}
	return biggest
}

// Memory gathers RAM use and loaded models from every endpoint that answers.
func (a *App) Memory() MemoryStatus {
	st := a.GetSettings()
	ms := MemoryStatus{Models: []LoadedModel{}}
	total, avail, pressure, err := sysMem()
	ms.TotalBytes, ms.AvailableBytes, ms.Pressure = total, avail, pressure
	if total > 0 {
		ms.UsedBytes = total - avail
	}
	if err != nil {
		ms.Error = err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ms.Models = a.loadedModels(ctx, st)
	return ms
}

func (a *App) loadedModels(ctx context.Context, st Settings) []LoadedModel {
	out := []LoadedModel{}
	seen := map[string]bool{}
	for _, ep := range st.Endpoints {
		root := rootURL(ep)
		if seen[root] {
			continue
		}
		seen[root] = true
		switch ep.Kind {
		case "ds4":
			if a.server == nil {
				continue
			}
			ss := a.server.Status()
			switch ss.State {
			case "ready", "starting":
				lm := LoadedModel{Source: "ds4", EndpointID: ep.ID, Name: "DeepSeek V4 Flash (ds4)", ID: "ds4", CanUnload: true}
				if ss.PID > 0 {
					lm.Bytes = processRSS(ss.PID)
				}
				if b := ds4ModelBytes(st.Server.Ds4Dir); b > lm.Bytes {
					lm.Bytes = b // the model is memory-mapped; RSS undercounts until pages are touched
				}
				if ss.State == "starting" {
					lm.Note = "loading"
				}
				out = append(out, lm)
			case "external":
				out = append(out, LoadedModel{Source: "ds4", EndpointID: ep.ID, Name: "DeepSeek V4 Flash (ds4)", ID: "ds4",
					Bytes: ds4ModelBytes(st.Server.Ds4Dir), Note: "started outside the app"})
			}
		case "lmstudio":
			models, err := lmStudioModels(ctx, ep)
			if err != nil {
				continue
			}
			for _, m := range models {
				for _, inst := range m.LoadedInstances {
					name := m.DisplayName
					if name == "" {
						name = m.Key
					}
					out = append(out, LoadedModel{Source: "lmstudio", EndpointID: ep.ID, Name: name, ID: inst.ID, Bytes: m.SizeBytes, CanUnload: true})
				}
			}
		case "ollama":
			models, err := ollamaList(ctx, ep, "/api/ps")
			if err != nil {
				continue
			}
			for _, m := range models {
				out = append(out, LoadedModel{Source: "ollama", EndpointID: ep.ID, Name: m.Name, ID: m.Name, Bytes: m.Size, CanUnload: true})
			}
		}
	}
	return out
}

// UnloadModel frees a loaded model.
func (a *App) UnloadModel(source, endpointID, id string) error {
	ep, err := a.endpoint(endpointID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch source {
	case "ds4":
		if a.server.Status().State == "external" {
			return fmt.Errorf("ds4-server was started outside the app; stop it where you started it")
		}
		a.rememberServerOn(false)
		return a.server.Stop()
	case "lmstudio":
		return postJSON(ctx, "POST", rootURL(ep)+"/api/v1/models/unload", map[string]any{"instance_id": id}, nil)
	case "ollama":
		return postJSON(ctx, "POST", rootURL(ep)+"/api/generate", map[string]any{"model": id, "keep_alive": 0}, nil)
	}
	return fmt.Errorf("unknown source %q", source)
}

// modelBytes is the size of a model before it's loaded, or 0 if unknown.
func (a *App) modelBytes(ctx context.Context, st Settings, ep Endpoint, model string) int64 {
	switch ep.Kind {
	case "ds4":
		return ds4ModelBytes(st.Server.Ds4Dir)
	case "lmstudio":
		models, err := lmStudioModels(ctx, ep)
		if err != nil {
			return 0
		}
		for _, m := range models {
			if m.Key == model || m.DisplayName == model {
				return m.SizeBytes
			}
		}
	case "ollama":
		models, err := ollamaList(ctx, ep, "/api/tags")
		if err != nil {
			return 0
		}
		for _, m := range models {
			if m.Name == model || m.Model == model || strings.TrimSuffix(m.Name, ":latest") == model {
				return m.Size
			}
		}
	}
	return 0
}

// CheckFit says whether a model is likely to fit in memory right now.
func (a *App) CheckFit(endpointID, model string) FitCheck {
	st := a.GetSettings()
	ep, err := a.endpoint(endpointID)
	if err != nil {
		return FitCheck{Fits: true}
	}
	if model == "" {
		model = ep.Model
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	loaded := a.loadedModels(ctx, st)
	return fitCheck(ep, model, a.modelBytes(ctx, st, ep, model), loaded)
}

// fitCheck holds the decision so it can be tested without a Mac.
func fitCheck(ep Endpoint, model string, size int64, loaded []LoadedModel) FitCheck {
	fc := FitCheck{Fits: true, Others: []LoadedModel{}}
	for _, m := range loaded {
		same := m.EndpointID == ep.ID && (ep.Kind == "ds4" || model == "" || m.Name == model || m.ID == model ||
			strings.TrimSuffix(m.ID, ":latest") == model || strings.HasPrefix(m.ID, model))
		if same {
			fc.Loaded = true
			continue
		}
		fc.Others = append(fc.Others, m)
	}
	if fc.Loaded || size <= 0 {
		return fc
	}
	_, avail, _, err := sysMem()
	if err != nil || avail <= 0 {
		return fc
	}
	// Room for the context cache and the rest of the system.
	need := size + size/10 + 2<<30
	fc.NeedBytes, fc.AvailableBytes = need, avail
	if need > avail {
		fc.Fits = false
		fc.Message = fmt.Sprintf("%s needs about %s, but only about %s is free.", modelLabel(ep, model), gib(need), gib(avail))
	}
	return fc
}

func modelLabel(ep Endpoint, model string) string {
	if model == "" || ep.Kind == "ds4" {
		return ep.Name
	}
	return model
}

func gib(b int64) string { return fmt.Sprintf("%.0f GB", float64(b)/(1<<30)) }
