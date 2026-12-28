package main

// Native microphone recording. WKWebView inside Wails can't be relied on for
// getUserMedia, so the app compiles a tiny Swift recorder once (with the
// Xcode command line tools) and runs it while the mic button is on. It
// records 16 kHz mono WAV, which whisper.cpp reads directly.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const recorderSwift = `import AVFoundation
import Foundation

setvbuf(stdout, nil, _IONBF, 0)
guard CommandLine.arguments.count > 1 else { exit(64) }
let url = URL(fileURLWithPath: CommandLine.arguments[1])
let settings: [String: Any] = [
    AVFormatIDKey: kAudioFormatLinearPCM,
    AVSampleRateKey: 16000,
    AVNumberOfChannelsKey: 1,
    AVLinearPCMBitDepthKey: 16,
    AVLinearPCMIsFloatKey: false,
    AVLinearPCMIsBigEndianKey: false,
]
func fail(_ msg: String, _ code: Int32) -> Never {
    FileHandle.standardError.write((msg + "\n").data(using: .utf8)!)
    exit(code)
}
let sem = DispatchSemaphore(value: 0)
var granted = false
switch AVCaptureDevice.authorizationStatus(for: .audio) {
case .authorized: granted = true
case .notDetermined:
    AVCaptureDevice.requestAccess(for: .audio) { ok in granted = ok; sem.signal() }
    sem.wait()
default: granted = false
}
if !granted { fail("microphone access denied", 2) }
let recorder: AVAudioRecorder
do { recorder = try AVAudioRecorder(url: url, settings: settings) } catch { fail("can't record: \(error.localizedDescription)", 3) }
if !recorder.record() { fail("can't start recording", 3) }
print("recording")
DispatchQueue.global().async {
    _ = FileHandle.standardInput.readDataToEndOfFile()
    recorder.stop()
    exit(0)
}
RunLoop.main.run()
`

type nativeRec struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	stdin io.WriteCloser
	wav   string
	errb  *strings.Builder
	done  chan struct{}
}

// recorderBin returns the compiled recorder, building it on first use.
// Tests replace it.
var recorderBin = func(dir string) (string, error) {
	sum := sha256.Sum256([]byte(recorderSwift))
	bin := filepath.Join(dir, "bin", "ds4-record-"+hex.EncodeToString(sum[:4]))
	if _, err := os.Stat(bin); err == nil {
		return bin, nil
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(filepath.Dir(bin), "record.swift")
	if err := os.WriteFile(src, []byte(recorderSwift), 0o644); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xcrun", "swiftc", "-O", src, "-o", bin).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("couldn't build the recorder (needs the Xcode command line tools): %s", lastLine(string(out), err))
	}
	return bin, nil
}

// StartRecording starts recording from the microphone.
func (a *App) StartRecording() error {
	if !a.VoiceStatus().Ready {
		return errors.New("voice input isn't set up yet. Open Settings → Voice")
	}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	if a.rec.cmd != nil {
		return nil
	}
	bin, err := recorderBin(a.store.Dir())
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "ds4-mic-*.wav")
	if err != nil {
		return err
	}
	f.Close()
	cmd := exec.Command(bin, f.Name())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errb := &strings.Builder{}
	cmd.Stderr = &lockedWriter{w: errb}
	// Own process group, so stopping it also stops anything it started, and
	// don't wait forever for output pipes a leftover child might hold open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	// Wait until it says "recording", or fails (for example, no permission).
	started := make(chan bool, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := stdout.Read(buf)
		started <- strings.Contains(string(buf[:n]), "recording")
		_, _ = io.Copy(io.Discard, stdout)
	}()
	select {
	case ok := <-started:
		if !ok {
			<-done
			os.Remove(f.Name())
			return micError(errb.String())
		}
	case <-done:
		os.Remove(f.Name())
		return micError(errb.String())
	case <-time.After(60 * time.Second): // the permission prompt can take a while
		killGroup(cmd)
		os.Remove(f.Name())
		return errors.New("the microphone didn't start")
	}
	a.rec.cmd, a.rec.stdin, a.rec.wav, a.rec.errb, a.rec.done = cmd, stdin, f.Name(), errb, done
	return nil
}

func micError(stderr string) error {
	if strings.Contains(stderr, "denied") {
		return errors.New("the microphone is blocked. Allow Owlbright in System Settings → Privacy & Security → Microphone, then try again")
	}
	if s := strings.TrimSpace(stderr); s != "" {
		return errors.New(s)
	}
	return errors.New("the recorder stopped unexpectedly")
}

// StopRecording stops the microphone and returns the transcribed text.
func (a *App) StopRecording() (string, error) {
	a.rec.mu.Lock()
	cmd, stdin, wav, done := a.rec.cmd, a.rec.stdin, a.rec.wav, a.rec.done
	a.rec.cmd = nil
	a.rec.mu.Unlock()
	if cmd == nil {
		return "", errors.New("not recording")
	}
	defer os.Remove(wav)
	stdin.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		killGroup(cmd)
		<-done
	}
	return a.transcribeFile(wav)
}

// CancelRecording stops without transcribing.
func (a *App) CancelRecording() {
	a.rec.mu.Lock()
	cmd, wav, done := a.rec.cmd, a.rec.wav, a.rec.done
	a.rec.cmd = nil
	a.rec.mu.Unlock()
	if cmd != nil {
		killGroup(cmd)
		<-done
		os.Remove(wav)
	}
}

func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
