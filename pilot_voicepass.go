package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// approvalCardArgs builds the helper's ui.ask request: the question, the
// app, and when known the spot the action lands on (the helper shows a
// picture of it), the control's name and a countdown.
func approvalCardArgs(prompt, app string, rect []int, label string, cfg PilotConfig) map[string]any {
	args := (&pilotAgent{cfg: cfg}).privacyArgs(map[string]any{"text": prompt, "app": app})
	timeoutSec := cfg.ApprovalTimeoutSec
	if len(rect) == 4 {
		args["crop"] = rect
	}
	if label = strings.TrimSpace(label); label != "" {
		args["label"] = clipText(label, 60)
	}
	if timeoutSec > 0 {
		args["timeout"] = timeoutSec
	}
	return args
}

// pilotGround returns the click finder for a task, or nil when no click
// finder model is set. It uses its own engine when one is chosen, else
// Pilot's.
func (a *App) pilotGround(cfg PilotConfig, pilotEp Endpoint) func(ctx context.Context, img []byte, w, h int, desc string) (string, error) {
	model := strings.TrimSpace(cfg.GroundModel)
	if model == "" {
		return nil
	}
	ep := pilotEp
	if cfg.GroundEndpointID != "" {
		e, err := a.endpoint(cfg.GroundEndpointID)
		if err != nil {
			return nil
		}
		ep = e
	}
	return func(ctx context.Context, img []byte, w, h int, desc string) (string, error) {
		msgs := []oaMessage{{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": fmt.Sprintf(groundPrompt, w, h, desc)},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)}},
		}}}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		opt := chatOptions{Model: model, Temperature: 0, Thinking: "off", Kind: ep.Kind, MaxTokens: 400}
		return a.chat.completeOnce(cctx, ep, opt, msgs)
	}
}

// ---- voice: the careful second pass ----

// wantWhisperRecording says whether the helper should record each utterance
// for a second pass with whisper: on unless turned off, when whisper is set
// up.
func (a *App) wantWhisperRecording() bool {
	if a.GetSettings().Pilot.NoWhisperPass {
		return false
	}
	return a.VoiceStatus().Ready
}

// pilotSpeechEvent handles a finished utterance from live voice. When the
// helper recorded it, whisper reads the recording again (with punctuation,
// and usually fewer mistakes) and that text is used, unless it takes more
// than two seconds. Short answers (yes, stop) skip the pass.
func (a *App) pilotSpeechEvent(text, wav string) {
	if wav == "" {
		a.pilotSpeech(text)
		return
	}
	m := &a.pilot
	m.mu.Lock()
	waiting := m.waiting
	m.mu.Unlock()
	if !wantCarefulPass(text, waiting, a.GetSettings().Pilot.NoWhisperPass) || !a.VoiceStatus().Ready {
		_ = os.Remove(wav)
		a.pilotSpeech(text)
		return
	}
	go func() {
		out := carefulPass(text, func() (string, error) { return a.transcribeFile(wav) }, 2*time.Second, func() { _ = os.Remove(wav) })
		a.pilotSpeech(out)
	}()
}

// wantCarefulPass: only tasks and instructions of a few words get the
// second pass; quick answers and "stop" go through at once.
func wantCarefulPass(text, waiting string, off bool) bool {
	if off || waiting == "approve" {
		return false
	}
	t := strings.TrimSpace(text)
	if stopRe.MatchString(t) {
		return false
	}
	return len(strings.Fields(t)) >= 3
}

// carefulPass runs transcribe with a time limit and returns its text, or the
// first text when it fails, is empty or is late. cleanup runs once
// transcribe has finished, even after the time limit.
func carefulPass(first string, transcribe func() (string, error), limit time.Duration, cleanup func()) string {
	done := make(chan string, 1)
	go func() {
		defer cleanup()
		out, err := transcribe()
		if err != nil {
			out = ""
		}
		done <- strings.TrimSpace(out)
	}()
	select {
	case out := <-done:
		if usableTranscript(out, first) {
			return out
		}
	case <-time.After(limit):
	}
	return first
}

// usableTranscript rejects empty or noise-only whisper output, and output
// that has little to do with what was heard live (whisper can invent text
// on near-silent audio).
func usableTranscript(out, first string) bool {
	if out == "" || len(strings.Fields(cleanTranscript(out))) == 0 {
		return false
	}
	words := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range strings.Fields(strings.ToLower(s)) {
			w = strings.Trim(w, ".,!?;:\"'()")
			if w != "" {
				m[w] = true
			}
		}
		return m
	}
	a, b := words(first), words(out)
	if len(a) == 0 {
		return true
	}
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	return shared*3 >= len(a) // at least a third of the live words
}

// ---- whisper model advice ----

// recommendWhisper picks a speech model for this Mac from its chip and
// memory: the large turbo model on Apple silicon newer than M1 or with a
// Pro, Max or Ultra chip and 16 GB or more, small elsewhere with 8 GB or
// more, base on smaller Macs.
func recommendWhisper(chip string, memBytes int64) string {
	gb := memBytes >> 30
	c := strings.ToLower(chip)
	apple := strings.Contains(c, "apple")
	fast := apple && (!strings.Contains(c, "m1") || strings.Contains(c, "pro") || strings.Contains(c, "max") || strings.Contains(c, "ultra"))
	switch {
	case fast && gb >= 16:
		return "large-v3-turbo-q5_0"
	case gb >= 8:
		return "small"
	default:
		return "base"
	}
}

// thisMacWhisper is the recommendation for this Mac, read once.
var thisMacWhisper = sync.OnceValue(func() string {
	chip, _ := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output()
	memOut, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return ""
	}
	mem, _ := strconv.ParseInt(strings.TrimSpace(string(memOut)), 10, 64)
	return recommendWhisper(strings.TrimSpace(string(chip)), mem)
})
