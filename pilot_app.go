package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed pilot/pilot.swift
var pilotSwift string

// selfBundleID is Owlbright's bundle id (kept from its first name so
// permissions carry over).
const selfBundleID = appBundleID

//go:embed pilot/Info.plist
var pilotInfoPlist string

// pilotBin returns the compiled helper, building it on first use. Tests
// replace it.
var pilotBin = func(dir string) (string, error) {
	sum := sha256.Sum256([]byte(pilotSwift + pilotInfoPlist))
	bin := filepath.Join(dir, "bin", "owlbright-pilot-"+hex.EncodeToString(sum[:4]))
	if _, err := os.Stat(bin); err == nil {
		return bin, nil
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(filepath.Dir(bin), "pilot.swift")
	if err := os.WriteFile(src, []byte(pilotSwift), 0o644); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// The helper uses the microphone and speech recognition, which need
	// usage descriptions; a plain program carries them in an embedded plist.
	plist := filepath.Join(filepath.Dir(bin), "pilot-Info.plist")
	if err := os.WriteFile(plist, []byte(pilotInfoPlist), 0o644); err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, "xcrun", "swiftc", "-O", src, "-o", bin+".tmp",
		"-Xlinker", "-sectcreate", "-Xlinker", "__TEXT", "-Xlinker", "__info_plist", "-Xlinker", plist).CombinedOutput()
	if err != nil {
		_ = os.Remove(bin + ".tmp")
		return "", fmt.Errorf("couldn't build the Pilot helper (needs the Xcode command line tools): %s", lastLine(string(out), err))
	}
	if err := os.Rename(bin+".tmp", bin); err != nil {
		return "", err
	}
	return bin, nil
}

// ---- helper process ----

type helperEvent struct {
	Event  string `json:"event"`
	Text   string `json:"text"`
	Answer string `json:"answer"`
	Reason string `json:"reason"`
	On     bool   `json:"on"`
	// Live mode microphone chunks ("audio" events): base64 PCM and its rate.
	PCM  string `json:"pcm"`
	Rate int    `json:"rate"`
	// Wav is a recording of a finished utterance, for the careful whisper pass.
	Wav  string `json:"wav"`
	Mode string `json:"mode"`
}

type helperReply struct {
	ID     *int            `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
	Event  string          `json:"event"`
}

type pilotHelper struct {
	kill    func()
	stdin   io.WriteCloser
	mu      sync.Mutex
	next    int
	pending map[int]chan helperReply
	done    chan struct{}
}

// startPilotHelper runs the helper as a child program (development builds
// without the bundled helper app).
func startPilotHelper(bin, logPath, lang string, onEvent func(helperEvent)) (*pilotHelper, error) {
	cmd := exec.Command(bin, "--lang", lang)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			cmd.Stderr = f
			defer f.Close()
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return newPilotHelper(stdout, stdin, func() { _ = cmd.Wait() }, func() { killGroup(cmd) }, onEvent), nil
}

// startPilotApp opens "Owlbright Pilot.app" as its own app and talks to it
// over a socket. macOS then gives permissions to that app, which only
// changes when Pilot's own code does, so rebuilding Owlbright keeps them.
func startPilotApp(app, sock, lang string, onEvent func(helperEvent)) (*pilotHelper, error) {
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	defer func() {
		ln.Close()
		_ = os.Remove(sock)
	}()
	if out, err := pilotRun("open", "-n", "-g", "-a", app, "--args", "--lang", lang, "--connect", sock); err != nil {
		return nil, fmt.Errorf("couldn't start Owlbright Pilot: %s", lastLine(out, err))
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		_ = ul.SetDeadline(time.Now().Add(20 * time.Second))
	}
	conn, err := ln.Accept()
	if err != nil {
		return nil, errors.New("Owlbright Pilot didn't start. Try turning Pilot off and on again")
	}
	return newPilotHelper(conn, conn, func() {}, func() { _ = conn.Close() }, onEvent), nil
}

func newPilotHelper(r io.Reader, w io.WriteCloser, wait, kill func(), onEvent func(helperEvent)) *pilotHelper {
	h := &pilotHelper{kill: kill, stdin: w, pending: map[int]chan helperReply{}, done: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
		for sc.Scan() {
			var rep helperReply
			if json.Unmarshal(sc.Bytes(), &rep) != nil {
				continue
			}
			if rep.Event != "" {
				var ev helperEvent
				_ = json.Unmarshal(sc.Bytes(), &ev)
				if onEvent != nil {
					go onEvent(ev)
				}
				continue
			}
			if rep.ID == nil {
				continue
			}
			h.mu.Lock()
			ch := h.pending[*rep.ID]
			delete(h.pending, *rep.ID)
			h.mu.Unlock()
			if ch != nil {
				ch <- rep
			}
		}
		wait()
		close(h.done)
		h.mu.Lock()
		for id, ch := range h.pending {
			delete(h.pending, id)
			ch <- helperReply{Error: "the Pilot helper stopped"}
		}
		h.mu.Unlock()
	}()
	return h
}

// pilotRun runs a command and returns its output; tests replace it.
var pilotRun = func(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return string(out), err
}

// pilotAppPaths returns the helper app inside Owlbright.app and where it is
// installed for use.
var pilotAppPaths = func() (bundled, installed string) {
	if exe, err := os.Executable(); err == nil {
		bundled = filepath.Join(filepath.Dir(exe), "..", "Resources", "Owlbright Pilot.app")
	}
	home, _ := os.UserHomeDir()
	return bundled, filepath.Join(home, "Applications", "Owlbright Pilot.app")
}

var bundleVersionRe = regexp.MustCompile(`<key>CFBundleVersion</key>\s*<string>([^<]*)</string>`)

func appBundleVersion(app string) string {
	b, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := bundleVersionRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// installPilotApp copies the bundled helper app to ~/Applications when it is
// new or changed, and returns where it is. It returns "" when this build has
// no helper app (development builds).
func installPilotApp() (string, error) {
	bundled, installed := pilotAppPaths()
	if bundled == "" {
		return "", nil
	}
	if fi, err := os.Stat(bundled); err != nil || !fi.IsDir() {
		return "", nil
	}
	want := appBundleVersion(bundled)
	if want != "" && appBundleVersion(installed) == want {
		return installed, nil // unchanged: macOS keeps its permissions
	}
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		return "", err
	}
	_ = os.RemoveAll(installed)
	if out, err := pilotRun("ditto", bundled, installed); err != nil {
		return "", fmt.Errorf("couldn't install Owlbright Pilot: %s", lastLine(out, err))
	}
	// A temporary (ad-hoc) signature changes with the code, so old permission
	// entries no longer match; clear them so macOS asks cleanly.
	if out, _ := pilotRun("codesign", "-dv", installed); strings.Contains(out, "Signature=adhoc") {
		_, _ = pilotRun("tccutil", "reset", "All", pilotBundleID)
	}
	return installed, nil
}

func (h *pilotHelper) alive() bool {
	select {
	case <-h.done:
		return false
	default:
		return true
	}
}

// Call sends one command and waits for its answer.
func (h *pilotHelper) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	ch := make(chan helperReply, 1)
	h.mu.Lock()
	if !h.alive() {
		h.mu.Unlock()
		return nil, errors.New("the Pilot helper isn't running")
	}
	h.next++
	id := h.next
	h.pending[id] = ch
	line, _ := json.Marshal(map[string]any{"id": id, "cmd": cmd, "args": args})
	_, err := h.stdin.Write(append(line, '\n'))
	h.mu.Unlock()
	if err != nil {
		return nil, errors.New("the Pilot helper isn't running")
	}
	timeout := 20 * time.Second
	if cmd == "permissions" {
		timeout = 2 * time.Minute
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		if !r.OK {
			if r.Error == "" {
				r.Error = "the helper couldn't do that"
			}
			return nil, errors.New(r.Error)
		}
		return r.Result, nil
	case <-ctx.Done():
		h.forget(id)
		return nil, ctx.Err()
	case <-t.C:
		h.forget(id)
		return nil, fmt.Errorf("the app didn't answer in time (%s)", cmd)
	}
}

func (h *pilotHelper) forget(id int) {
	h.mu.Lock()
	delete(h.pending, id)
	h.mu.Unlock()
}

// ui sends a command to the floating bar without waiting long.
func (h *pilotHelper) ui(cmd string, args map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = h.Call(ctx, cmd, args)
}

func (h *pilotHelper) Close() {
	h.mu.Lock()
	_ = h.stdin.Close()
	h.mu.Unlock()
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
		h.kill()
		<-h.done
	}
}

// ---- state shown in the app ----

// PilotState is what the Pilot panel shows.
type PilotState struct {
	Enabled       bool         `json:"enabled"`
	Ready         bool         `json:"ready"`
	Building      bool         `json:"building"`
	Accessibility bool         `json:"accessibility"`
	Screen        bool         `json:"screen"`
	Running       bool         `json:"running"`
	Task          string       `json:"task"`
	Waiting       string       `json:"waiting"` // "" | approve | question
	Prompt        string       `json:"prompt"`
	AskApp        string       `json:"askApp"` // app the approval is about
	Listening     bool         `json:"listening"`
	Error         string       `json:"error"`
	Log           []PilotEvent `json:"log"`
	// AXPane names the System Settings list that holds Pilot's control
	// permission on this macOS version.
	AXPane string `json:"axPane"`
}

type pilotManager struct {
	mu        sync.Mutex
	warmAt    time.Time // last warm-up, see pilotWarm
	ctxTokens int       // context the Pilot model is loaded with, if known
	ctxModel  string
	helper    *pilotHelper
	building  bool
	err       string
	ax, scr   bool
	cancel    context.CancelFunc
	running   bool
	task      string
	waiting   string
	prompt    string
	listening bool
	answers   chan string
	log       []PilotEvent
	startOnce sync.Mutex

	inbox      []string
	lastActive time.Time
	voiceErr   string // why Apple's live voice can't be used; whisper is used then
	recording  bool   // whisper fallback is recording
	lastTask   string
	lastResult string
	lastEnd    time.Time
	heardAt    time.Time // last speech, for turning the mic off when idle
	voiceTask  bool      // the running task was spoken, so the result is read aloud
	source     string    // who gave the running task: "phone", "schedule" or ""
	testRun    bool      // the running task is from the test set
	askApp     string    // app named in the next approval
	askingApp  string    // app named in the approval on screen
	askRect    []int     // screen rectangle the next approval is about
	askLabel   string    // name of the control it is about

	pilotMore
}

func (a *App) pilotState() PilotState {
	m := &a.pilot
	m.mu.Lock()
	defer m.mu.Unlock()
	log := make([]PilotEvent, len(m.log))
	copy(log, m.log)
	return PilotState{
		Enabled: a.GetSettings().Pilot.Enabled, Ready: m.helper != nil && m.helper.alive(), Building: m.building,
		Accessibility: m.ax, Screen: m.scr, Running: m.running, Task: m.task, Waiting: m.waiting,
		Prompt: m.prompt, AskApp: m.askingApp, Listening: m.listening, Error: m.err, Log: log,
		AXPane: axPaneName(macOSVersion()),
	}
}

var macVer struct {
	once sync.Once
	v    string
}

func macOSVersion() string {
	macVer.once.Do(func() {
		out, _ := exec.Command("sw_vers", "-productVersion").Output()
		macVer.v = strings.TrimSpace(string(out))
	})
	return macVer.v
}

// axPaneName: macOS 27.0 to 27.2 call the Accessibility list "Device Control
// and Data Access"; 27.3 brings the Accessibility name back.
func axPaneName(ver string) string {
	var major, minor int
	fmt.Sscanf(ver, "%d.%d", &major, &minor)
	if major == 27 && minor < 3 {
		return "Device Control and Data Access"
	}
	return "Accessibility"
}

func (a *App) pilotChanged() { a.emit("pilot:state", a.pilotState()) }

func (a *App) pilotLog(ev PilotEvent) {
	if ev.Time == 0 {
		ev.Time = time.Now().UnixMilli()
	}
	m := &a.pilot
	m.mu.Lock()
	m.log = append(m.log, ev)
	if len(m.log) > 300 {
		m.log = m.log[len(m.log)-300:]
	}
	h := m.helper
	m.mu.Unlock()
	if h != nil {
		switch ev.Kind {
		case "step":
			h.ui("ui.step", map[string]any{"text": ev.Text})
			h.ui("ui.status", map[string]any{"text": fmt.Sprintf("Step %d: %s", ev.Step, ev.Text)})
		case "status", "start", "redirect":
			h.ui("ui.status", map[string]any{"text": ev.Text})
		case "done":
			took := ""
			if ev.Ms > 0 {
				took = fmt.Sprintf(" in %.0fs", float64(ev.Ms)/1000)
			}
			h.ui("ui.status", map[string]any{"text": "Done" + took + ". " + ev.Text})
		case "error":
			h.ui("ui.status", map[string]any{"text": "Couldn't finish: " + ev.Text})
		case "stopped":
			h.ui("ui.status", map[string]any{"text": "Stopped."})
		}
	}
	a.pilotChanged()
}

// PilotStatus returns Pilot's state for the panel.
func (a *App) PilotStatus() PilotState { return a.pilotState() }

// applyPilot starts or stops the helper to match the settings.
func (a *App) applyPilot(cfg PilotConfig) {
	if cfg.Enabled {
		_, _ = a.pilotHelper()
		return
	}
	a.PilotStop()
	m := &a.pilot
	m.mu.Lock()
	h := m.helper
	m.helper = nil
	m.mu.Unlock()
	if h != nil {
		h.Close()
	}
	a.pilotChanged()
}

// pilotHelper returns the running helper, building and starting it if needed.
func (a *App) pilotHelper() (*pilotHelper, error) {
	m := &a.pilot
	m.startOnce.Lock()
	defer m.startOnce.Unlock()
	m.mu.Lock()
	if m.helper != nil && m.helper.alive() {
		h := m.helper
		m.mu.Unlock()
		return h, nil
	}
	m.building, m.err = true, ""
	m.mu.Unlock()
	a.pilotChanged()

	h, err := func() (*pilotHelper, error) {
		if a.store == nil {
			return nil, errors.New("storage isn't ready")
		}
		app, err := installPilotApp()
		if err != nil {
			return nil, err
		}
		if app != "" {
			sock := filepath.Join(os.TempDir(), fmt.Sprintf("owlbright-pilot-%d.sock", os.Getpid()))
			return startPilotApp(app, sock, a.replyLanguage(), a.onPilotEvent)
		}
		bin, err := pilotBin(a.store.Dir())
		if err != nil {
			return nil, err
		}
		return startPilotHelper(bin, filepath.Join(a.store.Dir(), "pilot.log"), a.replyLanguage(), a.onPilotEvent)
	}()
	m.mu.Lock()
	m.building = false
	if err != nil {
		m.err = err.Error()
	} else {
		m.helper = h
	}
	m.mu.Unlock()
	if err == nil {
		a.pilotRefreshPermissions(h)
	}
	a.pilotChanged()
	return h, err
}

func (a *App) pilotRefreshPermissions(h *pilotHelper) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := h.Call(ctx, "ping", nil)
	if err != nil {
		return
	}
	var v struct {
		Accessibility bool `json:"accessibility"`
		Screen        bool `json:"screen"`
	}
	_ = json.Unmarshal(raw, &v)
	m := &a.pilot
	m.mu.Lock()
	m.ax, m.scr = v.Accessibility, v.Screen
	m.mu.Unlock()
}

// PilotPermissions asks macOS for Accessibility and Screen Recording, and
// opens the System Settings page for whichever is still missing.
func (a *App) PilotPermissions() (PilotState, error) {
	h, err := a.pilotHelper()
	if err != nil {
		return a.pilotState(), err
	}
	_, _ = h.Call(context.Background(), "permissions", nil)
	a.pilotRefreshPermissions(h)
	st := a.pilotState()
	pane := ""
	if !st.Accessibility {
		pane = "accessibility"
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
	} else if !st.Screen {
		pane = "screen"
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Run()
	}
	if pane != "" {
		// A small panel beside System Settings holds Pilot's icon to drag
		// into the list and a reset button; it closes itself once allowed.
		_, _ = h.Call(context.Background(), "ui.permhelp", map[string]any{"pane": pane})
	}
	a.pilotChanged()
	return st, nil
}

// pilotPermReset runs when the user presses "Reset and reopen" beside System
// Settings: the switch is on but macOS doesn't see it (a stale entry from an
// older build). It clears Owlbright Pilot's own entries, restarts the helper
// and asks again.
func (a *App) pilotPermReset() {
	_, _ = pilotRun("tccutil", "reset", "All", pilotBundleID)
	a.pilot.mu.Lock()
	h := a.pilot.helper
	a.pilot.helper = nil
	a.pilot.mu.Unlock()
	if h != nil {
		h.Close()
	}
	_, _ = a.PilotPermissions()
}

// PilotRecheck reads the permissions again (after the user changed them).
func (a *App) PilotRecheck() PilotState {
	a.pilot.mu.Lock()
	h, running := a.pilot.helper, a.pilot.running
	a.pilot.mu.Unlock()
	if h != nil {
		a.pilotRefreshPermissions(h)
	}
	// macOS only tells a running program about a new Screen Recording grant
	// after it restarts, so restart the helper if something still looks off.
	if st := a.pilotState(); h != nil && !running && (!st.Accessibility || !st.Screen) {
		a.pilot.mu.Lock()
		a.pilot.helper = nil
		a.pilot.mu.Unlock()
		h.Close()
		if nh, err := a.pilotHelper(); err == nil {
			a.pilotRefreshPermissions(nh)
		}
	}
	a.pilotChanged()
	return a.pilotState()
}

// onPilotEvent handles the floating bar: typed tasks, voice, Stop and answers.
func (a *App) onPilotEvent(ev helperEvent) {
	m := &a.pilot
	switch ev.Event {
	case "audio":
		a.liveAudio(ev)
		return
	case "live_toggle":
		a.LiveToggle()
		return
	case "submit":
		if a.liveOn() {
			a.liveSendText(ev.Text)
			return
		}
		a.pilotInput(ev.Text, false)
	case "speech":
		m.mu.Lock()
		m.heardAt = time.Now()
		m.mu.Unlock()
		a.pilotSpeechEvent(ev.Text, ev.Wav)
	case "partial":
		m.mu.Lock()
		m.heardAt = time.Now()
		m.mu.Unlock()
	case "stop":
		a.PilotStop()
		a.liveStop("")
	case "answer":
		a.PilotAnswer(ev.Answer)
	case "talk_down":
		a.pilotTalk(true)
	case "talk_up":
		a.pilotTalk(false)
	case "summon":
		go a.pilotWarm()
		if a.GetSettings().Pilot.HandsFree {
			a.pilotListen(true)
		}
	case "dismiss":
		a.pilotListen(false)
	case "mic_toggle":
		m.mu.Lock()
		on := m.listening || m.recording
		m.mu.Unlock()
		a.pilotListen(!on)
	case "listening":
		m.mu.Lock()
		m.listening = ev.On
		if ev.On {
			m.heardAt = time.Now()
		}
		m.mu.Unlock()
		a.pilotChanged()
	case "voice_unavailable":
		m.mu.Lock()
		m.voiceErr = ev.Reason
		m.mu.Unlock()
		a.pilotLog(PilotEvent{Kind: "status", Text: "Live voice is off: " + ev.Reason + ". Using whisper instead."})
		// Carry on with whisper: record now, and the mic button or ⌥Space
		// stops and sends.
		a.pilotListen(true)
	case "user_active":
		m.mu.Lock()
		m.lastActive = time.Now()
		m.mu.Unlock()
	case "screen_locked":
		a.liveStop("the screen locked")
		m.mu.Lock()
		running := m.running
		m.mu.Unlock()
		if running {
			a.pilotLog(PilotEvent{Kind: "status", Text: "The screen locked, so I stopped."})
			a.PilotStop()
		}
	case "open_main":
		if a.ctx != nil {
			runtime.WindowShow(a.ctx)
		}
	case "perm_reset":
		go a.pilotPermReset()
	case "perm_granted":
		go a.PilotRecheck()
	default:
		a.onPilotEventMore(ev)
	}
}

// pilotListen turns listening on or off: Apple's live voice when it works,
// otherwise a whisper recording that the next press stops.
func (a *App) pilotListen(on bool) {
	m := &a.pilot
	m.mu.Lock()
	h, voiceErr, recording := m.helper, m.voiceErr, m.recording
	m.mu.Unlock()
	if h == nil {
		return
	}
	if on && a.liveOn() {
		return // Live mode has the microphone
	}
	if voiceErr != "" {
		if on && !recording {
			a.pilotTalk(true)
		} else if !on && recording {
			go a.pilotTalk(false)
		}
		return
	}
	if on {
		h.ui("voice.start", map[string]any{"locale": a.GetSettings().Voice.Language, "record": a.wantWhisperRecording()})
		go a.pilotIdleMic()
	} else {
		h.ui("voice.stop", nil)
	}
}

// pilotIdleMic turns the microphone off after a quiet minute when Pilot isn't
// working, so it isn't left listening by accident.
func (a *App) pilotIdleMic() {
	m := &a.pilot
	for {
		time.Sleep(2 * time.Second)
		m.mu.Lock()
		on, running, waiting, heard := m.listening, m.running, m.waiting, m.heardAt
		m.mu.Unlock()
		if !on {
			return
		}
		if !running && waiting == "" && time.Since(heard) > 60*time.Second {
			a.pilotListen(false)
			return
		}
	}
}

var (
	// Spoken answers in English, French, Spanish, Portuguese, Italian and
	// German. Words end at a space or punctuation, since \b doesn't see
	// accented letters.
	yesRe  = regexp.MustCompile(`(?i)^(yes|yeah|yep|sure|ok|okay|allow|go ahead|do it|go|fine|please do|confirm|oui|ouais|d'accord|vas-y|allez-y|autorise|autoriser|sí|claro|vale|dale|adelante|permitir|permite|sim|pode|permita|sì|certo|va bene|vai|procedi|consenti|ja|klar|erlauben|erlaube)(?:$|[\s,.!?])`)
	allRe  = regexp.MustCompile(`(?i)(allow all|yes to all|all of them|don't ask again|do all|tout autoriser|autorise tout|oui à tout|oui pour tout|permitir todo|permite todo|sí a todo|permitir tudo|sim para tudo|consenti tutto|sì a tutto|alles erlauben|alle erlauben|ja zu allem)(?:$|[\s,.!?])`)
	noRe   = regexp.MustCompile(`(?i)^(no|nope|skip|don't|do not|not that|nah|non|pas ça|passe|ignore|salta|saltar|omitir|não|nao|pula|pular|ignorar|ignora|nein|nicht|überspringen|überspring)(?:$|[\s,.!?])`)
	stopRe = regexp.MustCompile(`(?i)^(stop|cancel|abort|never ?mind|quit|halt|arrête|arrête-toi|annule|annuler|para|parar|detente|detén|cancela|cancelar|pare|cancele|fermati|ferma|basta|annulla|stopp|abbrechen|hör auf|aufhören)[.!]*$`)
)

// pilotSpeech handles a finished spoken sentence.
func (a *App) pilotSpeech(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m := &a.pilot
	m.mu.Lock()
	waiting, running := m.waiting, m.running
	m.mu.Unlock()
	if running && stopRe.MatchString(text) {
		a.PilotStop()
		return
	}
	if waiting == "approve" {
		switch {
		case allRe.MatchString(text):
			a.PilotAnswer("allow_all")
		case yesRe.MatchString(text):
			a.PilotAnswer("allow")
		case noRe.MatchString(text):
			a.PilotAnswer("skip")
		case stopRe.MatchString(text):
			a.PilotAnswer("stop")
		default:
			// Anything else is an instruction: skip this action and pass it on.
			m.mu.Lock()
			m.inbox = append(m.inbox, text)
			m.mu.Unlock()
			a.PilotAnswer("skip")
		}
		return
	}
	a.pilotInput(text, false)
}

// pilotInput is text from the bar or from voice: an answer if Pilot asked a
// question, otherwise a new task.
func (a *App) pilotInput(text string, fromWindow bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m := &a.pilot
	m.mu.Lock()
	waiting, running := m.waiting, m.running
	m.mu.Unlock()
	if waiting != "" {
		a.PilotAnswer(text)
		return
	}
	if running {
		m.mu.Lock()
		m.inbox = append(m.inbox, text)
		m.mu.Unlock()
		a.pilotLog(PilotEvent{Kind: "redirect", Text: "Got it: " + text})
		return
	}
	if err := a.startPilot(text, fromWindow, isShowMe(text)); err != nil {
		a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
	}
}

func (a *App) pilotTalk(down bool) {
	m := &a.pilot
	h := func() *pilotHelper { m.mu.Lock(); defer m.mu.Unlock(); return m.helper }()
	setListening := func(on bool) {
		m.mu.Lock()
		m.listening = on
		m.recording = on
		m.mu.Unlock()
		if h != nil {
			h.ui("ui.listening", map[string]any{"on": on})
		}
		a.pilotChanged()
	}
	if down {
		if err := a.StartRecording(); err != nil {
			a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
			return
		}
		setListening(true)
		if h != nil {
			h.ui("ui.status", map[string]any{"text": "Recording with whisper… press the mic button (or ⌥Space) when you're done. If you're holding ⌥⇧Space, just let go."})
		}
		return
	}
	m.mu.Lock()
	was := m.listening
	m.mu.Unlock()
	if !was {
		return
	}
	setListening(false)
	if h != nil {
		h.ui("ui.status", map[string]any{"text": "Transcribing…"})
	}
	text, err := a.StopRecording()
	if err != nil {
		a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
		return
	}
	a.pilotSpeech(text)
}

// PilotRun starts a task typed in the Owlbright window. The window hides so
// the app you were using comes back to the front.
func (a *App) PilotRun(task string) error {
	if strings.TrimSpace(task) == "" {
		return errors.New("type what Pilot should do")
	}
	return a.startPilot(task, true, isShowMe(task))
}

// PilotShowMe starts a task in show-me mode: Pilot points, you click.
func (a *App) PilotShowMe(task string) error {
	if strings.TrimSpace(task) == "" {
		return errors.New("type what you'd like to learn")
	}
	return a.startPilot(task, true, true)
}

// PilotSay passes an instruction to the running task, or answers its question.
func (a *App) PilotSay(text string) { a.pilotInput(text, false) }

func (a *App) startPilot(task string, fromWindow, show bool) error {
	return a.startPilotFrom(task, "", fromWindow, show)
}

// startPilotFrom is startPilot for a task from the phone or a schedule
// (source "phone" or "schedule"), whose questions and result also go to the
// phone as notifications.
func (a *App) startPilotFrom(task, source string, fromWindow, show bool) error {
	cfg := a.GetSettings().Pilot
	if !cfg.Enabled {
		return errors.New("Pilot is off. Turn it on in the Pilot panel")
	}
	m := &a.pilot
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("Pilot is already working on a task")
	}
	cfg, show = a.pilotApplyOverride(cfg, show)
	ctx, cancel := context.WithCancel(context.Background())
	m.running, m.task, m.cancel, m.err = true, task, cancel, ""
	m.voiceTask = !fromWindow && time.Since(m.heardAt) < 15*time.Second
	m.source = source
	m.answers = make(chan string, 1)
	m.log = nil
	m.inbox = nil
	earlier := ""
	if m.lastTask != "" && time.Since(m.lastEnd) < 5*time.Minute {
		earlier = fmt.Sprintf("the user asked %q and you finished with: %s", m.lastTask, m.lastResult)
	}
	m.mu.Unlock()
	if fromWindow && a.ctx != nil {
		runtime.Hide(a.ctx)
	}
	go a.runPilot(ctx, cfg, task, earlier, fromWindow, show)
	a.pilotChanged()
	return nil
}

// PilotStop stops the running task.
func (a *App) PilotStop() {
	m := &a.pilot
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// PilotAnswer answers Pilot: allow, skip or stop for an approval, or any
// text for a question.
func (a *App) PilotAnswer(answer string) {
	m := &a.pilot
	m.mu.Lock()
	ch, waiting := m.answers, m.waiting
	m.mu.Unlock()
	if waiting == "" || ch == nil {
		return
	}
	select {
	case ch <- answer:
	default:
	}
}

// pilotApprove asks before one action. app names the app it's in, so the
// approval card can offer "allow in this app for the rest of the task".
func (a *App) pilotApprove(ctx context.Context, prompt, app string) (string, error) {
	a.pilot.mu.Lock()
	a.pilot.askApp = app
	a.pilot.mu.Unlock()
	return a.pilotWait(ctx, "approve", prompt)
}

// pilotWait shows a prompt and waits for the answer.
func (a *App) pilotWait(ctx context.Context, kind, prompt string) (string, error) {
	m := &a.pilot
	m.mu.Lock()
	m.waiting, m.prompt = kind, prompt
	ch, h, app := m.answers, m.helper, m.askApp
	notify := pilotNotifies(m.source)
	rect, label := m.askRect, m.askLabel
	m.askApp, m.askingApp, m.askRect, m.askLabel = "", app, nil, ""
	// Drop a stale answer.
	select {
	case <-ch:
	default:
	}
	m.mu.Unlock()
	if h != nil {
		if kind == "approve" {
			h.ui("ui.status", map[string]any{"text": "Waiting for your OK"})
			h.ui("ui.ask", approvalCardArgs(prompt, app, rect, label, a.GetSettings().Pilot))
		} else {
			h.ui("ui.status", map[string]any{"text": prompt + "\nType your answer below (or hold ⌥⇧Space to say it)."})
			h.ui("ui.show", map[string]any{"focus": true})
		}
	}
	a.pilotChanged()
	if notify {
		// Generic text: the question itself could be private and would show
		// on a locked phone.
		if kind == "approve" {
			a.phoneNotify("Pilot needs your OK", "Tap to see the step and answer.", "pilot-ask")
		} else {
			a.phoneNotify("Pilot has a question", "Tap to answer.", "pilot-ask")
		}
	}
	defer func() {
		m.mu.Lock()
		m.waiting, m.prompt, m.askingApp = "", "", ""
		m.mu.Unlock()
		if h != nil && kind == "approve" {
			h.ui("ui.endAsk", nil)
		}
		a.pilotChanged()
	}()
	var timeout <-chan time.Time
	if secs := a.GetSettings().Pilot.ApprovalTimeoutSec; kind == "approve" && secs > 0 {
		t := time.NewTimer(time.Duration(secs) * time.Second)
		defer t.Stop()
		timeout = t.C
	}
	select {
	case ans := <-ch:
		return ans, nil
	case <-timeout:
		// Nobody answered: the step is skipped, never allowed.
		a.pilotLog(PilotEvent{Kind: "status", Text: "No answer in time, so I skipped that step."})
		return "skip", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a *App) pilotModel(cfg PilotConfig) (Endpoint, string, error) {
	st := a.GetSettings()
	id := cfg.EndpointID
	if id == "" {
		id = st.ActiveEndpoint
	}
	ep, err := a.endpoint(id)
	if err != nil {
		return Endpoint{}, "", errors.New("pick a model for Pilot in its settings")
	}
	model := cfg.Model
	if model == "" && id == st.ActiveEndpoint {
		model = st.ActiveModel
	}
	if model == "" {
		model = ep.Model
	}
	return ep, model, nil
}

func (a *App) runPilot(ctx context.Context, cfg PilotConfig, task, earlier string, fromWindow, show bool) {
	m := &a.pilot
	shot := filepath.Join(os.TempDir(), fmt.Sprintf("owlbright-pilot-%d.jpg", os.Getpid()))
	var h *pilotHelper
	defer func() {
		_ = os.Remove(shot)
		m.mu.Lock()
		m.running, m.cancel, m.waiting, m.prompt = false, nil, "", ""
		m.mu.Unlock()
		if h != nil {
			h.ui("ui.running", map[string]any{"on": false})
			h.ui("ui.border", map[string]any{"on": false})
			h.ui("ui.clearMark", nil)
		}
		a.pilotChanged()
	}()
	a.pilotLog(PilotEvent{Kind: "start", Text: "Working on: " + task})

	h, err := a.pilotHelper()
	if err != nil {
		a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
		return
	}
	h.ui("ui.running", map[string]any{"on": true})
	h.ui("ui.show", map[string]any{"focus": false})
	h.ui("ui.status", map[string]any{"text": "Working on: " + task + "\nEsc stops me."})
	if !show && cfg.Mode != modeDryRun {
		h.ui("ui.border", map[string]any{"on": true})
	}
	if err := a.pilotEnsurePermissions(ctx, h, cfg); err != nil {
		if ctx.Err() != nil {
			a.pilotLog(PilotEvent{Kind: "stopped", Text: "Stopped."})
		} else {
			a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
		}
		return
	}
	if fromWindow {
		// Let the window hide and the previous app come to the front.
		_ = sleepCtx(ctx, 700*time.Millisecond)
	}

	ep, model, fast, err := a.pilotResolve(ctx, cfg)
	if err != nil {
		a.pilotLog(PilotEvent{Kind: "error", Text: err.Error() + "."})
		return
	}
	if isCLIModel(ep) {
		a.pilotLog(PilotEvent{Kind: "status", Text: "Heads up: " + ep.Name + " runs in the cloud, so what Pilot sees on your screen is sent there and counts toward your own plan."})
	} else if isCloud(ep) {
		a.pilotLog(PilotEvent{Kind: "status", Text: "Heads up: " + ep.Name + " runs in the cloud, so what Pilot sees on your screen is sent there and billed to your API account."})
	} else if !isLocalEndpoint(ep) {
		a.pilotLog(PilotEvent{Kind: "status", Text: "Heads up: " + ep.Name + " isn't on this Mac, so what's on your screen is sent to it."})
	}
	release, err := a.prepareEndpoint(ctx, ep, func(s string) { a.pilotLog(PilotEvent{Kind: "status", Text: s}) })
	defer release()
	if err != nil {
		if ctx.Err() != nil {
			a.pilotLog(PilotEvent{Kind: "stopped", Text: "Stopped."})
		} else {
			a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
		}
		return
	}
	// Room for the whole task, so history grows without being rewritten.
	// Checked every task (one local request): LM Studio unloads an idle
	// model and reloads it on the next request with its default 8K context,
	// which overflowed on Excel steps while Pilot still counted on 16K.
	if ep.Kind == "lmstudio" {
		n, err := lmEnsureContext(ctx, ep, model, pilotContext, func(s string) { a.pilotLog(PilotEvent{Kind: "status", Text: s}) })
		if ctx.Err() != nil {
			a.pilotLog(PilotEvent{Kind: "stopped", Text: "Stopped."})
			return
		}
		if err != nil {
			log.Printf("pilot: %v", err)
		}
		if n > 0 {
			m.mu.Lock()
			m.ctxTokens, m.ctxModel = n, model
			m.mu.Unlock()
		}
	}
	opt := pilotOptions(cfg, ep, model)
	fastOpt := opt
	fastOpt.Model = fast
	call := func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool) (modelTurn, error) {
		if fast != "" && !strong {
			t, err := a.chat.completeTools(ctx, ep, fastOpt, msgs, tools)
			if err == nil || ctx.Err() != nil {
				return t, err
			}
			// If the small model fails to load or answer, use the main one.
		}
		if strong && opt.Thinking == "off" {
			// After a mistake or a loop, think a little before the next
			// step: with thinking off the model repeats itself more.
			rec := opt
			rec.Thinking, rec.MaxTokens = "low", 1200 // 4000 let one step think for 75 s
			return a.chat.completeTools(ctx, ep, rec, msgs, tools)
		}
		return a.chat.completeTools(ctx, ep, opt, msgs, tools)
	}
	agent := &pilotAgent{
		io:    h,
		cfg:   cfg,
		lang:  a.replyLanguage(),
		show:  show,
		extra: a.pilotExtra(),
		model: func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool) (modelTurn, error) {
			t, err := call(ctx, msgs, tools, strong)
			if err != nil && ctx.Err() == nil && ep.Kind == "lmstudio" && strings.Contains(strings.ToLower(err.Error()), "context length") {
				// Reloaded behind our back with a smaller context: load it
				// with room again and retry once.
				if n, lerr := lmEnsureContext(ctx, ep, model, pilotContext, func(s string) { a.pilotLog(PilotEvent{Kind: "status", Text: s}) }); lerr == nil && n >= pilotContext {
					return call(ctx, msgs, tools, strong)
				}
			}
			return t, err
		},
		inbox: func() []string {
			m.mu.Lock()
			defer m.mu.Unlock()
			out := m.inbox
			m.inbox = nil
			return out
		},
		lastActive: func() time.Time {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.lastActive
		},
		report:  a.pilotLog,
		approve: func(ctx context.Context, q, app string) (string, error) { return a.pilotApprove(ctx, q, app) },
		askUser: func(ctx context.Context, q string) (string, error) {
			m.mu.Lock()
			test := m.testRun
			m.mu.Unlock()
			if test {
				return "stop", nil // nobody answers during the test set: end the task and move on
			}
			return a.pilotWait(ctx, "question", q)
		},
		openApp: openMacApp,
		openURL: func(u string) error { return exec.Command("open", u).Run() },
		openURLIn: func(u, app string) error {
			p := findApp(app)
			if p == "" {
				return fmt.Errorf("can't find an app called %q", app)
			}
			return exec.Command("open", "-a", p, u).Run()
		},
		selfID:   selfBundleID,
		shotPath: shot,
	}
	agent.approve = func(ctx context.Context, q, app string) (string, error) {
		m.mu.Lock()
		m.askRect, m.askLabel = agent.askRect, agent.askLabel
		m.mu.Unlock()
		return a.pilotApprove(ctx, q, app)
	}
	agent.ground = a.pilotGround(cfg, ep)
	m.mu.Lock()
	agent.spoken = m.voiceTask
	m.mu.Unlock()
	a.pilotSetupAgent(agent, cfg, h, ep, opt, fastOpt, fast)
	started := time.Now()
	summary, err := a.pilotRunTask(ctx, agent, task, earlier)
	m.mu.Lock()
	m.lastTask, m.lastResult, m.lastEnd = task, summary, time.Now()
	if err != nil && summary == "" {
		m.lastResult = "it stopped before finishing"
	}
	m.mu.Unlock()
	switch {
	case errors.Is(err, errPilotStopped) || ctx.Err() != nil:
		a.pilotLog(PilotEvent{Kind: "stopped", Text: "Stopped."})
	case err != nil:
		m.mu.Lock()
		m.err = err.Error()
		m.mu.Unlock()
		a.pilotLog(PilotEvent{Kind: "error", Text: err.Error()})
	default:
		if summary == "" {
			summary = "Done."
		}
		a.pilotLog(PilotEvent{Kind: "done", Text: summary, Ms: time.Since(started).Milliseconds()})
	}
	m.mu.Lock()
	log := append([]PilotEvent{}, m.log...)
	voiceTask, source := m.voiceTask, m.source
	m.mu.Unlock()
	if pilotNotifies(source) && !errors.Is(err, errPilotStopped) && ctx.Err() == nil {
		if err != nil {
			a.phoneNotify("Pilot couldn't finish", "Tap to see what happened.", "pilot-done")
		} else {
			a.phoneNotify("Pilot finished", "Tap to see the result.", "pilot-done")
		}
	}
	rec := pilotRunFrom(task, model, started.UnixMilli(), log)
	a.pilotFinishRecord(&rec, agent, cfg.Mode)
	if rec.Ms == 0 {
		rec.Ms = time.Since(started).Milliseconds()
	}
	a.savePilotRun(rec)
	if (cfg.ReadAloud || voiceTask) && rec.Outcome != "stopped" && rec.Result != "" {
		go func() { _ = a.Speak(rec.Result) }()
	}
}

// pilotEnsurePermissions asks for Accessibility (and Screen Recording when
// screenshots are on) the first time, then waits for the user to switch them
// on and carries on by itself.
func (a *App) pilotEnsurePermissions(ctx context.Context, h *pilotHelper, cfg PilotConfig) error {
	a.pilotRefreshPermissions(h)
	st := a.pilotState()
	if st.Accessibility && (st.Screen || cfg.Screenshots == "never") {
		return nil
	}
	_, _ = h.Call(ctx, "permissions", nil)
	a.pilotRefreshPermissions(h)
	st = a.pilotState()
	if !st.Accessibility {
		_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
		a.pilotLog(PilotEvent{Kind: "status", Text: "Turn on Owlbright Pilot in the list that just opened (" + axPaneName(macOSVersion()) + "). I'll start as soon as it's on."})
		deadline := time.Now().Add(3 * time.Minute)
		for !st.Accessibility {
			if time.Now().After(deadline) {
				return errors.New("Pilot needs permission to control the Mac. Turn on Owlbright Pilot in System Settings → Privacy & Security → " + axPaneName(macOSVersion()) + ", then try again")
			}
			if err := sleepCtx(ctx, time.Second); err != nil {
				return err
			}
			a.pilotRefreshPermissions(h)
			st = a.pilotState()
		}
		a.pilotLog(PilotEvent{Kind: "status", Text: "Thanks, that's on."})
	}
	if !st.Screen && cfg.Screenshots != "never" {
		a.pilotLog(PilotEvent{Kind: "status", Text: "Screen Recording is off, so I'll work from the list of buttons and fields only. Turning it on in System Settings helps with apps that need a screenshot."})
	}
	return nil
}

// lmStudioVisionModels lists LM Studio's downloaded vision models and returns
// the best one for planning (loaded first, then largest) and a small one for
// quick steps (under a third of its size), if any.
func lmStudioVisionModels(ctx context.Context, ep Endpoint) (string, string, error) {
	base := strings.TrimSuffix(strings.TrimRight(ep.BaseURL, "/"), "/v1")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/v1/models", nil)
	if err != nil {
		return "", "", err
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("LM Studio answered %s", resp.Status)
	}
	var out struct {
		Models []struct {
			Type         string `json:"type"`
			Key          string `json:"key"`
			SizeBytes    int64  `json:"size_bytes"`
			Capabilities *struct {
				Vision bool `json:"vision"`
			} `json:"capabilities"`
			Loaded []json.RawMessage `json:"loaded_instances"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return "", "", err
	}
	type cand struct {
		key    string
		size   int64
		loaded bool
	}
	var hide map[string]bool
	if all, err := lmStudioModels(ctx, ep); err == nil {
		hide = lmShadowed(all)
	}
	var vis []cand
	for _, m := range out.Models {
		if m.Type == "llm" && m.Capabilities != nil && m.Capabilities.Vision && m.Key != "" && !hide[m.Key] {
			vis = append(vis, cand{m.Key, m.SizeBytes, len(m.Loaded) > 0})
		}
	}
	if len(vis) == 0 {
		return "", "", nil
	}
	best := vis[0]
	for _, c := range vis[1:] {
		if (c.loaded && !best.loaded) || (c.loaded == best.loaded && c.size > best.size) {
			best = c
		}
	}
	small := ""
	var smallSize int64
	for _, c := range vis {
		if c.key != best.key && c.size > 0 && c.size*3 <= best.size && c.size > smallSize {
			small, smallSize = c.key, c.size
		}
	}
	return best.key, small, nil
}

// closePilot stops the helper when the app quits.
func (a *App) closePilot() {
	a.PilotStop()
	a.pilot.mu.Lock()
	h := a.pilot.helper
	a.pilot.helper = nil
	a.pilot.mu.Unlock()
	if h != nil {
		h.Close()
	}
}

// appAliases maps everyday names to the names apps have on a Mac.
var appAliases = map[string]string{
	"chrome": "Google Chrome", "google": "Google Chrome", "vscode": "Visual Studio Code", "vs code": "Visual Studio Code",
	"code": "Visual Studio Code", "settings": "System Settings", "system preferences": "System Settings",
	"preferences": "System Settings", "word": "Microsoft Word", "excel": "Microsoft Excel",
	"powerpoint": "Microsoft PowerPoint", "outlook": "Microsoft Outlook", "teams": "Microsoft Teams",
	"edge": "Microsoft Edge", "firefox": "Firefox", "terminal": "Terminal", "messages": "Messages",
	"imessage": "Messages", "app store": "App Store", "facetime": "FaceTime", "itunes": "Music",
}

var appDirs = func() []string {
	home, _ := os.UserHomeDir()
	return []string{"/Applications", "/System/Applications", "/System/Applications/Utilities",
		"/Applications/Utilities", filepath.Join(home, "Applications")}
}

// findApp finds an installed app by a loose name: exact name first, then a
// known alias, then the shortest app whose name contains every word.
func findApp(name string) string {
	q := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(name), ".app")))
	q = strings.TrimSuffix(strings.TrimSuffix(q, " browser"), " app")
	if q == "" {
		return ""
	}
	var apps []string
	for _, d := range appDirs() {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".app") {
				apps = append(apps, filepath.Join(d, e.Name()))
			}
		}
	}
	base := func(p string) string { return strings.ToLower(strings.TrimSuffix(filepath.Base(p), ".app")) }
	targets := []string{q}
	if alias, ok := appAliases[q]; ok {
		targets = append(targets, strings.ToLower(alias))
	}
	for _, t := range targets {
		for _, p := range apps {
			if base(p) == t {
				return p
			}
		}
	}
	words := strings.Fields(q)
	best := ""
	for _, p := range apps {
		b := base(p)
		all := true
		for _, w := range words {
			if !strings.Contains(b, w) {
				all = false
				break
			}
		}
		if all && (best == "" || len(b) < len(base(best))) {
			best = p
		}
	}
	return best
}

// openMacApp opens an app by name, forgiving everyday names like "Chrome".
func openMacApp(name string) error {
	if out, err := exec.Command("open", "-a", name).CombinedOutput(); err == nil {
		return nil
	} else if p := findApp(name); p != "" {
		if out2, err2 := exec.Command("open", p).CombinedOutput(); err2 != nil {
			return fmt.Errorf("couldn't open %s: %s", filepath.Base(p), lastLine(string(out2), err2))
		}
		return nil
	} else {
		return fmt.Errorf("there is no app called %q on this Mac (%s). Check the name, or ask the user", name, lastLine(string(out), err))
	}
}
