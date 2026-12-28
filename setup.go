package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"time"
)

// The first-run screen: what Owlbright found on this Mac, which model to
// start with, and whether Pilot has its permissions.

type SetupEngine struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
}

type SetupModel struct {
	EndpointID string `json:"endpointId"`
	Engine     string `json:"engine"`
	Model      string `json:"model"`
	Name       string `json:"name"`
	Vision     bool   `json:"vision"`
	SizeBytes  int64  `json:"sizeBytes"`
	Note       string `json:"note"`
}

type SetupStatus struct {
	RAMBytes      int64         `json:"ramBytes"`
	Engines       []SetupEngine `json:"engines"`
	Models        []SetupModel  `json:"models"`
	Recommended   int           `json:"recommended"` // index into Models, -1 for none
	Advice        string        `json:"advice"`
	Accessibility bool          `json:"accessibility"`
	Screen        bool          `json:"screen"`
	PilotReady    bool          `json:"pilotReady"`
}

// SetupStatus looks at the model engines and models on this Mac.
func (a *App) SetupStatus() SetupStatus {
	st := a.GetSettings()
	out := SetupStatus{Recommended: -1, Engines: []SetupEngine{}, Models: []SetupModel{}}
	out.RAMBytes, _, _, _ = sysMem()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	for _, ep := range st.Endpoints {
		e := SetupEngine{ID: ep.ID, Name: ep.Name, Kind: endpointKind(ep)}
		switch e.Kind {
		case "ds4":
			e.Name = "ds4 (DeepSeek V4 Flash)"
			e.Installed = FindDs4(st.Server.Ds4Dir) != ""
			e.Running = e.Installed && reachable(ep)
			if e.Installed {
				size := ds4ModelBytes(st.Server.Ds4Dir)
				out.Models = append(out.Models, SetupModel{EndpointID: ep.ID, Engine: e.Name, Model: "", Name: "DeepSeek V4 Flash",
					SizeBytes: size, Note: "Strong at writing and code. Text only, so it can't run Pilot. Slow to start."})
			}
		case "lmstudio":
			e.Name = "LM Studio"
			e.Running = reachable(ep)
			_, appErr := os.Stat("/Applications/LM Studio.app")
			e.Installed = e.Running || findLMS() != "" || appErr == nil
			if e.Running {
				ms, _ := lmStudioModels(ctx, ep)
				for _, m := range ms {
					if m.Type != "llm" || m.Key == "" {
						continue
					}
					name := m.DisplayName
					if name == "" {
						name = m.Key
					}
					vision := m.Capabilities != nil && m.Capabilities.Vision
					note := "Text only."
					if vision {
						note = "Sees images, so it can also run Pilot."
					}
					out.Models = append(out.Models, SetupModel{EndpointID: ep.ID, Engine: e.Name, Model: m.Key, Name: name, Vision: vision, SizeBytes: m.SizeBytes, Note: note})
				}
			}
		case "ollama":
			e.Name = "Ollama"
			e.Running = reachable(ep)
			e.Installed = e.Running || findOllama() != ""
			if e.Running {
				ms, _ := ollamaList(ctx, ep, "/api/tags")
				for _, m := range ms {
					out.Models = append(out.Models, SetupModel{EndpointID: ep.ID, Engine: e.Name, Model: m.Name, Name: m.Name, SizeBytes: m.Size, Note: "Runs in Ollama."})
				}
			}
		default:
			continue
		}
		out.Engines = append(out.Engines, e)
	}
	out.Recommended = recommendModel(out.Models, out.RAMBytes)
	out.Advice = setupAdvice(out)
	ps := a.pilotState()
	out.Accessibility, out.Screen, out.PilotReady = ps.Accessibility, ps.Screen, ps.Ready
	return out
}

// recommendModel picks the model to start with: the largest vision model
// that leaves room for the rest of the Mac (so Pilot works too), else the
// largest model that fits, else none.
func recommendModel(models []SetupModel, ram int64) int {
	fits := func(m SetupModel) bool { return ram <= 0 || m.SizeBytes == 0 || m.SizeBytes <= ram*6/10 }
	idx := make([]int, len(models))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(x, y int) bool { return models[idx[x]].SizeBytes > models[idx[y]].SizeBytes })
	for _, wantVision := range []bool{true, false} {
		for _, i := range idx {
			m := models[i]
			if (!wantVision || m.Vision) && fits(m) {
				return i
			}
		}
	}
	return -1
}

func setupAdvice(s SetupStatus) string {
	anyInstalled, anyRunning := false, false
	for _, e := range s.Engines {
		anyInstalled = anyInstalled || e.Installed
		anyRunning = anyRunning || e.Running
	}
	gb := s.RAMBytes >> 30
	switch {
	case !anyInstalled:
		return "Owlbright runs models with LM Studio (free, from lmstudio.ai). Install it, open it once, then press Check again."
	case len(s.Models) == 0 && !anyRunning:
		return "LM Studio is installed but not running. Open it, then press Check again."
	case len(s.Models) == 0:
		if gb >= 48 {
			return fmt.Sprintf("No models yet. With %d GB of memory, a vision model like Qwen3.8 27B (MLX 4-bit) is a good start: it also runs Pilot. Get it from the model library.", gb)
		}
		return "No models yet. Pick a small vision model in the model library; vision models can also run Pilot."
	case s.Recommended >= 0 && !s.Models[s.Recommended].Vision:
		return "None of your models can see images, so Pilot won't work with them. A vision model from the model library fixes that."
	}
	return ""
}

// FinishSetup saves the chosen model and closes the first-run screen.
// An empty endpoint keeps the current choice.
func (a *App) FinishSetup(endpointID, model string) (Settings, error) {
	return a.updateSettings(func(st *Settings) {
		if endpointID != "" {
			for _, ep := range st.Endpoints {
				if ep.ID == endpointID {
					st.ActiveEndpoint, st.ActiveModel = endpointID, model
				}
			}
		}
		st.SetupDone = true
	})
}
