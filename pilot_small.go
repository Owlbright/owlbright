package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Pilot's small model: Qwen3-VL (Apache 2.0, Alibaba's Qwen team) at 2B or
// 4B. It finds what Pilot describes on the screen (the click finder) and,
// because Pilot's automatic quick-steps choice takes the smallest vision
// model in LM Studio, it also runs routine steps. Owlbright doesn't bundle
// it, which would add gigabytes to every download; one click gets it
// through LM Studio (MLX) or Ollama.

// PilotSmallModel says which small model fits this Mac and whether it is set up.
type PilotSmallModel struct {
	Name      string `json:"name"`      // shown to the user, like "Qwen3-VL 4B"
	Model     string `json:"model"`     // the engine's id for it
	Engine    string `json:"engine"`    // endpoint id it runs on, "" when no engine
	SizeGB    int    `json:"sizeGB"`    // rough download size
	Installed bool   `json:"installed"` // the engine has it
	InUse     bool   `json:"inUse"`     // Pilot's click finder points at it
	Problem   string `json:"problem,omitempty"`
}

// smallModelFor picks 4B with 16 GB of memory or more, 2B below.
func smallModelFor(ram int64, kind string) (name, model string, sizeGB int) {
	big := ram >= 16<<30
	switch {
	case kind == "ollama" && big:
		return "Qwen3-VL 4B", "qwen3-vl:4b", 3
	case kind == "ollama":
		return "Qwen3-VL 2B", "qwen3-vl:2b", 2
	case big:
		return "Qwen3-VL 4B", "qwen/qwen3-vl-4b", 3
	default:
		return "Qwen3-VL 2B", "qwen/qwen3-vl-2b", 2
	}
}

// smallEngine is the LM Studio endpoint if LM Studio is installed, else Ollama.
func (a *App) smallEngine() (Endpoint, bool) {
	var ollama *Endpoint
	for _, ep := range a.GetSettings().Endpoints {
		ep := ep
		if ep.Kind == "lmstudio" && findLMS() != "" {
			return ep, true
		}
		if ep.Kind == "ollama" && ollama == nil {
			ollama = &ep
		}
	}
	if ollama != nil {
		if _, err := exec.LookPath("ollama"); err == nil {
			return *ollama, true
		}
	}
	return Endpoint{}, false
}

// PilotSmallModelStatus reports the small model for the settings screen.
func (a *App) PilotSmallModelStatus() PilotSmallModel {
	ram, _, _, _ := sysMem()
	ep, ok := a.smallEngine()
	if !ok {
		name, model, size := smallModelFor(ram, "lmstudio")
		return PilotSmallModel{Name: name, Model: model, SizeGB: size, Problem: "Install LM Studio or Ollama first."}
	}
	name, model, size := smallModelFor(ram, ep.Kind)
	st := PilotSmallModel{Name: name, Model: model, Engine: ep.ID, SizeGB: size}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st.Installed = engineHasModel(ctx, ep, model)
	pc := a.GetSettings().Pilot
	st.InUse = pc.GroundEndpointID == ep.ID && pc.GroundModel == model
	return st
}

// engineHasModel asks LM Studio or Ollama whether the model is downloaded.
func engineHasModel(ctx context.Context, ep Endpoint, model string) bool {
	url := rootURL(ep) + "/api/v1/models"
	if ep.Kind == "ollama" {
		url = rootURL(ep) + "/api/tags"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Models []struct {
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return false
	}
	for _, m := range out.Models {
		if strings.EqualFold(m.Key, model) || strings.EqualFold(m.Name, model) || strings.EqualFold(strings.TrimSuffix(m.Name, ":latest"), model) {
			return true
		}
	}
	return false
}

// InstallPilotSmallModel downloads the small model (if needed) and makes it
// Pilot's click finder. It returns a download job id.
func (a *App) InstallPilotSmallModel() (string, error) { return a.installSmallModel(true) }

// InstallSmallModel only downloads the small model, for chat: once it is in
// LM Studio or Ollama it shows in the model menu like any other.
func (a *App) InstallSmallModel() (string, error) { return a.installSmallModel(false) }

func (a *App) installSmallModel(forPilot bool) (string, error) {
	st := a.PilotSmallModelStatus()
	if st.Engine == "" {
		return "", errors.New(st.Problem)
	}
	ep, err := a.endpoint(st.Engine)
	if err != nil {
		return "", err
	}
	j, ctx := a.newJob(ep.Kind, st.Name)
	go func() {
		err := a.runtimes.Ensure(ctx, ep, func(t string) { a.updateJob(j, func(j *DownloadJob) { j.Message = t }) })
		if err == nil && !st.Installed {
			if ep.Kind == "ollama" {
				err = a.ollamaPull(ctx, ep, st.Model, j)
			} else {
				err = a.lmsGet(ctx, st.Model, j)
			}
		}
		if err == nil && forPilot {
			err = a.useSmallModel(ep.ID, st.Model)
		}
		a.finishJob(j, ctx, err)
	}()
	return j.ID, nil
}

// useSmallModel points Pilot's click finder at the model, keeping every
// other setting.
func (a *App) useSmallModel(endpointID, model string) error {
	s := a.GetSettings()
	s.Pilot.GroundEndpointID, s.Pilot.GroundModel = endpointID, model
	_, err := a.SaveSettings(s)
	return err
}

// lmsGet runs `lms get <model> --yes`, which downloads LM Studio's own build
// of the model (with its model.yaml) in the format that suits this Mac.
func (a *App) lmsGet(ctx context.Context, model string, j *DownloadJob) error {
	lms := findLMS()
	if lms == "" {
		return errors.New("LM Studio's lms command isn't installed")
	}
	cmd := exec.CommandContext(ctx, lms, "get", model, "--yes")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	sc.Split(scanLinesOrCR)
	var last string
	for sc.Scan() {
		line := strings.TrimSpace(ansiRe.ReplaceAllString(sc.Text(), ""))
		if line == "" {
			continue
		}
		last = line
		a.updateJob(j, func(j *DownloadJob) { j.Message = clipText(line, 120) })
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("lms get %s failed: %s", model, clipText(last, 200))
	}
	return nil
}

// ansiRe matches terminal color and cursor codes in lms output.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
