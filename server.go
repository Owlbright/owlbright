package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ServerManager starts, watches and stops ds4-server.
type ServerManager struct {
	emitMu  sync.Mutex // orders status events
	emit    Emitter
	logPath string

	mu       sync.Mutex
	cfg      ServerConfig
	cmd      *exec.Cmd
	status   ServerStatus
	exited   chan struct{}
	stopReq  bool
	lastUsed time.Time
	busy     int // requests in progress; never unload while > 0
	idleNote string

	// OnFound is called when Start finds ds4-server somewhere other than the
	// configured folder, so the app can save the new folder.
	OnFound func(dir string)
	// OnState is told when the server is started (true) or stopped for being
	// idle (false), so the app can open it the same way next time.
	OnState func(on bool)
}

func NewServerManager(emit Emitter, logPath string, cfg ServerConfig) *ServerManager {
	m := &ServerManager{emit: emit, logPath: logPath, cfg: cfg, lastUsed: time.Now()}
	m.status = ServerStatus{State: "stopped", Port: cfg.Port, LogPath: logPath, Since: time.Now().Unix()}
	go m.idleLoop()
	return m
}

// Acquire marks the server as in use until the returned func is called.
func (m *ServerManager) Acquire() func() {
	m.mu.Lock()
	m.busy++
	m.lastUsed = time.Now()
	m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			m.busy--
			m.lastUsed = time.Now()
			m.mu.Unlock()
		})
	}
}

// idleLoop stops a server the app started once it has been unused for the
// configured number of minutes.
func (m *ServerManager) idleLoop() {
	for {
		time.Sleep(30 * time.Second)
		m.checkIdle(time.Now())
	}
}

func (m *ServerManager) checkIdle(now time.Time) bool {
	m.mu.Lock()
	idle := time.Duration(m.cfg.IdleMinutes) * time.Minute
	should := m.cmd != nil && m.status.State == "ready" && m.busy == 0 && idle > 0 && now.Sub(m.lastUsed) >= idle
	if should {
		m.idleNote = fmt.Sprintf("Stopped after %d minutes without use, to free memory. It starts again when you send a message.", m.cfg.IdleMinutes)
	}
	m.mu.Unlock()
	if should {
		_ = m.Stop()
		if f := m.OnState; f != nil {
			go f(false)
		}
	}
	return should
}

// EnsureReady starts the server if needed and waits until it answers.
func (m *ServerManager) EnsureReady(ctx context.Context, status func(string)) error {
	m.mu.Lock()
	port := m.cfg.Port
	m.mu.Unlock()
	if healthy(port, 1500*time.Millisecond) {
		return nil
	}
	if st := m.Status().State; st != "starting" {
		if err := m.Start(); err != nil {
			return err
		}
	}
	status("Loading the model. This can take a few minutes…")
	for {
		st := m.Status()
		switch st.State {
		case "ready", "external":
			return nil
		case "error":
			return errors.New(st.Message)
		case "stopped":
			return errors.New("the model server stopped while loading")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (m *ServerManager) SetConfig(cfg ServerConfig) {
	m.mu.Lock()
	m.cfg = cfg
	if m.cmd == nil {
		m.status.Port = cfg.Port
	}
	m.mu.Unlock()
}

func (m *ServerManager) Status() ServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *ServerManager) setStatus(state, msg string, pid int) {
	m.mu.Lock()
	m.status.State = state
	m.status.Message = msg
	m.status.PID = pid
	m.status.Since = time.Now().Unix()
	m.mu.Unlock()
	m.emitLatest()
}

// emitLatest sends the current status.
func (m *ServerManager) emitLatest() {
	// Send one change at a time, and always the latest state: two changes
	// at once (the health check saying running while the idle check stops
	// it) could otherwise arrive in the wrong order and leave the UI stale.
	m.emitMu.Lock()
	defer m.emitMu.Unlock()
	m.mu.Lock()
	st := m.status
	m.mu.Unlock()
	m.emit("server:status", st)
}

func healthy(port int, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/v1/models", port), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// Start launches ds4-server unless something already answers on the port.
// findDs4 looks for a ds4 install; tests replace it so they never find
// (and start) the real one on the developer's Mac.
var findDs4 = FindDs4

func (m *ServerManager) Start() error {
	m.mu.Lock()
	if m.cmd != nil {
		m.mu.Unlock()
		return nil // already running or starting
	}
	cfg := m.cfg
	m.mu.Unlock()

	if healthy(cfg.Port, 1500*time.Millisecond) {
		m.setStatus("external", fmt.Sprintf("A server is already running on port %d (started outside the app).", cfg.Port), 0)
		return nil
	}

	dir := expandHome(cfg.Ds4Dir)
	if !isDs4Dir(dir) {
		m.setStatus("starting", "Looking for ds4-server…", 0)
		found := findDs4(cfg.Ds4Dir)
		if found == "" {
			msg := fmt.Sprintf("Can't find ds4-server. It isn't in %s, on your PATH, or in the usual folders. Set the ds4 folder in Settings → ds4 server.", tildePath(dir))
			m.setStatus("error", msg, 0)
			return errors.New(msg)
		}
		dir = found
		m.mu.Lock()
		m.cfg.Ds4Dir = tildePath(found)
		onFound := m.OnFound
		m.mu.Unlock()
		if onFound != nil {
			onFound(tildePath(found))
		}
	}
	bin := filepath.Join(dir, ds4Binary)

	args := []string{"--ctx", strconv.Itoa(cfg.Ctx), "--port", strconv.Itoa(cfg.Port)}
	args = append(args, strings.Fields(cfg.ExtraArgs)...)
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so Stop can signal the whole group

	logf, err := os.Create(m.logPath)
	if err != nil {
		m.setStatus("error", "Can't write log file: "+err.Error(), 0)
		return err
	}
	fmt.Fprintf(logf, "$ %s %s\n", bin, strings.Join(args, " "))
	cmd.Stdout = logf
	cmd.Stderr = logf

	if err := cmd.Start(); err != nil {
		logf.Close()
		m.setStatus("error", "Failed to start ds4-server: "+err.Error(), 0)
		return err
	}

	exited := make(chan struct{})
	m.mu.Lock()
	m.cmd = cmd
	m.exited = exited
	m.stopReq = false
	m.status.Port = cfg.Port
	m.mu.Unlock()
	m.setStatus("starting", "Loading the model. The first load can take a few minutes.", cmd.Process.Pid)
	// Remember that ds4 was left on, now that it really started.
	if f := m.OnState; f != nil {
		go f(true)
	}

	// Watch for exit.
	go func() {
		err := cmd.Wait()
		logf.Close()
		m.mu.Lock()
		stopReq := m.stopReq
		m.cmd = nil
		m.mu.Unlock()
		close(exited)
		if stopReq {
			m.mu.Lock()
			note := m.idleNote
			m.idleNote = ""
			m.mu.Unlock()
			if note == "" {
				note = "Server stopped."
			}
			m.setStatus("stopped", note, 0)
			return
		}
		msg := "ds4-server exited."
		if err != nil {
			msg = "ds4-server exited: " + err.Error()
		}
		if tail := lastLines(m.logPath, 3); tail != "" {
			msg += " Last log lines: " + tail
		}
		m.setStatus("error", msg, 0)
	}()

	// Poll until the API answers.
	go func() {
		deadline := time.Now().Add(30 * time.Minute)
		for time.Now().Before(deadline) {
			select {
			case <-exited:
				return
			case <-time.After(2 * time.Second):
			}
			if healthy(cfg.Port, 1500*time.Millisecond) {
				// Only if this process is still the current one and nobody
				// asked it to stop meanwhile; otherwise "ready" would
				// overwrite "stopped".
				m.mu.Lock()
				current := m.cmd == cmd && !m.stopReq
				if current {
					m.lastUsed = time.Now()
					m.status.State = "ready"
					m.status.Message = fmt.Sprintf("Running on port %d.", cfg.Port)
					m.status.PID = cmd.Process.Pid
					m.status.Since = time.Now().Unix()
				}
				m.mu.Unlock()
				if current {
					m.emitLatest()
				}
				return
			}
		}
		m.setStatus("error", "ds4-server did not become ready within 30 minutes. See the log.", cmd.Process.Pid)
	}()
	return nil
}

// Stop ends the server if the app started it. It waits up to 15 seconds
// before force-killing.
func (m *ServerManager) Stop() error {
	m.mu.Lock()
	cmd, exited := m.cmd, m.exited
	if cmd == nil {
		external := m.status.State == "external"
		m.mu.Unlock()
		if external {
			return errors.New("this server was started outside the app, so the app won't stop it")
		}
		return nil
	}
	m.stopReq = true
	pid := cmd.Process.Pid
	m.mu.Unlock()

	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-exited
	}
	return nil
}

// Refresh re-checks the port, e.g. after the user started a server by hand.
func (m *ServerManager) Refresh() ServerStatus {
	m.mu.Lock()
	running := m.cmd != nil
	port := m.cfg.Port
	m.mu.Unlock()
	if !running {
		if healthy(port, 1500*time.Millisecond) {
			m.setStatus("external", fmt.Sprintf("A server is already running on port %d (started outside the app).", port), 0)
		} else if st := m.Status().State; st == "external" || st == "ready" {
			m.setStatus("stopped", "No server on port "+strconv.Itoa(port)+".", 0)
		}
	}
	return m.Status()
}

func (m *ServerManager) Log(maxBytes int64) string {
	f, err := os.Open(m.logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	if fi.Size() > maxBytes {
		_, _ = f.Seek(fi.Size()-maxBytes, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	return string(b)
}

func lastLines(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
