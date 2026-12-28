package main

// Natural read-aloud voice: Kokoro-82M (Apache 2.0) through mlx-audio (MIT),
// running on the Mac. A small Python worker keeps the model loaded; Go splits
// the answer into sentences, asks the worker for one WAV per sentence and
// plays each with afplay while the next is being made. Falls back to "say".

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed kokoro/worker.py
var kokoroWorkerPy string

const (
	kokoroModel  = "mlx-community/Kokoro-82M-bf16"
	kokoroPrefix = "Kokoro "
	kokoroIdle   = 10 * time.Minute
	// kokoroDefault is the voice existing users are moved to (settings v10).
	kokoroDefault = "Kokoro Heart (American, female)"
)

// kokoroVoices are Kokoro's English voices, best rated first.
var kokoroVoices = []struct{ ID, Label string }{
	{"af_heart", "Heart (American, female)"}, {"af_bella", "Bella (American, female)"},
	{"af_nicole", "Nicole (American, female, soft)"}, {"af_sarah", "Sarah (American, female)"},
	{"af_nova", "Nova (American, female)"}, {"af_sky", "Sky (American, female)"},
	{"af_aoede", "Aoede (American, female)"}, {"af_kore", "Kore (American, female)"},
	{"am_michael", "Michael (American, male)"}, {"am_fenrir", "Fenrir (American, male)"},
	{"am_puck", "Puck (American, male)"}, {"am_adam", "Adam (American, male)"},
	{"am_eric", "Eric (American, male)"}, {"am_liam", "Liam (American, male)"},
	{"am_onyx", "Onyx (American, male)"},
	{"bf_emma", "Emma (British, female)"}, {"bf_isabella", "Isabella (British, female)"},
	{"bf_alice", "Alice (British, female)"}, {"bf_lily", "Lily (British, female)"},
	{"bm_george", "George (British, male)"}, {"bm_fable", "Fable (British, male)"},
	{"bm_lewis", "Lewis (British, male)"}, {"bm_daniel", "Daniel (British, male)"},
}

// kokoroVoiceID maps a menu label ("Kokoro Heart (American, female)") to
// Kokoro's voice id, or "" when the label isn't a Kokoro voice.
func kokoroVoiceID(label string) string {
	if !strings.HasPrefix(label, kokoroPrefix) {
		return ""
	}
	rest := strings.TrimPrefix(label, kokoroPrefix)
	for _, v := range kokoroVoices {
		if v.Label == rest {
			return v.ID
		}
	}
	return ""
}

// kokoroPython is the Python of the uv tool that has mlx-audio, or "".
var kokoroPython = func() string {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local/share/uv/tools/mlx-audio/bin/python")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// kokoroInstallArgs installs mlx-audio with what Kokoro's English voices
// need. Left out on purpose: spacy-curated-transformers (pulled in by
// misaki[en]; breaks with current PyTorch and the small English model doesn't
// need it), and espeak-ng and phonemizer, which are GPL (the worker replaces
// misaki's espeak fallback with its own). num2words is LGPL, used unchanged.
var kokoroInstallArgs = []string{"tool", "install", "mlx-audio[tts]", "--python", "3.12",
	"--with", "misaki", "--with", "num2words", "--with", "spacy",
	"--with", "en_core_web_sm @ https://github.com/explosion/spacy-models/releases/download/en_core_web_sm-3.8.0/en_core_web_sm-3.8.0-py3-none-any.whl"}

type kokoroWorker struct {
	mu   sync.Mutex // one request at a time
	cmd  *exec.Cmd
	in   *bufio.Writer
	out  *bufio.Scanner
	dir  string
	last time.Time
}

func startKokoro(python string) (*kokoroWorker, error) {
	dir, err := os.MkdirTemp("", "owlbright-voice-")
	if err != nil {
		return nil, err
	}
	script := filepath.Join(dir, "worker.py")
	if err := os.WriteFile(script, []byte(kokoroWorkerPy), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(python, "-I", script, kokoroModel)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), "HF_HUB_DISABLE_PROGRESS_BARS=1", "TOKENIZERS_PARALLELISM=false")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := &kokoroWorker{cmd: cmd, in: bufio.NewWriter(stdin), out: bufio.NewScanner(stdout), dir: dir, last: time.Now()}
	w.out.Buffer(make([]byte, 64*1024), 1024*1024)
	ready := make(chan error, 1)
	go func() {
		for w.out.Scan() {
			var m struct{ Ready bool }
			if json.Unmarshal(w.out.Bytes(), &m) == nil && m.Ready {
				ready <- nil
				return
			}
		}
		ready <- errors.New("the voice model didn't start")
	}()
	select {
	case err := <-ready:
		if err != nil {
			w.close()
			return nil, err
		}
	case <-time.After(90 * time.Second): // first start may download the model
		w.close()
		return nil, errors.New("the voice model took too long to start")
	}
	return w, nil
}

// say makes a WAV for text and returns its path.
func (w *kokoroWorker) say(ctx context.Context, text, voice string, speed float64, n int) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = time.Now()
	out := filepath.Join(w.dir, fmt.Sprintf("s%d.wav", n))
	req, _ := json.Marshal(map[string]any{"text": text, "voice": voice, "speed": speed, "out": out})
	if _, err := w.in.Write(append(req, '\n')); err != nil {
		return "", err
	}
	if err := w.in.Flush(); err != nil {
		return "", err
	}
	type reply struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	got := make(chan reply, 1)
	go func() {
		var r reply
		for w.out.Scan() {
			if json.Unmarshal(w.out.Bytes(), &r) == nil && (r.OK || r.Error != "") {
				got <- r
				return
			}
		}
		got <- reply{Error: "the voice model stopped"}
	}()
	select {
	case r := <-got:
		if !r.OK {
			return "", errors.New(r.Error)
		}
		return out, nil
	case <-ctx.Done():
		// The reply still arrives later; wait for it so the next request
		// doesn't read this one's answer.
		<-got
		return "", ctx.Err()
	case <-time.After(60 * time.Second):
		return "", errors.New("the voice model took too long")
	}
}

func (w *kokoroWorker) close() {
	if w.cmd != nil {
		killGroup(w.cmd)
		_ = w.cmd.Wait()
	}
	_ = os.RemoveAll(w.dir)
}

var sentenceEnd = regexp.MustCompile(`[.!?…]+["')\]]*\s+`)

// speechChunks splits text into pieces to make one at a time: the first is a
// single short sentence so speaking starts quickly; later ones group sentences
// up to about 300 characters.
func speechChunks(text string) []string {
	var sents []string
	last := 0
	for _, m := range sentenceEnd.FindAllStringIndex(text, -1) {
		sents = append(sents, strings.TrimSpace(text[last:m[1]]))
		last = m[1]
	}
	if rest := strings.TrimSpace(text[last:]); rest != "" {
		sents = append(sents, rest)
	}
	var out []string
	cur := ""
	for _, s := range sents {
		if s == "" {
			continue
		}
		limit := 300
		if len(out) == 0 {
			limit = 0 // first chunk: one sentence
		}
		if cur != "" && len(cur)+1+len(s) > limit {
			out = append(out, cur)
			cur = ""
		}
		if cur == "" {
			cur = s
		} else {
			cur += " " + s
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// kokoroSpeed turns the words-per-minute setting into Kokoro's speed factor.
func kokoroSpeed(rate int) float64 {
	if rate <= 0 {
		return 1
	}
	s := float64(rate) / 175
	return min(max(s, 0.5), 2)
}

// kokoro returns the running worker, starting it if needed.
func (a *App) kokoro() (*kokoroWorker, error) {
	a.voice.mu.Lock()
	defer a.voice.mu.Unlock()
	if a.voice.kokoro != nil {
		return a.voice.kokoro, nil
	}
	py := kokoroPython()
	if py == "" {
		return nil, errors.New("the natural voice isn't installed")
	}
	w, err := startKokoro(py)
	if err != nil {
		return nil, err
	}
	a.voice.kokoro = w
	go a.kokoroIdleStop(w)
	return w, nil
}

// kokoroIdleStop frees the model's memory after a while without speaking.
func (a *App) kokoroIdleStop(w *kokoroWorker) {
	for {
		time.Sleep(time.Minute)
		w.mu.Lock()
		idle := time.Since(w.last) > kokoroIdle
		w.mu.Unlock()
		a.voice.mu.Lock()
		if a.voice.kokoro != w {
			a.voice.mu.Unlock()
			return
		}
		if idle && a.voice.speaking == nil {
			a.voice.kokoro = nil
			a.voice.mu.Unlock()
			w.close()
			return
		}
		a.voice.mu.Unlock()
	}
}

func (a *App) closeKokoro() {
	a.voice.mu.Lock()
	w := a.voice.kokoro
	a.voice.kokoro = nil
	a.voice.mu.Unlock()
	if w != nil {
		w.close()
	}
}

// speakKokoro reads text aloud with Kokoro. It returns once the first piece
// is playing (or failed: then the caller falls back to "say").
func (a *App) speakKokoro(text, voice string, rate int) error {
	w, err := a.kokoro()
	if err != nil {
		return err
	}
	chunks := speechChunks(text)
	if len(chunks) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.voice.mu.Lock()
	a.voice.speakGen++
	gen := a.voice.speakGen
	a.voice.speaking = cancel
	a.voice.mu.Unlock()
	speed := kokoroSpeed(rate)

	first, err := w.say(ctx, chunks[0], voice, speed, 0)
	if err != nil {
		stopped := ctx.Err() != nil
		cancel()
		a.voice.mu.Lock()
		if a.voice.speakGen == gen {
			a.voice.speaking = nil
		}
		a.voice.mu.Unlock()
		if stopped {
			return nil // stopped
		}
		return err
	}
	files := make(chan string, 2)
	go func() { // make the rest while earlier pieces play
		defer close(files)
		files <- first
		for i, c := range chunks[1:] {
			f, err := w.say(ctx, c, voice, speed, i+1)
			if err != nil {
				return
			}
			select {
			case files <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer func() {
			a.voice.mu.Lock()
			mine := a.voice.speakGen == gen && a.voice.speaking != nil
			if mine {
				a.voice.speaking = nil
			}
			a.voice.mu.Unlock()
			cancel()
			if mine {
				a.emit("voice:spoken", nil)
			}
		}()
		for f := range files {
			if ctx.Err() != nil {
				return
			}
			cmd := exec.CommandContext(ctx, "afplay", f)
			_ = cmd.Run()
			_ = os.Remove(f)
		}
	}()
	return nil
}
