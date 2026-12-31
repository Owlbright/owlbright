package main

// Starting LM Studio and Ollama on demand, and talking to their own APIs
// (loaded models, sizes, unloading).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// rootURL is the server address without the /v1 suffix.
func rootURL(ep Endpoint) string {
	u := strings.TrimRight(ep.BaseURL, "/")
	return strings.TrimSuffix(u, "/v1")
}

var probeClient = &http.Client{Timeout: 2 * time.Second}

// reachable reports whether the endpoint answers /models.
func reachable(ep Endpoint) bool {
	req, err := http.NewRequest("GET", strings.TrimRight(ep.BaseURL, "/")+"/models", nil)
	if err != nil {
		return false
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// findLMS finds LM Studio's lms command, even when it isn't on PATH.
func findLMS() string {
	home, _ := os.UserHomeDir()
	if p, err := exec.LookPath("lms"); err == nil {
		return p
	}
	return firstExisting(filepath.Join(home, ".lmstudio", "bin", "lms"), filepath.Join(home, ".cache", "lm-studio", "bin", "lms"))
}

// findOllama finds the ollama command.
func findOllama() string {
	if p, err := exec.LookPath("ollama"); err == nil {
		return p
	}
	return firstExisting("/opt/homebrew/bin/ollama", "/usr/local/bin/ollama", "/Applications/Ollama.app/Contents/Resources/ollama")
}

// RuntimeStarter starts LM Studio's server or Ollama when needed. Tests swap
// the commands.
type RuntimeStarter struct {
	LMS       func() string
	Ollama    func() string
	OllamaApp string
	Wait      time.Duration
	run       func(ctx context.Context, name string, args ...string) ([]byte, error)
	spawn     func(name string, args ...string) error
}

func NewRuntimeStarter() *RuntimeStarter {
	return &RuntimeStarter{
		LMS: findLMS, Ollama: findOllama, OllamaApp: "/Applications/Ollama.app", Wait: 60 * time.Second,
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		spawn: func(name string, args ...string) error {
			cmd := exec.Command(name, args...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // keeps running after the app quits
			if err := cmd.Start(); err != nil {
				return err
			}
			go cmd.Wait()
			return nil
		},
	}
}

// Ensure makes sure a non-managed endpoint answers, starting LM Studio or
// Ollama if the endpoint allows it.
func (r *RuntimeStarter) Ensure(ctx context.Context, ep Endpoint, status func(string)) error {
	if ep.Managed || isCLIModel(ep) || reachable(ep) {
		return nil
	}
	if !ep.AutoStart || (ep.Kind != "lmstudio" && ep.Kind != "ollama") {
		return errors.New(friendlyDown(ep))
	}
	switch ep.Kind {
	case "lmstudio":
		lms := r.LMS()
		if lms == "" {
			return errors.New("LM Studio isn't running and its lms command wasn't found. Open LM Studio once, then try again")
		}
		status("Starting LM Studio…")
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		out, err := r.run(cctx, lms, "server", "start")
		cancel()
		if err != nil && !reachable(ep) {
			return fmt.Errorf("couldn't start LM Studio's server: %s", lastLine(string(out), err))
		}
	case "ollama":
		status("Starting Ollama…")
		if fi, err := os.Stat(r.OllamaApp); err == nil && fi.IsDir() {
			if err := r.spawn("open", "-g", "-a", r.OllamaApp); err != nil {
				return fmt.Errorf("couldn't open Ollama: %v", err)
			}
		} else if bin := r.Ollama(); bin != "" {
			if err := r.spawn(bin, "serve"); err != nil {
				return fmt.Errorf("couldn't start ollama serve: %v", err)
			}
		} else {
			return errors.New("Ollama isn't running and isn't installed (no Ollama app or ollama command found)")
		}
	}
	deadline := time.Now().Add(r.Wait)
	for time.Now().Before(deadline) {
		if reachable(ep) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s didn't start within %s", ep.Name, r.Wait)
}

func friendlyDown(ep Endpoint) string {
	switch ep.Kind {
	case "lmstudio":
		return fmt.Sprintf("Can't reach LM Studio at %s. Turn on \"Start automatically\" for it in Settings → Models, or start its server.", ep.BaseURL)
	case "ollama":
		return fmt.Sprintf("Can't reach Ollama at %s. Turn on \"Start automatically\" for it in Settings → Models, or open Ollama.", ep.BaseURL)
	}
	return fmt.Sprintf("Can't reach %s at %s. Is it running?", ep.Name, ep.BaseURL)
}

func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

// ---- runtime APIs ----

func getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func postJSON(ctx context.Context, method, url string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(rb)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// lmModel is one entry of LM Studio's GET /api/v1/models.
type lmModel struct {
	Type         string `json:"type"`
	Key          string `json:"key"`
	DisplayName  string `json:"display_name"`
	SizeBytes    int64  `json:"size_bytes"`
	Architecture string `json:"architecture"`
	Format       string `json:"format"`
	Quantization struct {
		Name string `json:"name"`
	} `json:"quantization"`
	// Variants is set on hub models (a model.yaml); a plain download has none.
	Variants     []string `json:"variants"`
	Capabilities *struct {
		Vision bool `json:"vision"`
	} `json:"capabilities"`
	LoadedInstances []struct {
		ID     string `json:"id"`
		Config struct {
			ContextLength int `json:"context_length"`
		} `json:"config"`
	} `json:"loaded_instances"`
}

func lmStudioModels(ctx context.Context, ep Endpoint) ([]lmModel, error) {
	var out struct {
		Models []lmModel `json:"models"`
	}
	err := getJSON(ctx, rootURL(ep)+"/api/v1/models", &out)
	return out.Models, err
}

type ollamaModel struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Size     int64  `json:"size"`
	SizeVRAM int64  `json:"size_vram"`
}

func ollamaList(ctx context.Context, ep Endpoint, path string) ([]ollamaModel, error) {
	var out struct {
		Models []ollamaModel `json:"models"`
	}
	err := getJSON(ctx, rootURL(ep)+path, &out)
	return out.Models, err
}

// lmShadowed finds plain downloads that a hub model (one with a model.yaml,
// like owlbright/holo-3.1-35b-a3b) already wraps: same files, so the same
// size give or take a few KB, architecture, format and quantization. LM
// Studio lists both; only the hub entry gets settings such as the thinking
// switch, so the plain one is left out of menus.
func lmShadowed(models []lmModel) map[string]bool {
	out := map[string]bool{}
	for _, plain := range models {
		if len(plain.Variants) > 0 || plain.Type != "llm" || plain.SizeBytes == 0 {
			continue
		}
		for _, hub := range models {
			d := hub.SizeBytes - plain.SizeBytes
			if d < 0 {
				d = -d
			}
			if len(hub.Variants) > 0 && hub.Key != plain.Key && d < 1<<20 && hub.Architecture == plain.Architecture &&
				hub.Format == plain.Format && hub.Quantization.Name == plain.Quantization.Name {
				out[plain.Key] = true
			}
		}
	}
	return out
}
