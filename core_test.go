package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type rec struct {
	mu                 sync.Mutex
	ev                 []string
	content, reasoning strings.Builder
	done               chan DoneEvent
}

func (r *rec) emit(name string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ev = append(r.ev, name)
	switch d := data.(type) {
	case DeltaEvent:
		r.content.WriteString(d.Content)
		r.reasoning.WriteString(d.Reasoning)
	case DoneEvent:
		r.done <- d
	}
}

func TestStreaming(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b := make([]byte, 10000)
		n, _ := req.Body.Read(b)
		gotBody = string(b[:n])
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"model\":\"ds4\",\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking...\"}}]}\n\n")
		fl.Flush()
		for _, p := range []string{"Hel", "lo ", "wörld"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", p)
			fl.Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	r := &rec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(r.emit)
	ep := Endpoint{ID: "x", Name: "X", BaseURL: srv.URL + "/v1"}
	msgs := []Message{{Role: "user", Content: "hi", Attachments: []Attachment{{Name: "a.txt", Content: "file body"}}}}
	if err := cs.Start(ep, chatOptions{Model: "m1", System: "be brief", Temperature: 0.5}, ChatRequest{StreamID: "s1", Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	d := <-r.done
	if d.Error != "" || d.FinishReason != "stop" || d.Model != "ds4" {
		t.Fatalf("done=%+v", d)
	}
	if r.content.String() != "Hello wörld" || r.reasoning.String() != "thinking..." {
		t.Fatalf("content=%q reasoning=%q", r.content.String(), r.reasoning.String())
	}
	for _, want := range []string{`"model":"m1"`, `"stream":true`, `be brief`, `file body`, `\u003cfile name=\"a.txt\"\u003e`} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body missing %s: %s", want, gotBody)
		}
	}
}

func TestStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := 0; i < 100; i++ {
			select {
			case <-req.Context().Done():
				return
			default:
			}
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	r := &rec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(r.emit)
	cs.Start(Endpoint{BaseURL: srv.URL}, chatOptions{}, ChatRequest{StreamID: "s2", Messages: []Message{{Role: "user", Content: "x"}}})
	time.Sleep(200 * time.Millisecond)
	cs.Stop("s2")
	select {
	case d := <-r.done:
		if !d.Stopped || d.Error != "" {
			t.Fatalf("done=%+v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no done after stop")
	}
}

func TestConnRefused(t *testing.T) {
	r := &rec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(r.emit)
	cs.Start(Endpoint{Name: "ds4", BaseURL: "http://127.0.0.1:1/v1", Managed: true}, chatOptions{}, ChatRequest{StreamID: "s3", Messages: []Message{{Role: "user", Content: "x"}}})
	d := <-r.done
	if !strings.Contains(d.Error, "isn't running") {
		t.Fatalf("got %q", d.Error)
	}
}

func TestNonStreamJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"b"},{"id":"a"}]}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"z","choices":[{"message":{"content":"full reply"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	r := &rec{done: make(chan DoneEvent, 1)}
	cs := NewChatService(r.emit)
	ep := Endpoint{BaseURL: srv.URL}
	cs.Start(ep, chatOptions{}, ChatRequest{StreamID: "s4", Messages: []Message{{Role: "user", Content: "x"}}})
	d := <-r.done
	if d.Error != "" || r.content.String() != "full reply" {
		t.Fatalf("%+v %q", d, r.content.String())
	}
	ids, err := cs.ListModels(ep)
	if err != nil || strings.Join(ids, ",") != "a,b" {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestStore(t *testing.T) {
	s, err := NewStore(t.TempDir(), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.LoadSettings()
	if st.ActiveEndpoint != "ds4" || st.Endpoints[0].BaseURL != "http://127.0.0.1:8585/v1" {
		t.Fatalf("%+v", st)
	}
	st.Server.Port = 9000
	st, _ = s.SaveSettings(st)
	if st.Endpoints[0].BaseURL != "http://127.0.0.1:9000/v1" {
		t.Fatal("managed url not synced")
	}
	st2, _ := s.LoadSettings()
	if st2.Server.Port != 9000 {
		t.Fatal("not persisted")
	}
	s.SaveConversation(Conversation{ID: "c1", Title: "Redis", UpdatedAt: 1, Messages: []Message{{Role: "user", Content: "hello"}}})
	s.SaveConversation(Conversation{ID: "c2", Title: "Other", UpdatedAt: 2, Messages: []Message{{Role: "user", Content: "Some long text about Kubernetes clusters and pods"}}})
	all, _ := s.ListConversations("", "")
	if len(all) != 2 || all[0].ID != "c2" {
		t.Fatalf("%+v", all)
	}
	hits, _ := s.ListConversations("kubernetes", "")
	if len(hits) != 1 || hits[0].ID != "c2" || !strings.Contains(hits[0].Snippet, "Kubernetes") {
		t.Fatalf("%+v", hits)
	}
	if _, err := s.GetConversation("../x"); err == nil {
		t.Fatal("path traversal allowed")
	}
	s.DeleteConversation("c1")
	all, _ = s.ListConversations("", "")
	if len(all) != 1 {
		t.Fatal("delete failed")
	}
}

func TestServerManager(t *testing.T) {
	dir := t.TempDir()
	// fake ds4-server: a tiny Go-free shell server using python
	script := `#!/bin/sh
PORT=""
while [ $# -gt 0 ]; do case "$1" in --port) PORT="$2"; shift;; esac; shift; done
echo "fake starting on $PORT"
sleep 2
exec python3 -c "
import http.server,sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(s):
        s.send_response(200); s.send_header('Content-Type','application/json'); s.end_headers(); s.wfile.write(b'{\"data\":[{\"id\":\"ds4\"}]}')
    def log_message(*a): pass
http.server.HTTPServer(('127.0.0.1',$PORT),H).serve_forever()
"
`
	os.WriteFile(filepath.Join(dir, "ds4-server"), []byte(script), 0o755)
	var mu sync.Mutex
	states := []string{}
	emit := func(name string, data any) {
		if st, ok := data.(ServerStatus); ok {
			mu.Lock()
			states = append(states, st.State)
			mu.Unlock()
		}
	}
	m := NewServerManager(emit, filepath.Join(dir, "log.txt"), ServerConfig{Ds4Dir: dir, Port: 18585, Ctx: 1024})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for m.Status().State != "ready" && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if m.Status().State != "ready" {
		t.Fatalf("state %+v log=%s", m.Status(), m.Log(1000))
	}
	if !strings.Contains(m.Log(1000), "--ctx 1024 --port 18585") {
		t.Fatalf("log: %s", m.Log(1000))
	}
	m.Stop()
	if m.Status().State != "stopped" {
		t.Fatalf("after stop %+v", m.Status())
	}
	if healthy(18585, time.Second) {
		t.Fatal("still answering after stop (process group not killed)")
	}
	// missing binary (and no other install found)
	orig := findDs4
	findDs4 = func(string) string { return "" }
	defer func() { findDs4 = orig }()
	m2 := NewServerManager(emit, filepath.Join(dir, "log2.txt"), ServerConfig{Ds4Dir: filepath.Join(dir, "nope"), Port: 18586})
	if err := m2.Start(); err == nil || m2.Status().State != "error" {
		t.Fatal("expected error for missing binary")
	}
	mu.Lock()
	t.Logf("states: %v", states)
	mu.Unlock()
}
