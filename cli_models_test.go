package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeCLI is a stand-in for the claude and codex commands. It records its
// arguments and stdin, then prints out.N (or out) from its folder. With a
// "sleep" file it starts a child that sleeps, to test cancellation.
const fakeCLIScript = `#!/bin/bash
d="$FAKE_DIR"
if [ "$1" != "exec" ]; then
  IFS= read -r line || exit 0
fi
n=$(( $(cat "$d/count" 2>/dev/null || echo 0) + 1 ))
echo $n > "$d/count"
echo $$ > "$d/pid.$n"
printf '%s\0' "$@" > "$d/args.$n"
printf '%s' "$line" > "$d/in.$n"
prev=""
for a in "$@"; do
  if [ "$prev" = "-i" ]; then cp "$a" "$d/img.$n.$(basename "$a")"; fi
  prev="$a"
done
if [ -f "$d/sleep" ]; then
  sleep 30 &
  echo $! > "$d/child"
  wait
fi
if [ -f "$d/out.$n" ]; then cat "$d/out.$n"; else cat "$d/out"; fi
`

func fakeCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fakecli")
	if err := os.WriteFile(bin, []byte(fakeCLIScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DIR", dir)
	old := cliLookPath
	cliLookPath = func(string) string { return bin }
	oldHelp, oldFeat := codexExecHelp, codexFeatureList
	codexExecHelp = func(string) string { return "" }
	codexFeatureList = func(string) string { return "" }
	cliWarm.mu.Lock()
	oldIdle := cliWarmIdle
	cliWarmIdle = 5 * time.Second
	cliWarm.mu.Unlock()
	t.Cleanup(func() {
		stopWarmCLI()
		cliLookPath = old
		codexExecHelp, codexFeatureList = oldHelp, oldFeat
		cliWarm.mu.Lock()
		cliWarmIdle = oldIdle
		cliWarm.mu.Unlock()
	})
	return dir
}

func writeOut(t *testing.T, dir, name string, lines ...any) {
	t.Helper()
	var b bytes.Buffer
	for _, l := range lines {
		switch v := l.(type) {
		case string:
			b.WriteString(v)
		default:
			j, _ := json.Marshal(v)
			b.Write(j)
		}
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cliArgs(t *testing.T, dir string, n int) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "args."+strconv.Itoa(n)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

func argAfter(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func hasArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func claudeEvents(text string) []any {
	half := len(text) / 2
	return []any{
		map[string]any{"type": "system", "subtype": "init", "model": "claude-haiku-5-5"},
		map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": text[:half]}}},
		map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": text[half:]}}},
		map[string]any{"type": "assistant", "message": map[string]any{"model": "claude-haiku-5-5", "content": []any{map[string]any{"type": "text", "text": text}}}},
		map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text, "usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "cache_read_input_tokens": 3}},
	}
}

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestCLIClaudeStreamsTextWithImage(t *testing.T) {
	dir := fakeCLI(t)
	writeOut(t, dir, "out", claudeEvents("Hello there")...)
	ep := Endpoint{ID: "cc", Name: "Claude plan", Kind: kindClaudeCode, Model: "haiku"}
	msgs := []oaMessage{
		{Role: "system", Content: "Be brief."},
		{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "What is this?"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + tinyPNG}},
		}},
	}
	r := &rec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(r.emit)
	res := cs.cliStream(context.Background(), ep, chatOptions{Thinking: "off"}, msgs, nil, "s1")
	if res.err != "" || res.content != "Hello there" || res.model != "claude-haiku-5-5" || res.promptTokens != 13 || res.completionTokens != 5 {
		t.Fatalf("result %+v", res)
	}
	if got := r.content.String(); got != "Hello there" {
		t.Fatalf("streamed %q", got)
	}
	args := cliArgs(t, dir, 1)
	for _, f := range []string{"-p", "--strict-mcp-config", "--safe-mode", "--no-session-persistence", "--include-partial-messages", "--disable-slash-commands", "--no-chrome"} {
		if !hasArg(args, f) {
			t.Errorf("missing %s in %q", f, args)
		}
	}
	if v, ok := argAfter(args, "--tools"); !ok || v != "" {
		t.Errorf("--tools should be empty, got %q %v", v, ok)
	}
	if v, _ := argAfter(args, "--system-prompt"); v != "Be brief." {
		t.Errorf("system prompt %q", v)
	}
	if v, _ := argAfter(args, "--model"); v != "haiku" {
		t.Errorf("model %q", v)
	}
	if v, _ := argAfter(args, "--effort"); v != "low" {
		t.Errorf("effort %q", v)
	}
	in, _ := os.ReadFile(filepath.Join(dir, "in.1"))
	var msg struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type, MediaType, Data string
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(in, &msg); err != nil {
		t.Fatalf("stdin %q: %v", in, err)
	}
	c := msg.Message.Content
	if msg.Type != "user" || len(c) != 2 || c[0].Type != "image" || c[0].Source.Data != tinyPNG || c[1].Text != "What is this?" {
		t.Fatalf("stdin message %s", in)
	}
	var src map[string]map[string]any
	_ = json.Unmarshal(in, &src)
	if !strings.Contains(string(in), `"media_type":"image/png"`) {
		t.Fatalf("media type missing: %s", in)
	}
}

func TestCLIWarmProcessReused(t *testing.T) {
	dir := fakeCLI(t)
	writeOut(t, dir, "out", claudeEvents("ok")...)
	ep := Endpoint{Kind: kindClaudeCode, Name: "Claude plan"}
	waitSpare := func() *cliProc {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cliWarm.mu.Lock()
			p := cliWarm.proc
			cliWarm.mu.Unlock()
			if p != nil {
				return p
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("no warm process kept after a run")
		return nil
	}
	if _, err := cliRun(context.Background(), ep, chatOptions{}, "S", []cliPart{{Text: "hi"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	spare := waitSpare()
	if _, err := cliRun(context.Background(), ep, chatOptions{}, "S", []cliPart{{Text: "again"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "pid.2"))
	if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid != spare.cmd.Process.Pid {
		t.Fatalf("second run used pid %d, not the warm one %d", pid, spare.cmd.Process.Pid)
	}
	// A different system prompt doesn't use the spare.
	waitSpare()
	if _, err := cliRun(context.Background(), ep, chatOptions{}, "Other", []cliPart{{Text: "x"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := argAfter(cliArgs(t, dir, 3), "--system-prompt"); v != "Other" {
		t.Fatalf("system prompt %q", v)
	}
}

func toolDefs() []ToolDef {
	return []ToolDef{
		{Name: "click", Description: "Click an element.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"},"button":{"type":"string","enum":["left","right"]}},"required":["id"]}`)},
		{Name: "done", Description: "Finish.", Parameters: json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string"}}}`)},
	}
}

func TestCLIToolCalls(t *testing.T) {
	cases := []struct {
		name    string
		replies []string
		calls   int
		text    string
		err     string
		runs    int
	}{
		{"plain", []string{`{"tool_calls":[{"name":"click","arguments":{"id":3}},{"name":"done","arguments":{"summary":"ok"}}]}`}, 2, "", "", 1},
		{"fenced", []string{"Sure.\n```json\n{\"tool_calls\":[{\"name\":\"click\",\"arguments\":{\"id\":7,\"button\":\"left\"}}]}\n```"}, 1, "", "", 1},
		{"text answer", []string{`{"text":"All done."}`}, 0, "All done.", "", 1},
		{"malformed then fixed", []string{`I will click {"tool_calls":[{"name":"clik","arguments":{"id":3}}]}`, `{"tool_calls":[{"name":"click","arguments":{"id":3}}]}`}, 1, "", "", 2},
		{"malformed twice", []string{`not json`, `{"tool_calls":[{"name":"click","arguments":{"id":"three"}}]}`}, 0, "", "didn't answer in the format", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeCLI(t)
			for i, r := range tc.replies {
				writeOut(t, dir, "out."+strconv.Itoa(i+1), claudeEvents(r)...)
			}
			writeOut(t, dir, "out", claudeEvents("unexpected")...)
			ep := Endpoint{Kind: kindClaudeCode, Name: "Claude plan"}
			msgs := []oaMessage{{Role: "system", Content: "You are Pilot."}, {Role: "user", Content: "Click OK"}}
			cs := NewChatService(func(string, any) {})
			turn, err := cs.completeTools(context.Background(), ep, chatOptions{}, msgs, toolDefs())
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want error %q, got %v", tc.err, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if len(turn.Calls) != tc.calls || turn.Content != tc.text {
				t.Fatalf("turn %+v", turn)
			}
			if tc.calls > 0 && (turn.Finish != "tool_calls" || turn.Calls[0].Function.Name != "click" || !json.Valid([]byte(turn.Calls[0].Function.Arguments))) {
				t.Fatalf("calls %+v", turn.Calls)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "count"))
			if strings.TrimSpace(string(b)) != strconv.Itoa(tc.runs) {
				t.Fatalf("runs %q, want %d", b, tc.runs)
			}
			sys, _ := argAfter(cliArgs(t, dir, 1), "--system-prompt")
			if !strings.HasPrefix(sys, "You are Pilot.") || !strings.Contains(sys, "## click") || !strings.Contains(sys, `"required":["id"]`) {
				t.Fatalf("system prompt %q", sys)
			}
			if tc.runs == 2 {
				in, _ := os.ReadFile(filepath.Join(dir, "in.2"))
				if !strings.Contains(string(in), "couldn't be used") {
					t.Fatalf("retry didn't explain the problem: %s", in)
				}
			}
		})
	}
}

func TestParseToolReplyChecks(t *testing.T) {
	tools := toolDefs()
	for reply, want := range map[string]string{
		`{"tool_calls":[{"name":"type","arguments":{}}]}`:                       "no tool named",
		`{"tool_calls":[{"name":"click","arguments":{}}]}`:                      "missing required",
		`{"tool_calls":[{"name":"click","arguments":{"id":1.5}}]}`:              "should be integer",
		`{"tool_calls":[{"name":"click","arguments":{"id":1,"button":"mid"}}]}`: "must be one of",
		`{"tool_calls":[{"name":"click","arguments":[1]}]}`:                     "JSON object",
		`{"answer":"x"}`: "neither",
		`hello`:          "wasn't a JSON object",
	} {
		if _, err := parseToolReply(reply, tools); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", reply, want, err)
		}
	}
	turn, err := parseToolReply(`{"tool_calls":[{"name":"done"}]}`, tools)
	if err != nil || turn.Calls[0].Function.Arguments != "{}" {
		t.Fatalf("%+v %v", turn, err)
	}
}

func TestCLIPromptFlattensHistory(t *testing.T) {
	img := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + tinyPNG}}
	msgs := []oaMessage{
		{Role: "system", Content: "SYS"},
		{Role: "user", Content: []any{map[string]any{"type": "text", "text": "step 1"}, img}},
		{Role: "assistant", ToolCalls: []oaToolCall{{ID: "c1", Type: "function", Function: oaFunction{Name: "click", Arguments: `{"id":2}`}}}},
		{Role: "tool", ToolCallID: "c1", Content: "clicked"},
		{Role: "user", Content: []map[string]any{{"type": "text", "text": "step 2"}, img}},
	}
	sys, parts := cliPrompt(msgs, toolDefs())
	if !strings.HasPrefix(sys, "SYS\n\nYou can call tools.") {
		t.Fatalf("system %q", sys)
	}
	var images int
	var text strings.Builder
	for _, p := range parts {
		if p.Data != nil {
			images++
		}
		text.WriteString(p.Text + "\n")
	}
	s := text.String()
	if images != 1 || !strings.Contains(s, "(an earlier screenshot, left out)") || !strings.Contains(s, `"name":"click"`) || !strings.Contains(s, "[Tool result for call c1]\nclicked") || !strings.Contains(s, "[User]\nstep 2") {
		t.Fatalf("images %d, prompt:\n%s", images, s)
	}
}

func TestCLICodex(t *testing.T) {
	dir := fakeCLI(t)
	writeOut(t, dir, "out",
		map[string]any{"type": "thread.started", "thread_id": "t1"},
		map[string]any{"type": "turn.started"},
		map[string]any{"type": "item.completed", "item": map[string]any{"id": "i1", "type": "reasoning", "text": "thinking"}},
		map[string]any{"type": "item.completed", "item": map[string]any{"id": "i2", "type": "agent_message", "text": `{"tool_calls":[{"name":"click","arguments":{"id":4}}]}`}},
		map[string]any{"type": "turn.completed", "usage": map[string]any{"input_tokens": 100, "cached_input_tokens": 50, "output_tokens": 9}},
	)
	ep := Endpoint{Kind: kindCodex, Name: "ChatGPT plan", Model: "default"}
	img := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + tinyPNG}}
	msgs := []oaMessage{{Role: "system", Content: "You are Pilot."}, {Role: "user", Content: []any{map[string]any{"type": "text", "text": "Click OK"}, img}}}
	cs := NewChatService(func(string, any) {})
	turn, err := cs.completeTools(context.Background(), ep, chatOptions{}, msgs, toolDefs())
	if err != nil || len(turn.Calls) != 1 || turn.Reasoning != "thinking" {
		t.Fatalf("%+v %v", turn, err)
	}
	args := cliArgs(t, dir, 1)
	if args[0] != "exec" || !hasArg(args, "--json") || !hasArg(args, "--ephemeral") || !hasArg(args, "--skip-git-repo-check") || hasArg(args, "-m") {
		t.Fatalf("args %q", args)
	}
	if v, _ := argAfter(args, "--sandbox"); v != "read-only" {
		t.Fatalf("sandbox %q", v)
	}
	im, _ := argAfter(args, "-i")
	if im == "" {
		t.Fatalf("no image in %q", args)
	}
	if _, err := os.Stat(im); !os.IsNotExist(err) {
		t.Fatalf("image file left behind: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "img.1."+filepath.Base(im)))
	want, _ := base64.StdEncoding.DecodeString(tinyPNG)
	if !bytes.Equal(got, want) {
		t.Fatal("image bytes differ")
	}
	prompt := args[len(args)-1]
	if args[len(args)-2] != "--" || !strings.Contains(prompt, "You are Pilot.") || !strings.Contains(prompt, "Click OK") || !strings.Contains(prompt, "## click") {
		t.Fatalf("prompt %q", prompt)
	}
}

func TestCLICodexFailure(t *testing.T) {
	dir := fakeCLI(t)
	writeOut(t, dir, "out", map[string]any{"type": "turn.failed", "error": map[string]any{"message": "401 Unauthorized: please login"}})
	_, err := cliRun(context.Background(), Endpoint{Kind: kindCodex, Name: "ChatGPT plan"}, chatOptions{}, "", []cliPart{{Text: "hi"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "codex login") {
		t.Fatalf("got %v", err)
	}
}

func TestCLIClaudeErrorResult(t *testing.T) {
	dir := fakeCLI(t)
	writeOut(t, dir, "out", map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "Not logged in. Please run /login"})
	_, err := cliRun(context.Background(), Endpoint{Kind: kindClaudeCode, Name: "Claude plan"}, chatOptions{}, "S", []cliPart{{Text: "hi"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "isn't signed in") {
		t.Fatalf("got %v", err)
	}
}

func TestCLICancelKillsProcessGroup(t *testing.T) {
	for _, kind := range []string{kindClaudeCode, kindCodex} {
		t.Run(kind, func(t *testing.T) {
			dir := fakeCLI(t)
			writeOut(t, dir, "out", claudeEvents("late")...)
			os.WriteFile(filepath.Join(dir, "sleep"), nil, 0o644)
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				for i := 0; i < 100; i++ {
					if _, err := os.Stat(filepath.Join(dir, "child")); err == nil {
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
				cancel()
			}()
			start := time.Now()
			_, err := cliRun(ctx, Endpoint{Kind: kind, Name: "x"}, chatOptions{}, "S", []cliPart{{Text: "hi"}}, nil, nil)
			if err != context.Canceled {
				t.Fatalf("err %v", err)
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("took %v", time.Since(start))
			}
			b, _ := os.ReadFile(filepath.Join(dir, "child"))
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if pid == 0 {
				t.Fatal("no child pid")
			}
			deadline := time.Now().Add(2 * time.Second)
			for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if syscall.Kill(pid, 0) == nil {
				t.Fatalf("child %d still running", pid)
			}
			stopWarmCLI()
			os.Remove(filepath.Join(dir, "sleep"))
		})
	}
}

func TestCLIEndpointsAreCloud(t *testing.T) {
	for _, k := range []string{kindClaudeCode, kindCodex} {
		ep := Endpoint{Kind: k, Name: k}
		if !isCloud(ep) || !isCLIModel(ep) {
			t.Fatalf("%s should be cloud", k)
		}
		if _, _, err := apiAllowed(ep, ""); err == nil {
			t.Fatalf("%s should not be shared with other apps", k)
		}
		if endpointKind(ep) != k {
			t.Fatalf("endpointKind changed %s", k)
		}
	}
	if m := cliModels(Endpoint{Kind: kindClaudeCode}); len(m) == 0 || m[0] != "haiku" {
		t.Fatalf("%v", m)
	}
}

func TestCLIEnvDropsKeysAndNesting(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	t.Setenv("OPENAI_API_KEY", "sk-test")
	env := strings.Join(cliEnv("/x/bin/claude"), "\n")
	for _, k := range []string{"ANTHROPIC_API_KEY=", "CLAUDECODE=", "CLAUDE_CODE_ENTRYPOINT=", "OPENAI_API_KEY="} {
		if strings.Contains(env, "\n"+k) || strings.HasPrefix(env, k) {
			t.Errorf("%s kept", k)
		}
	}
	if !strings.Contains(env, "PATH=/x/bin:") {
		t.Errorf("PATH doesn't start with the CLI's folder")
	}
}

func TestCLIStatusNotInstalled(t *testing.T) {
	old := cliLookPath
	cliLookPath = func(string) string { return "" }
	defer func() { cliLookPath = old }()
	st := cliStatus(context.Background(), kindCodex)
	if st.Installed || st.Install != "npm install -g @openai/codex" || st.SignIn != "codex login" {
		t.Fatalf("%+v", st)
	}
}

// TestCLIClaudeCodeLive runs the real claude CLI with the Claude plan this
// Mac is signed in with. It bills that plan lightly, so it only runs with
// OWLBRIGHT_LIVE_CLI=1.
func TestCLIClaudeCodeLive(t *testing.T) {
	if os.Getenv("OWLBRIGHT_LIVE_CLI") != "1" {
		t.Skip("set OWLBRIGHT_LIVE_CLI=1 to call the real claude CLI")
	}
	if cliLookPath("claude") == "" {
		t.Skip("claude not installed")
	}
	defer stopWarmCLI()
	ep := Endpoint{Kind: kindClaudeCode, Name: "Claude plan", Model: "haiku"}
	st := cliStatus(context.Background(), kindClaudeCode)
	t.Logf("status: %s", st.Detail)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	start := time.Now()
	var streamed strings.Builder
	res, err := cliRun(ctx, ep, chatOptions{Thinking: "off"}, "Answer in one word.", []cliPart{{Text: "What color is the sky on a clear day?"}}, func(s string) { streamed.WriteString(s) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("text %q (streamed %d chars), model %s, tokens %d/%d, %v", res.Text, streamed.Len(), res.Model, res.InTokens, res.OutTokens, time.Since(start))
	// An 8x8 red PNG, made here.
	png := redPNG()
	cs := NewChatService(func(string, any) {})
	msgs := []oaMessage{
		{Role: "system", Content: "You look at images."},
		{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "Call report_color with the main color of the image."},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}},
		}},
	}
	tools := []ToolDef{{Name: "report_color", Description: "Report a color name.", Parameters: json.RawMessage(`{"type":"object","properties":{"color":{"type":"string"}},"required":["color"]}`)}}
	start = time.Now()
	turn, err := cs.completeTools(ctx, ep, chatOptions{Thinking: "off"}, msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tool turn %+v in %v", turn.Calls, time.Since(start))
	if len(turn.Calls) != 1 || !strings.Contains(strings.ToLower(turn.Calls[0].Function.Arguments), "red") {
		t.Fatalf("unexpected %+v", turn)
	}
}

func redPNG() []byte {
	cmd := exec.Command("/usr/bin/python3", "-c", `
import zlib,struct,sys
w=h=8
raw=b''.join(b'\x00'+b'\xff\x00\x00'*w for _ in range(h))
def ch(t,d): return struct.pack('>I',len(d))+t+d+struct.pack('>I',zlib.crc32(t+d)&0xffffffff)
sys.stdout.buffer.write(b'\x89PNG\r\n\x1a\n'+ch(b'IHDR',struct.pack('>IIBBBBB',w,h,8,2,0,0,0))+ch(b'IDAT',zlib.compress(raw))+ch(b'IEND',b''))`)
	out, err := cmd.Output()
	if err != nil {
		panic(fmt.Sprint("png: ", err))
	}
	return out
}

// TestCLICodexLive runs the real codex CLI with the ChatGPT plan this Mac is
// signed in with, like TestCLIClaudeCodeLive. Only with OWLBRIGHT_LIVE_CLI=1.
func TestCLICodexLive(t *testing.T) {
	if os.Getenv("OWLBRIGHT_LIVE_CLI") != "1" {
		t.Skip("set OWLBRIGHT_LIVE_CLI=1 to call the real codex CLI")
	}
	if cliLookPath("codex") == "" {
		t.Skip("codex not installed")
	}
	ep := Endpoint{Kind: kindCodex, Name: "ChatGPT plan"}
	st := cliStatus(context.Background(), kindCodex)
	t.Logf("status: %s (%s), flags %v", st.Detail, st.Path, codexSupported(st.Path))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	start := time.Now()
	res, err := cliRun(ctx, ep, chatOptions{Thinking: "off"}, "Answer in one word.", []cliPart{{Text: "What color is the sky on a clear day?"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("text %q, model %s, %v", res.Text, res.Model, time.Since(start))
	cs := NewChatService(func(string, any) {})
	msgs := []oaMessage{
		{Role: "system", Content: "You look at images."},
		{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": "Call report_color with the main color of the image."},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(redPNG())}},
		}},
	}
	tools := []ToolDef{{Name: "report_color", Description: "Report a color name.", Parameters: json.RawMessage(`{"type":"object","properties":{"color":{"type":"string"}},"required":["color"]}`)}}
	start = time.Now()
	turn, err := cs.completeTools(ctx, ep, chatOptions{Thinking: "off"}, msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tool turn %+v in %v", turn.Calls, time.Since(start))
	if len(turn.Calls) != 1 || !strings.Contains(strings.ToLower(turn.Calls[0].Function.Arguments), "red") {
		t.Fatalf("unexpected %+v", turn)
	}
}

func TestParseToolReplyLenient(t *testing.T) {
	tools := []ToolDef{
		{Name: "report_color", Parameters: json.RawMessage(`{"type":"object","properties":{"color":{"type":"string"}},"required":["color"]}`)},
		{Name: "click", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}`)},
	}
	// Arguments as a JSON string (the Codex reply schema).
	turn, err := parseToolReply(`{"tool_calls":[{"name":"click","arguments":"{\"id\":4}"}],"text":""}`, tools)
	if err != nil || len(turn.Calls) != 1 || turn.Calls[0].Function.Arguments != `{"id":4}` {
		t.Fatalf("string args: %+v %v", turn, err)
	}
	// Schema reply with no calls and empty text is a plain answer.
	turn, err = parseToolReply(`{"tool_calls":[],"text":"Done."}`, tools)
	if err != nil || turn.Content != "Done." || len(turn.Calls) != 0 {
		t.Fatalf("text: %+v %v", turn, err)
	}
	// Bare arguments that fit exactly one tool.
	turn, err = parseToolReply(`{"color":"red"}`, tools)
	if err != nil || len(turn.Calls) != 1 || turn.Calls[0].Function.Name != "report_color" {
		t.Fatalf("bare: %+v %v", turn, err)
	}
	// Bare arguments that fit no tool stay an error.
	if _, err := parseToolReply(`{"size":3}`, tools); err == nil {
		t.Fatal("expected an error for arguments that fit no tool")
	}
	var schema map[string]any
	if err := json.Unmarshal(codexReplySchema([]string{"click"}), &schema); err != nil || schema["additionalProperties"] != false {
		t.Fatalf("schema: %v %v", schema, err)
	}
}

func TestCodexDisableFlags(t *testing.T) {
	old := codexFeatureList
	defer func() { codexFeatureList = old }()
	codexFeatureList = func(string) string {
		return "apps                 stable  true\nshell_tool  stable  true\npets  stable  true\n"
	}
	got := strings.Join(codexDisableFlags("/fake/codex-features"), " ")
	if got != "--disable apps --disable shell_tool" {
		t.Fatalf("got %q", got)
	}
}
