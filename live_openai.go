package main

// OpenAI Realtime API over WebSocket.
//
// Docs followed (December 2026):
//   - Conversations guide (session.update, text output, images, function calls):
//     https://developers.openai.com/api/docs/guides/realtime-conversations
//   - Client events: https://developers.openai.com/api/reference/resources/realtime/client-events
//   - Server events: https://developers.openai.com/api/reference/resources/realtime/server-events
//   - WebSocket connection: https://developers.openai.com/api/docs/guides/realtime-websockets
//
// The session answers in text only (output_modalities ["text"]), takes
// 24 kHz 16-bit mono PCM with server voice activity detection, and gets
// frames as user messages with an input_image part. Frames are added to the
// conversation without asking for a response, so they cost input tokens only.

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const openAIRealtimeURL = "wss://api.openai.com/v1/realtime"

type openAIRealtime struct {
	mu      sync.Mutex
	ws      *websocket.Conn
	closing bool
	events  chan liveEvent
	// A response can hold several function calls. The model is asked to go
	// on (response.create) once, after the response is done and every call
	// has its output; asking while a response is active is an error.
	pending    int  // calls without an output yet
	responding bool // a response is in progress
	outputs    bool // outputs sent since the last response.create
}

func dialOpenAIRealtime(ctx context.Context, base, model, key, system string, tools []ToolDef) (*openAIRealtime, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("model", model)
	u.RawQuery = q.Encode()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+key)
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	ws, resp, err := d.DialContext(ctx, u.String(), hdr)
	if err != nil {
		if resp != nil {
			return nil, errors.New("the server refused the connection (" + resp.Status + ")")
		}
		return nil, errors.New("couldn't reach the Realtime API")
	}
	o := &openAIRealtime{ws: ws, events: make(chan liveEvent, 64)}
	if err := ws.WriteJSON(openAISessionUpdate(model, system, tools)); err != nil {
		ws.Close()
		return nil, err
	}
	// Wait for session.updated, so a bad model name or key shows up now.
	_ = ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		var ev struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := ws.ReadJSON(&ev); err != nil {
			ws.Close()
			return nil, errors.New("the Realtime API closed the session during setup: " + closeReason(err))
		}
		if ev.Type == "error" {
			ws.Close()
			msg := "unknown error"
			if ev.Error != nil {
				msg = ev.Error.Message
			}
			return nil, errors.New(msg)
		}
		if ev.Type == "session.updated" {
			break
		}
	}
	_ = ws.SetReadDeadline(time.Time{})
	go o.read()
	return o, nil
}

func openAISessionUpdate(model, system string, tools []ToolDef) map[string]any {
	var ts []map[string]any
	for _, t := range tools {
		ts = append(ts, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Parameters})
	}
	return map[string]any{"type": "session.update", "session": map[string]any{
		"type":              "realtime",
		"model":             model,
		"instructions":      system,
		"output_modalities": []string{"text"},
		"audio": map[string]any{"input": map[string]any{
			"format":         map[string]any{"type": "audio/pcm", "rate": 24000},
			"turn_detection": map[string]any{"type": "server_vad"},
			// A transcript of what the user said, so "stop" and spoken
			// approvals work. gpt-transcribe is the one for committed audio
			// over WebSocket.
			"transcription": map[string]any{"model": "gpt-transcribe"},
		}},
		"tools":       ts,
		"tool_choice": "auto",
	}}
}

func (o *openAIRealtime) AudioRate() int           { return 24000 }
func (o *openAIRealtime) Events() <-chan liveEvent { return o.events }

func (o *openAIRealtime) write(v any) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closing {
		return errors.New("Live session is closed")
	}
	_ = o.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return o.ws.WriteJSON(v)
}

func (o *openAIRealtime) SendAudio(pcm []byte) error {
	return o.write(map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(pcm)})
}

func (o *openAIRealtime) SendFrame(jpeg []byte) error {
	return o.write(map[string]any{"type": "conversation.item.create", "item": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_image", "image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}},
	}})
}

func (o *openAIRealtime) SendText(text string) error {
	if err := o.write(map[string]any{"type": "conversation.item.create", "item": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": text}},
	}}); err != nil {
		return err
	}
	return o.write(map[string]any{"type": "response.create"})
}

func (o *openAIRealtime) SendToolResult(callID, name, output string) error {
	if err := o.write(map[string]any{"type": "conversation.item.create", "item": map[string]any{
		"type": "function_call_output", "call_id": callID, "output": output,
	}}); err != nil {
		return err
	}
	o.mu.Lock()
	if o.pending > 0 {
		o.pending--
	}
	o.outputs = true
	goOn := o.pending == 0 && !o.responding
	if goOn {
		o.outputs = false
	}
	o.mu.Unlock()
	if goOn {
		return o.write(map[string]any{"type": "response.create"})
	}
	return nil
}

// responseDone is called when a response ends: if its calls all have
// outputs already, ask the model to go on.
func (o *openAIRealtime) responseDone() {
	o.mu.Lock()
	o.responding = false
	goOn := o.pending == 0 && o.outputs
	if goOn {
		o.outputs = false
	}
	o.mu.Unlock()
	if goOn {
		_ = o.write(map[string]any{"type": "response.create"})
	}
}

func (o *openAIRealtime) Close() error {
	o.mu.Lock()
	if o.closing {
		o.mu.Unlock()
		return nil
	}
	o.closing = true
	o.mu.Unlock()
	_ = o.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	return o.ws.Close()
}

func (o *openAIRealtime) emit(ev liveEvent) {
	select {
	case o.events <- ev:
	case <-time.After(5 * time.Second):
	}
}

func (o *openAIRealtime) read() {
	defer close(o.events)
	for {
		var ev struct {
			Type       string `json:"type"`
			Delta      string `json:"delta"`
			Transcript string `json:"transcript"`
			CallID     string `json:"call_id"`
			Name       string `json:"name"`
			Arguments  string `json:"arguments"`
			Error      *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := o.ws.ReadJSON(&ev); err != nil {
			o.mu.Lock()
			closing := o.closing
			o.closing = true
			o.mu.Unlock()
			if !closing {
				o.emit(liveEvent{Kind: "closed", Text: closeReason(err)})
			}
			return
		}
		switch ev.Type {
		case "response.output_text.delta":
			o.emit(liveEvent{Kind: "text", Text: ev.Delta})
		case "response.created":
			o.mu.Lock()
			o.responding = true
			o.mu.Unlock()
		case "response.done":
			o.emit(liveEvent{Kind: "turn_done"})
			o.responseDone()
		case "response.function_call_arguments.done":
			o.mu.Lock()
			o.pending++
			o.mu.Unlock()
			args := ev.Arguments
			if args == "" {
				args = "{}"
			}
			o.emit(liveEvent{Kind: "tool_call", CallID: ev.CallID, Name: ev.Name, Args: args})
		case "input_audio_buffer.speech_started":
			o.emit(liveEvent{Kind: "user_speaking"})
		case "conversation.item.input_audio_transcription.completed":
			o.emit(liveEvent{Kind: "user_text", Text: ev.Transcript})
		case "error":
			msg := "unknown error"
			if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			o.emit(liveEvent{Kind: "error", Text: msg})
		}
	}
}

var _ liveConn = (*openAIRealtime)(nil)
var _ liveConn = (*geminiLive)(nil)
