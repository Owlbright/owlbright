package main

// Voice: speech-to-text with whisper.cpp running on the Mac, and reading
// answers aloud with Kokoro (kokoro.go) or the macOS "say" command.

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var whisperModels = map[string]string{ // name -> approximate size, for the UI
	"tiny": "75 MB", "base": "142 MB", "base.en": "142 MB", "small": "466 MB", "small.en": "466 MB", "large-v3-turbo-q5_0": "547 MB",
}

type VoiceStatus struct {
	WhisperPath string   `json:"whisperPath"`
	BrewPath    string   `json:"brewPath"`
	Model       string   `json:"model"`
	ModelReady  bool     `json:"modelReady"`
	Ready       bool     `json:"ready"`
	Models      []string `json:"models"`
	Busy        string   `json:"busy,omitempty"` // what is being installed or downloaded
	Done        int64    `json:"done"`
	Total       int64    `json:"total"`
	Error       string   `json:"error,omitempty"`

	// Recommended is the speech model that suits this Mac's chip and memory.
	Recommended string `json:"recommended,omitempty"`
}

type voiceState struct {
	mu    sync.Mutex
	busy  string
	done  int64
	total int64
	err   string
	say   *exec.Cmd
	// Kokoro read-aloud: the worker, and what is being spoken now.
	kokoro   *kokoroWorker
	speaking context.CancelFunc
	speakGen int64
}

func findWhisper() string {
	for _, name := range []string{"whisper-cli", "whisper-cpp", "whisper.cpp"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
		for _, name := range []string{"whisper-cli", "whisper-cpp"} {
			if p := firstExisting(filepath.Join(dir, name)); p != "" {
				return p
			}
		}
	}
	return ""
}

func findBrew() string {
	if p, err := exec.LookPath("brew"); err == nil {
		return p
	}
	return firstExisting("/opt/homebrew/bin/brew", "/usr/local/bin/brew")
}

func (a *App) whisperModelPath(name string) string {
	return filepath.Join(a.store.Dir(), "whisper", "ggml-"+name+".bin")
}

func (a *App) VoiceStatus() VoiceStatus {
	st := a.GetSettings()
	vs := VoiceStatus{WhisperPath: findWhisper(), BrewPath: findBrew(), Model: st.Voice.WhisperModel, Recommended: thisMacWhisper()}
	for name := range whisperModels {
		vs.Models = append(vs.Models, name)
	}
	sort.Strings(vs.Models)
	if fi, err := os.Stat(a.whisperModelPath(vs.Model)); err == nil && fi.Size() > 1<<20 {
		vs.ModelReady = true
	}
	a.voice.mu.Lock()
	vs.Busy, vs.Done, vs.Total, vs.Error = a.voice.busy, a.voice.done, a.voice.total, a.voice.err
	a.voice.mu.Unlock()
	vs.Ready = vs.WhisperPath != "" && vs.ModelReady && vs.Busy == ""
	return vs
}

func (a *App) setVoice(fn func(v *voiceState)) {
	a.voice.mu.Lock()
	fn(&a.voice)
	a.voice.mu.Unlock()
	a.emit("voice:status", a.VoiceStatus())
}

// SetupVoice installs whisper.cpp with Homebrew if needed and downloads the
// chosen model. Progress arrives as "voice:status" events.
func (a *App) SetupVoice() error {
	a.voice.mu.Lock()
	if a.voice.busy != "" {
		a.voice.mu.Unlock()
		return nil
	}
	a.voice.busy, a.voice.err = "Starting…", ""
	a.voice.mu.Unlock()
	go func() {
		err := a.setupVoice()
		a.setVoice(func(v *voiceState) {
			v.busy = ""
			if err != nil {
				v.err = err.Error()
			}
		})
	}()
	return nil
}

func (a *App) setupVoice() error {
	if findWhisper() == "" {
		brew := findBrew()
		if brew == "" {
			return errors.New("Homebrew isn't installed. Install it from brew.sh, or install whisper.cpp yourself, then try again")
		}
		a.setVoice(func(v *voiceState) { v.busy = "Installing whisper.cpp with Homebrew…" })
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, brew, "install", "whisper-cpp")
		cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1")
		out, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return err
		}
		sc := bufio.NewScanner(out)
		var last string
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" {
				last = l
				a.setVoice(func(v *voiceState) { v.busy = "Installing whisper.cpp: " + truncate(l, 80) })
			}
		}
		if err := cmd.Wait(); err != nil {
			return fmt.Errorf("brew install whisper-cpp failed: %s", last)
		}
		if findWhisper() == "" {
			return errors.New("whisper.cpp installed, but its whisper-cli command wasn't found")
		}
	}
	name := a.GetSettings().Voice.WhisperModel
	if _, ok := whisperModels[name]; !ok {
		return fmt.Errorf("unknown speech model %q", name)
	}
	dest := a.whisperModelPath(name)
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	a.setVoice(func(v *voiceState) { v.busy = "Downloading the " + name + " speech model…"; v.done, v.total = 0, 0 })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	return downloadFile(ctx, fmt.Sprintf("%s/ggerganov/whisper.cpp/resolve/main/ggml-%s.bin", hfBase, name), dest, func(done, total int64) {
		a.setVoice(func(v *voiceState) { v.done, v.total = done, total })
	})
}

// Transcribe turns a 16 kHz mono WAV (base64) into text.
func (a *App) Transcribe(wavBase64 string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(wavBase64)
	if err != nil || len(data) < 44 {
		return "", errors.New("the recording was empty")
	}
	f, err := os.CreateTemp("", "owlbright-voice-*.wav")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	f.Close()
	return a.transcribeFile(f.Name())
}

// transcribeFile runs whisper.cpp on a 16 kHz mono WAV file.
func (a *App) transcribeFile(wav string) (string, error) {
	vs := a.VoiceStatus()
	if !vs.Ready {
		return "", errors.New("voice input isn't set up yet. Open Settings → Voice")
	}
	if fi, err := os.Stat(wav); err != nil || fi.Size() < 1000 {
		return "", errors.New("the recording was empty")
	}
	dir, err := os.MkdirTemp("", "owlbright-voice-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	lang := a.GetSettings().Voice.Language
	if strings.HasSuffix(vs.Model, ".en") {
		lang = "en"
	}
	if lang == "" {
		lang = "auto"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	base := filepath.Join(dir, "out")
	cmd := exec.CommandContext(ctx, vs.WhisperPath, "-m", a.whisperModelPath(vs.Model), "-f", wav, "-l", lang, "-nt", "-np", "-otxt", "-of", base)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("whisper failed: %s", lastLine(string(out), err))
	}
	b, err := os.ReadFile(base + ".txt")
	if err != nil {
		return "", errors.New("whisper didn't produce any text")
	}
	return cleanTranscript(string(b)), nil
}

var bracketNoise = regexp.MustCompile(`\[(BLANK_AUDIO|MUSIC|NOISE|SILENCE|Music|Silence)\]|\((music|silence|inaudible)\)`)

func cleanTranscript(s string) string {
	s = bracketNoise.ReplaceAllString(s, "")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

// ---- read aloud ----

// Voices lists macOS voices for read-aloud.
func (a *App) Voices() []string {
	var list []string
	if kokoroPython() != "" {
		for _, v := range kokoroVoices {
			list = append(list, kokoroPrefix+v.Label)
		}
	}
	out, err := exec.Command("say", "-v", "?").Output()
	if err != nil {
		return list
	}
	return append(list, parseVoices(string(out))...)
}

var voiceLineRe = regexp.MustCompile(`^(.+?)\s+([a-z]{2}_[A-Z]{2}|[a-z]{2}-[A-Z]{2})\s`)

func parseVoices(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if m := voiceLineRe.FindStringSubmatch(line); m != nil {
			out = append(out, strings.TrimSpace(m[1])+" ("+m[2]+")")
		}
	}
	return out
}

// Speak reads text aloud, stopping anything already being read.
func (a *App) Speak(text string) error {
	a.StopSpeaking()
	text = speakable(text)
	if text == "" {
		return nil
	}
	st := a.GetSettings().Voice
	if lang := a.replyLanguage(); lang != "en" && !voiceSpeaks(st.SayVoice, lang) {
		// Replies come in the app's language; the Kokoro voices here are
		// English, so use a macOS voice for that language.
		if out, err := exec.Command("say", "-v", "?").Output(); err == nil {
			if v := voiceFor(parseVoices(string(out)), lang); v != "" {
				st.SayVoice = v
			}
		}
	}
	if id := kokoroVoiceID(st.SayVoice); id != "" {
		err := a.speakKokoro(text, id, st.SayRate)
		if err == nil {
			return nil
		}
		// Not installed or failed: read it with the system voice instead.
		st.SayVoice = ""
	}
	args := []string{}
	if st.SayVoice != "" {
		name := st.SayVoice
		if i := strings.LastIndex(name, " ("); i > 0 {
			name = name[:i]
		}
		args = append(args, "-v", name)
	}
	if st.SayRate > 0 {
		args = append(args, "-r", fmt.Sprint(st.SayRate))
	}
	args = append(args, "-f", "-")
	cmd := exec.Command("say", args...)
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Start(); err != nil {
		return err
	}
	a.voice.mu.Lock()
	a.voice.say = cmd
	a.voice.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		a.voice.mu.Lock()
		if a.voice.say == cmd {
			a.voice.say = nil
		}
		a.voice.mu.Unlock()
		a.emit("voice:spoken", nil)
	}()
	return nil
}

func (a *App) StopSpeaking() {
	a.voice.mu.Lock()
	cmd := a.voice.say
	a.voice.say = nil
	stop := a.voice.speaking
	a.voice.speaking = nil
	a.voice.speakGen++
	a.voice.mu.Unlock()
	if stop != nil {
		stop()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

var (
	codeFenceRe = regexp.MustCompile("(?s)```.*?```")
	mdLinkRe    = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdMarkRe    = regexp.MustCompile("[*_`#>|]+")
)

// speakable strips Markdown and code so "say" reads prose.
func speakable(s string) string {
	s = codeFenceRe.ReplaceAllString(s, " (code omitted) ")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdMarkRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// preferredRegion is the macOS voice locale tried first for each language.
var preferredRegion = map[string]string{"fr": "fr_FR", "es": "es_ES", "pt": "pt_BR", "it": "it_IT", "de": "de_DE"}

// voiceSpeaks tells whether a voice from the Voice menu, "Name (fr_FR)",
// is a macOS voice for the language.
func voiceSpeaks(voice, lang string) bool {
	if kokoroVoiceID(voice) != "" || !strings.HasSuffix(voice, ")") {
		return false
	}
	i := strings.LastIndex(voice, " (")
	return i > 0 && strings.HasPrefix(voice[i+2:], lang)
}

// voiceFor picks a macOS voice for the language, the usual region first.
func voiceFor(voices []string, lang string) string {
	pick := ""
	for _, v := range voices {
		if !voiceSpeaks(v, lang) {
			continue
		}
		if strings.Contains(v, "("+preferredRegion[lang]+")") {
			return v
		}
		if pick == "" {
			pick = v
		}
	}
	return pick
}
