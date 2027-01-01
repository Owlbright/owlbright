package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// lineWriter writes JSON lines to an agent from one goroutine, so callers
// (often holding the coding manager's lock) never block on a full pipe.
type lineWriter struct {
	ch     chan []byte
	closed atomic.Bool
	once   sync.Once
}

func newLineWriter(w io.WriteCloser) *lineWriter {
	lw := &lineWriter{ch: make(chan []byte, 1024)}
	go func() {
		for b := range lw.ch {
			if _, err := w.Write(b); err != nil {
				break
			}
		}
		_ = w.Close()
		for range lw.ch {
		}
	}()
	return lw
}

func (lw *lineWriter) send(v any) {
	if lw.closed.Load() {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	defer func() { _ = recover() }() // closed between the check and the send
	select {
	case lw.ch <- append(b, '\n'):
	default:
	}
}

func (lw *lineWriter) close() {
	lw.once.Do(func() {
		lw.closed.Store(true)
		close(lw.ch)
	})
}

// readLines calls fn for each line until the reader ends.
func readLines(r io.Reader, fn func([]byte)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 32<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		fn(append([]byte(nil), line...))
	}
}

// codingProc is an agent's process.
type codingProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *lockedBuffer
	exited  chan struct{}
	closing atomic.Bool
}

func startCodingProc(bin string, args []string, dir string) (*codingProc, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = cliEnv(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &codingProc{cmd: cmd, stderr: &lockedBuffer{}, exited: make(chan struct{})}
	cmd.Stderr = p.stderr
	var err error
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	w.Close()
	p.stdout = r
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// wait returns after the process exits (the reader hit EOF first).
func (p *codingProc) wait() {
	select {
	case <-p.exited:
	case <-time.After(3 * time.Second):
		killGroup(p.cmd)
		<-p.exited
	}
	p.stdout.Close()
}

// stop ends the process: stdin closed first, then the group is killed.
func (p *codingProc) stop() {
	if !p.closing.CompareAndSwap(false, true) {
		return
	}
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		killGroup(p.cmd)
	}
}

// quitMessage explains an agent that exited on its own.
func (p *codingProc) quitMessage(name string) string {
	tail := strings.TrimSpace(p.stderr.String())
	if len(tail) > 600 {
		tail = tail[len(tail)-600:]
	}
	if tail == "" {
		return name + " quit."
	}
	return name + " quit: " + tail
}
