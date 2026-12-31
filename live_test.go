package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeWS runs a WebSocket server whose handler gets each connection.
func fakeWS(t *testing.T, handle func(n int, r *http.Request, ws *websocket.Conn)) string {
	t.Helper()
	up := websocket.Upgrader{}
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer ws.Close()
		mu.Lock()
		n++
		k := n
		mu.Unlock()
		handle(k, r, ws)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func readMsg(t *testing.T, ws *websocket.Conn) map[string]any {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var m map[string]any
	if err := ws.ReadJSON(&m); err != nil {
		t.Errorf("server read: %v", err)
		return nil
	}
	return m
}

func dig(m any, path ...string) any {
	for _, p := range path {
		mm, ok := m.(map[string]any)
		if !ok {
			return nil
		}
		m = mm[p]
	}
	return m
}

func nextEvent(t *testing.T, c liveConn, kind string) liveEvent {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatalf("events closed while waiting for %s", kind)
			}
			if ev.Kind == kind {
				return ev
			}
		case <-timeout:
			t.Fatalf("no %s event", kind)
		}
	}
}

func TestGeminiLiveProtocol(t *testing.T) {
	done := make(chan struct{})
	url := fakeWS(t, func(n int, r *http.Request, ws *websocket.Conn) {
		defer close(done)
		if r.URL.Query().Get("key") != "test-key" {
			t.Errorf("key not sent as the key query parameter")
		}
		setup := readMsg(t, ws)
		if got := dig(setup, "setup", "model"); got != "models/gemini-test" {
			t.Errorf("model = %v", got)
		}
		if got := dig(setup, "setup", "generationConfig", "responseModalities"); !strings.Contains(toJSON(got), "AUDIO") {
			t.Errorf("modalities = %v", got)
		}
		for _, k := range []string{"inputAudioTranscription", "outputAudioTranscription", "sessionResumption", "contextWindowCompression", "systemInstruction"} {
			if dig(setup, "setup", k) == nil {
				t.Errorf("setup has no %s", k)
			}
		}
		tools := toJSON(dig(setup, "setup", "tools"))
		for _, want := range []string{`"name":"act"`, `"name":"find"`, `"name":"stop"`, `"behavior":"BLOCKING"`, `"type":"ARRAY"`} {
			if !strings.Contains(tools, want) {
				t.Errorf("tools lack %s: %s", want, tools)
			}
		}
		if strings.Contains(tools, `"type":"object"`) {
			t.Errorf("schema types should be upper case: %s", tools)
		}
		_ = ws.WriteJSON(map[string]any{"setupComplete": map[string]any{}})

		audio := readMsg(t, ws)
		if dig(audio, "realtimeInput", "audio", "mimeType") != "audio/pcm;rate=16000" {
			t.Errorf("audio = %v", audio)
		}
		if b, _ := base64.StdEncoding.DecodeString(dig(audio, "realtimeInput", "audio", "data").(string)); len(b) != 320 {
			t.Errorf("audio bytes = %d", len(b))
		}
		frame := readMsg(t, ws)
		if dig(frame, "realtimeInput", "video", "mimeType") != "image/jpeg" {
			t.Errorf("frame = %v", frame)
		}
		_ = ws.WriteJSON(map[string]any{"toolCall": map[string]any{"functionCalls": []any{
			map[string]any{"id": "c1", "name": "find", "args": map[string]any{}}}}})
		resp := readMsg(t, ws)
		fr := dig(resp, "toolResponse", "functionResponses").([]any)[0]
		if dig(fr, "id") != "c1" || dig(fr, "response", "result") != "3 elements" || dig(fr, "scheduling") != nil {
			t.Errorf("tool response = %v", resp)
		}
		_ = ws.WriteJSON(map[string]any{"serverContent": map[string]any{"outputTranscription": map[string]any{"text": "Opening Notes."}}})
		_ = ws.WriteJSON(map[string]any{"serverContent": map[string]any{"inputTranscription": map[string]any{"text": "stop"}}})
		_ = ws.WriteJSON(map[string]any{"serverContent": map[string]any{"turnComplete": true}})
		_ = ws.WriteJSON(map[string]any{"serverContent": map[string]any{"interrupted": true}})
		_ = ws.WriteJSON(map[string]any{"toolCallCancellation": map[string]any{"ids": []string{"c1"}}})
		// Wait for the client to close.
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	})
	c, err := dialGeminiLive(context.Background(), url, "gemini-test", "test-key", "be brief", liveToolDefs())
	if err != nil {
		t.Fatal(err)
	}
	if c.AudioRate() != 16000 {
		t.Fatalf("rate = %d", c.AudioRate())
	}
	if err := c.SendAudio(make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	if err := c.SendFrame([]byte{0xff, 0xd8}); err != nil {
		t.Fatal(err)
	}
	ev := nextEvent(t, c, "tool_call")
	if ev.CallID != "c1" || ev.Name != "find" || ev.Args != "{}" {
		t.Fatalf("tool call = %+v", ev)
	}
	if err := c.SendToolResult("c1", "find", "3 elements"); err != nil {
		t.Fatal(err)
	}
	if ev := nextEvent(t, c, "text"); ev.Text != "Opening Notes." {
		t.Fatalf("text = %q", ev.Text)
	}
	if ev := nextEvent(t, c, "user_text"); ev.Text != "stop" {
		t.Fatalf("user text = %q", ev.Text)
	}
	nextEvent(t, c, "turn_done")
	nextEvent(t, c, "interrupted")
	nextEvent(t, c, "cancel_tools")
	_ = c.Close()
	<-done
}

func TestGeminiLiveResumesAfterGoAway(t *testing.T) {
	second := make(chan string, 1)
	url := fakeWS(t, func(n int, r *http.Request, ws *websocket.Conn) {
		setup := readMsg(t, ws)
		_ = ws.WriteJSON(map[string]any{"setupComplete": map[string]any{}})
		if n == 1 {
			_ = ws.WriteJSON(map[string]any{"sessionResumptionUpdate": map[string]any{"newHandle": "h-1", "resumable": true}})
			_ = ws.WriteJSON(map[string]any{"goAway": map[string]any{"timeLeft": "5s"}})
			time.Sleep(200 * time.Millisecond)
			return
		}
		h, _ := dig(setup, "setup", "sessionResumption", "handle").(string)
		second <- h
		_ = ws.WriteJSON(map[string]any{"serverContent": map[string]any{"outputTranscription": map[string]any{"text": "still here"}}})
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	})
	c, err := dialGeminiLive(context.Background(), url, "gemini-test", "k", "s", liveToolDefs())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case h := <-second:
		if h != "h-1" {
			t.Fatalf("resumed with handle %q", h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("didn't reconnect after GoAway")
	}
	if ev := nextEvent(t, c, "text"); ev.Text != "still here" {
		t.Fatalf("text after resume = %q", ev.Text)
	}
	if err := c.SendText("hello"); err != nil {
		t.Fatalf("send after resume: %v", err)
	}
}

func TestOpenAIRealtimeProtocol(t *testing.T) {
	done := make(chan struct{})
	url := fakeWS(t, func(n int, r *http.Request, ws *websocket.Conn) {
		defer close(done)
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("auth header = %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("model") != "gpt-test" {
			t.Errorf("model query = %q", r.URL.Query().Get("model"))
		}
		up := readMsg(t, ws)
		if up["type"] != "session.update" || dig(up, "session", "type") != "realtime" {
			t.Errorf("first message = %v", up)
		}
		if toJSON(dig(up, "session", "output_modalities")) != `["text"]` {
			t.Errorf("modalities = %v", dig(up, "session", "output_modalities"))
		}
		f := dig(up, "session", "audio", "input", "format")
		if dig(f, "type") != "audio/pcm" || dig(f, "rate") != float64(24000) {
			t.Errorf("audio format = %v", f)
		}
		if dig(up, "session", "audio", "input", "turn_detection", "type") != "server_vad" {
			t.Errorf("no server VAD")
		}
		if tools := toJSON(dig(up, "session", "tools")); !strings.Contains(tools, `"name":"act"`) || !strings.Contains(tools, `"type":"function"`) {
			t.Errorf("tools = %s", tools)
		}
		_ = ws.WriteJSON(map[string]any{"type": "session.updated"})

		if m := readMsg(t, ws); m["type"] != "input_audio_buffer.append" || m["audio"] == "" {
			t.Errorf("audio = %v", m)
		}
		m := readMsg(t, ws)
		if m["type"] != "conversation.item.create" || !strings.HasPrefix(toJSON(m), `{"item":{"content":[{"image_url":"data:image/jpeg;base64,`) {
			t.Errorf("frame = %v", toJSON(m))
		}
		_ = ws.WriteJSON(map[string]any{"type": "response.created"})
		_ = ws.WriteJSON(map[string]any{"type": "response.output_text.delta", "delta": "On it."})
		_ = ws.WriteJSON(map[string]any{"type": "response.function_call_arguments.done", "call_id": "c1", "name": "find", "arguments": "{}"})
		_ = ws.WriteJSON(map[string]any{"type": "response.function_call_arguments.done", "call_id": "c2", "name": "say", "arguments": `{"text":"hi"}`})
		_ = ws.WriteJSON(map[string]any{"type": "response.done"})
		// Two outputs, then exactly one response.create.
		var got []string
		for len(got) < 3 {
			m := readMsg(t, ws)
			if m == nil {
				return
			}
			s, _ := m["type"].(string)
			if s == "conversation.item.create" {
				s += ":" + toJSON(dig(m, "item", "call_id"))
			}
			got = append(got, s)
		}
		want := `conversation.item.create:"c1"|conversation.item.create:"c2"|response.create`
		if strings.Join(got, "|") != want {
			t.Errorf("after tool calls got %v", got)
		}
		_ = ws.WriteJSON(map[string]any{"type": "input_audio_buffer.speech_started"})
		_ = ws.WriteJSON(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "stop"})
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	})
	c, err := dialOpenAIRealtime(context.Background(), url, "gpt-test", "sk-test", "be brief", liveToolDefs())
	if err != nil {
		t.Fatal(err)
	}
	if c.AudioRate() != 24000 {
		t.Fatalf("rate = %d", c.AudioRate())
	}
	_ = c.SendAudio(make([]byte, 480))
	_ = c.SendFrame([]byte{0xff, 0xd8})
	if ev := nextEvent(t, c, "text"); ev.Text != "On it." {
		t.Fatalf("text = %q", ev.Text)
	}
	ev1 := nextEvent(t, c, "tool_call")
	ev2 := nextEvent(t, c, "tool_call")
	if ev1.CallID != "c1" || ev2.CallID != "c2" || ev2.Args != `{"text":"hi"}` {
		t.Fatalf("calls = %+v %+v", ev1, ev2)
	}
	nextEvent(t, c, "turn_done")
	_ = c.SendToolResult("c1", "find", "elements")
	_ = c.SendToolResult("c2", "say", "Shown.")
	nextEvent(t, c, "user_speaking")
	if ev := nextEvent(t, c, "user_text"); ev.Text != "stop" {
		t.Fatalf("user text = %q", ev.Text)
	}
	_ = c.Close()
	<-done
}

func TestOpenAIRealtimeSetupError(t *testing.T) {
	url := fakeWS(t, func(n int, r *http.Request, ws *websocket.Conn) {
		readMsg(t, ws)
		_ = ws.WriteJSON(map[string]any{"type": "error", "error": map[string]any{"message": "Invalid model"}})
	})
	_, err := dialOpenAIRealtime(context.Background(), url, "nope", "k", "s", liveToolDefs())
	if err == nil || !strings.Contains(err.Error(), "Invalid model") {
		t.Fatalf("err = %v", err)
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func testJPEG(t *testing.T, paint func(img *image.RGBA)) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{240, 240, 245, 255})
		}
	}
	if paint != nil {
		paint(img)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFrameChangeDetection(t *testing.T) {
	base, _ := frameSig(testJPEG(t, nil))
	same, _ := frameSig(testJPEG(t, nil))
	cursor, _ := frameSig(testJPEG(t, func(img *image.RGBA) {
		for y := 100; y < 112; y++ {
			for x := 200; x < 208; x++ {
				img.Set(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}))
	window, _ := frameSig(testJPEG(t, func(img *image.RGBA) {
		for y := 50; y < 250; y++ {
			for x := 100; x < 400; x++ {
				img.Set(x, y, color.RGBA{30, 30, 60, 255})
			}
		}
	}))
	if frameChanged(base, same) {
		t.Error("identical frames counted as changed")
	}
	if frameChanged(base, cursor) {
		t.Error("a pointer-sized change counted as a new screen")
	}
	if !frameChanged(base, window) {
		t.Error("a new window wasn't noticed")
	}
	if _, err := frameSig([]byte("not a jpeg")); err == nil {
		t.Error("bad JPEG accepted")
	}
}

func TestResamplePCM16(t *testing.T) {
	in := make([]byte, 2*160) // 10 ms at 16 kHz
	for i := 0; i < 160; i++ {
		v := int16(i * 100)
		in[2*i], in[2*i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	out := resamplePCM16(in, 16000, 24000)
	if len(out) != 2*240 {
		t.Fatalf("len = %d", len(out))
	}
	at := func(b []byte, i int) int16 { return int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8) }
	// Sample 3 at 24 kHz sits at sample 2 at 16 kHz.
	if at(out, 3) != 200 || at(out, 0) != 0 {
		t.Fatalf("samples = %d %d", at(out, 0), at(out, 3))
	}
	if same := resamplePCM16(in, 16000, 16000); len(same) != len(in) {
		t.Fatal("same rate changed the audio")
	}
}

func TestLiveArgTextAndIDs(t *testing.T) {
	cases := map[string]string{`"{\"id\": 3}"`: `{"id": 3}`, `{"id":3}`: `{"id":3}`, ``: `{}`, `null`: `{}`, `""`: `{}`}
	for in, want := range cases {
		if got := liveArgText(json.RawMessage(in)); got != want {
			t.Errorf("liveArgText(%s) = %s", in, got)
		}
	}
	mk := func(args string) []oaToolCall {
		return []oaToolCall{{Function: oaFunction{Name: "x", Arguments: args}}}
	}
	if !usesIDs(mk(`{"id":2}`)) || !usesIDs(mk(`{"from_id":1,"to_id":2}`)) || usesIDs(mk(`{"name":"Notes"}`)) {
		t.Error("usesIDs is wrong")
	}
}

func TestLiveToolsLeaveOutConversationTools(t *testing.T) {
	for _, n := range []string{"done", "look", "ask_user", "point"} {
		if liveActAllowed[n] {
			t.Errorf("%s shouldn't be offered in Live mode", n)
		}
	}
	for _, n := range []string{"click", "type_text", "press_key", "open_app"} {
		if !liveActAllowed[n] {
			t.Errorf("%s missing", n)
		}
	}
	sys := liveSystem(liveActTools())
	if !strings.Contains(sys, "- click:") || strings.Contains(sys, "—") {
		t.Error("system text should list the actions and use no em dashes")
	}
}

// liveTestApp is an App with a Live agent over the fake helper.
func liveTestApp(t *testing.T, io pilotIO) (*App, *[]string) {
	t.Helper()
	g, asked := newTestAgent(t, io, &scripted{}, PilotConfig{})
	g.prepareLive()
	a := &App{}
	a.live.on, a.live.agent = true, g
	return a, asked
}

func TestLiveActGoesThroughPilotChecks(t *testing.T) {
	io := &fakePilotIO{tree: notesTree()}
	a, asked := liveTestApp(t, io)
	ctx := context.Background()

	// Element numbers need a find first.
	out, _ := a.liveTool(ctx, "act", `{"calls":[{"name":"click","arguments":"{\"id\":0}"}]}`)
	if !strings.Contains(out, "Call find") {
		t.Fatalf("click without find: %s", out)
	}
	if list, _ := a.liveTool(ctx, "find", `{}`); !strings.Contains(list, "New Note") {
		t.Fatalf("find = %s", list)
	}
	out, _ = a.liveTool(ctx, "act", `{"calls":[{"name":"click","arguments":"{\"id\":0}"}]}`)
	if !strings.HasPrefix(out, "1. click:") || strings.Contains(out, "Not done") {
		t.Fatalf("click after find: %s", out)
	}
	if !containsCall(io, "press") && !containsCall(io, "click") {
		t.Fatalf("nothing was clicked: %v", io.calls)
	}
	// The numbers are stale after acting.
	if out, _ = a.liveTool(ctx, "act", `{"calls":[{"name":"click","arguments":"{\"id\":0}"}]}`); !strings.Contains(out, "Call find") {
		t.Fatalf("second click reused old numbers: %s", out)
	}

	// Password fields are refused, as in a normal Pilot step.
	a.liveTool(ctx, "find", `{}`)
	out, _ = a.liveTool(ctx, "act", `{"calls":[{"name":"type_text","arguments":"{\"id\":4,\"text\":\"hunter2\"}"}]}`)
	if strings.Contains(strings.Join(io.calls, ","), "setText") || !strings.Contains(strings.ToLower(out), "password") {
		t.Fatalf("typed into a password field: %s %v", out, io.calls)
	}

	// Risky clicks ask first; the test agent answers skip.
	a.liveTool(ctx, "find", `{}`)
	n := len(*asked)
	a.liveTool(ctx, "act", `{"calls":[{"name":"click","arguments":"{\"id\":5}"}]}`)
	if len(*asked) != n+1 {
		t.Fatalf("Delete didn't ask: %v", *asked)
	}

	// Tools that belong to a normal run aren't available.
	if out, _ = a.liveTool(ctx, "act", `{"calls":[{"name":"done","arguments":"{}"}]}`); !strings.Contains(out, "isn't a Pilot action") {
		t.Fatalf("done allowed: %s", out)
	}
	if out, stop := a.liveTool(ctx, "stop", `{}`); !stop || out == "" {
		t.Fatal("stop didn't stop")
	}
}

func containsCall(f *fakePilotIO, cmd string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == cmd {
			return true
		}
	}
	return false
}

func TestLiveActWaitsWhileATaskRuns(t *testing.T) {
	a, _ := liveTestApp(t, &fakePilotIO{tree: notesTree()})
	a.pilot.running = true
	if out, _ := a.liveTool(context.Background(), "act", `{"calls":[{"name":"open_app","arguments":"{\"name\":\"Notes\"}"}]}`); !strings.Contains(out, "task is running") {
		t.Fatalf("acted during a task: %s", out)
	}
	if out := a.liveTask("status", ""); !strings.Contains(out, "Working on") {
		t.Fatalf("status = %s", out)
	}
}

// fakeLiveConn records what the session sends.
type fakeLiveConn struct {
	mu      sync.Mutex
	events  chan liveEvent
	results []string
	texts   []string
	closed  bool
}

func (f *fakeLiveConn) AudioRate() int           { return 16000 }
func (f *fakeLiveConn) SendAudio([]byte) error   { return nil }
func (f *fakeLiveConn) SendFrame([]byte) error   { return nil }
func (f *fakeLiveConn) Events() <-chan liveEvent { return f.events }
func (f *fakeLiveConn) SendText(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, s)
	return nil
}
func (f *fakeLiveConn) SendToolResult(id, name, out string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results = append(f.results, id+"="+out)
	return nil
}
func (f *fakeLiveConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func TestLiveSessionLoop(t *testing.T) {
	a, _ := liveTestApp(t, &fakePilotIO{tree: notesTree()})
	conn := &fakeLiveConn{events: make(chan liveEvent, 8)}
	ctx, cancel := context.WithCancel(context.Background())
	a.live.conn, a.live.cancel = conn, cancel
	go a.liveEvents(ctx, conn, nil, PilotConfig{})

	// Tool calls run in order and their results go back.
	conn.events <- liveEvent{Kind: "tool_call", CallID: "c1", Name: "find", Args: "{}"}
	conn.events <- liveEvent{Kind: "tool_call", CallID: "c2", Name: "say", Args: `{"text":"Hi"}`}
	liveWaitFor(t, func() bool {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return len(conn.results) == 2
	})
	if !strings.HasPrefix(conn.results[0], "c1=") || conn.results[1] != "c2=Shown." {
		t.Fatalf("results = %v", conn.results)
	}

	// Talking over the model cancels the running actions.
	cancelled := make(chan struct{})
	a.live.mu.Lock()
	a.live.actCancel = func() { close(cancelled) }
	a.live.mu.Unlock()
	conn.events <- liveEvent{Kind: "interrupted"}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("interruption didn't cancel the actions")
	}
	a.live.mu.Lock()
	a.live.actCancel = nil
	a.live.mu.Unlock()

	// Replies are collected per turn and logged.
	conn.events <- liveEvent{Kind: "text", Text: "Opened "}
	conn.events <- liveEvent{Kind: "text", Text: "Notes."}
	conn.events <- liveEvent{Kind: "turn_done"}
	liveWaitFor(t, func() bool {
		a.pilot.mu.Lock()
		defer a.pilot.mu.Unlock()
		for _, e := range a.pilot.log {
			if e.Text == "Opened Notes." {
				return true
			}
		}
		return false
	})

	// Saying "stop" turns Live mode off.
	conn.events <- liveEvent{Kind: "user_text", Text: "stop"}
	liveWaitFor(t, func() bool { return !a.liveOn() })
	conn.mu.Lock()
	closed := conn.closed
	conn.mu.Unlock()
	if !closed {
		t.Fatal("connection left open")
	}
}

func TestLiveTypedTextGoesToTheModel(t *testing.T) {
	a, _ := liveTestApp(t, &fakePilotIO{tree: notesTree()})
	conn := &fakeLiveConn{events: make(chan liveEvent, 1)}
	a.live.conn = conn
	a.liveSendText("open my notes")
	if len(conn.texts) != 1 || conn.texts[0] != "open my notes" {
		t.Fatalf("texts = %v", conn.texts)
	}
}

func TestLiveIdleWatch(t *testing.T) {
	a, _ := liveTestApp(t, &fakePilotIO{tree: notesTree()})
	conn := &fakeLiveConn{events: make(chan liveEvent, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	a.live.conn, a.live.cancel = conn, cancel
	a.live.activeAt = time.Now().Add(-time.Hour)
	old := liveWatchEvery
	liveWatchEvery = 10 * time.Millisecond
	t.Cleanup(func() { liveWatchEvery = old })
	go a.liveWatch(ctx, time.Minute)
	liveWaitFor(t, func() bool { return !a.liveOn() })
}

func TestLiveConfigDefaults(t *testing.T) {
	var c LiveConfig
	if c.provider() != "gemini" || c.model() != liveGeminiModel || c.idle() != 10*time.Minute {
		t.Fatalf("defaults: %s %s %v", c.provider(), c.model(), c.idle())
	}
	c = LiveConfig{Provider: "openai", IdleMinutes: 3}
	if c.model() != liveOpenAIModel || c.idle() != 3*time.Minute {
		t.Fatal("openai defaults")
	}
}

func TestLiveKeyFromEndpointOrSaved(t *testing.T) {
	a := &App{}
	a.settings.Endpoints = []Endpoint{{ID: "g", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", APIKey: "gem-key"}}
	if k, src := a.liveKey("gemini"); k != "gem-key" || src != "endpoint" {
		t.Fatalf("got %q %q", k, src)
	}
	if k, _ := a.liveKey("openai"); k != "" {
		t.Fatal("found an OpenAI key that isn't there")
	}
	_ = a.SetLiveKey("openai", " sk-own ")
	if k, src := a.liveKey("openai"); k != "sk-own" || src != "saved" {
		t.Fatalf("saved key: %q %q", k, src)
	}
	if st := a.LiveStatus(); st.On || st.Provider != "gemini" || st.KeySource != "endpoint" {
		t.Fatalf("status = %+v", st)
	}
}

func liveWaitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}
