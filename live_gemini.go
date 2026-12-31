package main

// Gemini Live API over WebSocket (BidiGenerateContent).
//
// Docs followed (December 2026):
//   - API reference: https://ai.google.dev/api/live
//   - WebSocket quick start: https://ai.google.dev/gemini-api/docs/live-api/get-started-websocket
//   - Session management (resumption, GoAway, compression): https://ai.google.dev/gemini-api/docs/live-session
//   - Tools and function behavior: https://ai.google.dev/gemini-api/docs/live-api/tools
//   - Models: https://ai.google.dev/gemini-api/docs/models
//
// Current Live models answer in audio only, so the session asks for AUDIO
// with outputAudioTranscription and uses the transcript as the reply text;
// the audio itself is dropped. Audio-and-video sessions end after 2 minutes
// without context window compression, so a sliding window is turned on, and
// session resumption carries the session over a GoAway reconnect.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const geminiLiveURL = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"

type geminiLive struct {
	base, model, key, system string
	tools                    []ToolDef

	mu      sync.Mutex // guards ws writes and the fields below
	ws      *websocket.Conn
	handle  string // newest resumable session handle
	closing bool
	resumes int

	events chan liveEvent
	done   chan struct{}
}

func dialGeminiLive(ctx context.Context, base, model, key, system string, tools []ToolDef) (*geminiLive, error) {
	g := &geminiLive{base: base, model: model, key: key, system: system, tools: tools,
		events: make(chan liveEvent, 64), done: make(chan struct{})}
	ws, err := g.connect(ctx, "")
	if err != nil {
		return nil, err
	}
	g.ws = ws
	go g.read(ws)
	return g, nil
}

// geminiSchema turns a JSON Schema object (as Pilot's tools use) into the
// OpenAPI subset Gemini's function declarations take: upper-case types.
func geminiSchema(raw json.RawMessage) any {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{"type": "OBJECT"}
	}
	var fix func(any) any
	fix = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, val := range t {
				if k == "type" {
					if s, ok := val.(string); ok {
						out[k] = strings.ToUpper(s)
						continue
					}
				}
				out[k] = fix(val)
			}
			if props, ok := out["properties"].(map[string]any); ok && len(props) == 0 {
				delete(out, "properties") // Gemini rejects an empty properties object
				delete(out, "required")
			}
			return out
		case []any:
			for i := range t {
				t[i] = fix(t[i])
			}
			return t
		}
		return x
	}
	return fix(v)
}

func (g *geminiLive) setupMessage(handle string) map[string]any {
	var decls []map[string]any
	for _, t := range g.tools {
		d := map[string]any{"name": t.Name, "description": t.Description}
		if p := geminiSchema(t.Parameters); p != nil {
			if m, ok := p.(map[string]any); !ok || len(m) > 1 || m["type"] != "OBJECT" {
				d["parameters"] = p
			}
		}
		// find and act wait for their results; the others can run while the
		// conversation goes on.
		if t.Name == "find" || t.Name == "act" {
			d["behavior"] = "BLOCKING"
		}
		decls = append(decls, d)
	}
	resume := map[string]any{}
	if handle != "" {
		resume["handle"] = handle
	}
	model := g.model
	if !strings.HasPrefix(model, "models/") {
		model = "models/" + model
	}
	return map[string]any{"setup": map[string]any{
		"model":                    model,
		"generationConfig":         map[string]any{"responseModalities": []string{"AUDIO"}},
		"systemInstruction":        map[string]any{"parts": []map[string]any{{"text": g.system}}},
		"tools":                    []map[string]any{{"functionDeclarations": decls}},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
		"sessionResumption":        resume,
		"contextWindowCompression": map[string]any{"slidingWindow": map[string]any{}},
	}}
}

// connect opens a WebSocket, sends setup and waits for setupComplete.
func (g *geminiLive) connect(ctx context.Context, handle string) (*websocket.Conn, error) {
	u, err := url.Parse(g.base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("key", g.key)
	u.RawQuery = q.Encode()
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	ws, resp, err := d.DialContext(ctx, u.String(), http.Header{})
	if err != nil {
		if resp != nil {
			return nil, errors.New("the server refused the connection (" + resp.Status + ")")
		}
		return nil, errors.New("couldn't reach the Live API")
	}
	if err := ws.WriteJSON(g.setupMessage(handle)); err != nil {
		ws.Close()
		return nil, err
	}
	_ = ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		var msg map[string]json.RawMessage
		if err := ws.ReadJSON(&msg); err != nil {
			ws.Close()
			return nil, errors.New("the Live API closed the session during setup: " + closeReason(err))
		}
		if _, ok := msg["setupComplete"]; ok {
			break
		}
	}
	_ = ws.SetReadDeadline(time.Time{})
	return ws, nil
}

func closeReason(err error) string {
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		if ce.Text != "" {
			return ce.Text
		}
		return "code " + strconv.Itoa(ce.Code)
	}
	return err.Error()
}

func (g *geminiLive) AudioRate() int           { return 16000 }
func (g *geminiLive) Events() <-chan liveEvent { return g.events }

func (g *geminiLive) write(v any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closing || g.ws == nil {
		return errors.New("Live session is closed")
	}
	_ = g.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return g.ws.WriteJSON(v)
}

func (g *geminiLive) SendAudio(pcm []byte) error {
	return g.write(map[string]any{"realtimeInput": map[string]any{"audio": map[string]any{
		"data": base64.StdEncoding.EncodeToString(pcm), "mimeType": "audio/pcm;rate=16000"}}})
}

func (g *geminiLive) SendFrame(jpeg []byte) error {
	return g.write(map[string]any{"realtimeInput": map[string]any{"video": map[string]any{
		"data": base64.StdEncoding.EncodeToString(jpeg), "mimeType": "image/jpeg"}}})
}

func (g *geminiLive) SendText(text string) error {
	return g.write(map[string]any{"realtimeInput": map[string]any{"text": text}})
}

func (g *geminiLive) SendToolResult(callID, name, output string) error {
	resp := map[string]any{"id": callID, "name": name, "response": map[string]any{"result": output}}
	if name != "find" && name != "act" {
		resp["scheduling"] = "WHEN_IDLE" // non-blocking calls: tell the user when the model is free
	}
	return g.write(map[string]any{"toolResponse": map[string]any{"functionResponses": []any{resp}}})
}

func (g *geminiLive) Close() error {
	g.mu.Lock()
	if g.closing {
		g.mu.Unlock()
		return nil
	}
	g.closing = true
	ws := g.ws
	g.mu.Unlock()
	if ws != nil {
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = ws.Close()
	}
	return nil
}

func (g *geminiLive) emit(ev liveEvent) {
	select {
	case g.events <- ev:
	case <-time.After(5 * time.Second):
		// The app stopped reading; drop rather than block the socket.
	}
}

type geminiServerMsg struct {
	SetupComplete *json.RawMessage `json:"setupComplete"`
	ServerContent *struct {
		ModelTurn *struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"modelTurn"`
		TurnComplete        bool                   `json:"turnComplete"`
		Interrupted         bool                   `json:"interrupted"`
		InputTranscription  *struct{ Text string } `json:"inputTranscription"`
		OutputTranscription *struct{ Text string } `json:"outputTranscription"`
	} `json:"serverContent"`
	ToolCall *struct {
		FunctionCalls []struct {
			ID   string          `json:"id"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		} `json:"functionCalls"`
	} `json:"toolCall"`
	ToolCallCancellation *struct {
		IDs []string `json:"ids"`
	} `json:"toolCallCancellation"`
	GoAway *struct {
		TimeLeft string `json:"timeLeft"`
	} `json:"goAway"`
	SessionResumptionUpdate *struct {
		NewHandle string `json:"newHandle"`
		Resumable bool   `json:"resumable"`
	} `json:"sessionResumptionUpdate"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// read handles one connection's messages. On GoAway, or when the connection
// drops while a resumable handle is known, it reconnects once per drop.
func (g *geminiLive) read(ws *websocket.Conn) {
	userText := ""
	for {
		var msg geminiServerMsg
		if err := ws.ReadJSON(&msg); err != nil {
			g.mu.Lock()
			closing, current, handle := g.closing, g.ws == ws, g.handle
			g.mu.Unlock()
			if closing || !current {
				if closing && current {
					close(g.events)
				}
				return
			}
			if handle != "" && g.resume() {
				return
			}
			g.emit(liveEvent{Kind: "closed", Text: closeReason(err)})
			g.mu.Lock()
			g.closing = true
			g.mu.Unlock()
			close(g.events)
			return
		}
		if msg.Error != nil && msg.Error.Message != "" {
			g.emit(liveEvent{Kind: "error", Text: msg.Error.Message})
		}
		if u := msg.SessionResumptionUpdate; u != nil && u.Resumable && u.NewHandle != "" {
			g.mu.Lock()
			g.handle = u.NewHandle
			g.mu.Unlock()
		}
		if sc := msg.ServerContent; sc != nil {
			if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
				userText += sc.InputTranscription.Text
			}
			if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
				g.emit(liveEvent{Kind: "text", Text: sc.OutputTranscription.Text})
			}
			if sc.ModelTurn != nil {
				for _, p := range sc.ModelTurn.Parts {
					if p.Text != "" {
						g.emit(liveEvent{Kind: "text", Text: p.Text})
					}
				}
			}
			if sc.Interrupted {
				g.emit(liveEvent{Kind: "interrupted"})
			}
			if sc.TurnComplete {
				if strings.TrimSpace(userText) != "" {
					g.emit(liveEvent{Kind: "user_text", Text: userText})
					userText = ""
				}
				g.emit(liveEvent{Kind: "turn_done"})
			}
		}
		if tc := msg.ToolCall; tc != nil {
			if strings.TrimSpace(userText) != "" {
				// The user's words so far, so "stop" works mid-turn.
				g.emit(liveEvent{Kind: "user_text", Text: userText})
				userText = ""
			}
			for _, fc := range tc.FunctionCalls {
				args := string(fc.Args)
				if args == "" || args == "null" {
					args = "{}"
				}
				g.emit(liveEvent{Kind: "tool_call", CallID: fc.ID, Name: fc.Name, Args: args})
			}
		}
		if msg.ToolCallCancellation != nil {
			g.emit(liveEvent{Kind: "cancel_tools"})
		}
		if msg.GoAway != nil {
			if g.resume() {
				return
			}
		}
	}
}

// resume opens a new connection with the newest handle and swaps it in.
func (g *geminiLive) resume() bool {
	g.mu.Lock()
	handle, closing := g.handle, g.closing
	if g.resumes >= 20 {
		closing = true
	}
	g.resumes++
	old := g.ws
	g.mu.Unlock()
	if closing || handle == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, err := g.connect(ctx, handle)
	if err != nil {
		return false
	}
	g.mu.Lock()
	if g.closing {
		g.mu.Unlock()
		ws.Close()
		return false
	}
	g.ws = ws
	g.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	go g.read(ws)
	return true
}
