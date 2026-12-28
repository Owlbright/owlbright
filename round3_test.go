package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// recUpstream is a fake OpenAI-style server that records request bodies.
type recUpstream struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
	reply  string
}

func newRecUpstream(t *testing.T) *recUpstream {
	u := &recUpstream{reply: "hello from the model"}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			fmt.Fprint(w, `{"data":[{"id":"m1"}]}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		u.bodies = append(u.bodies, body)
		reply := u.reply
		u.mu.Unlock()
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			b, _ := json.Marshal(reply)
			fmt.Fprintf(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":%s}}]}\n\ndata: [DONE]\n\n", b)
			return
		}
		b, _ := json.Marshal(reply)
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%s}}]}`, b)
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *recUpstream) last() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		return nil
	}
	return u.bodies[len(u.bodies)-1]
}

func newTestApp(t *testing.T, eps ...Endpoint) *App {
	t.Helper()
	store, err := NewStore(t.TempDir(), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	if len(eps) > 0 {
		st.Endpoints = eps
		st.ActiveEndpoint = eps[0].ID
	}
	st = normalizeSettings(st)
	if _, err := store.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.store = store
	a.settings = st
	a.chat = NewChatService(func(string, any) {})
	a.server = NewServerManager(func(string, any) {}, filepath.Join(store.Dir(), "log"), st.Server)
	a.index = NewIndexManager(store)
	a.mcp = NewMCPManager(func(string, any) {}, t.TempDir())
	a.api = NewAPIServer(apiBridge{a})
	return a
}

// ---------- settings ----------

func TestSettingsUpgrade(t *testing.T) {
	old := Settings{Endpoints: []Endpoint{
		{ID: "ds4", Name: "ds4", Managed: true},
		{ID: "lm", Name: "My LM Studio", BaseURL: "http://127.0.0.1:1234/v1"},
		{ID: "x", Name: "Other", BaseURL: "http://10.0.0.5:9000/v1"},
		{ID: "ol", Name: "Local", BaseURL: "http://127.0.0.1:11434/v1"},
	}}
	st := normalizeSettings(old)
	kinds := []string{}
	for _, e := range st.Endpoints {
		kinds = append(kinds, fmt.Sprintf("%s:%s:%v", e.ID, e.Kind, e.AutoStart))
	}
	want := "ds4:ds4:false lm:lmstudio:true x:openai:false ol:ollama:true"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("kinds %v", kinds)
	}
	if !st.AutoTitle || len(st.TestSuites) == 0 || st.Version != settingsVersion || st.Phone.Port != 8687 || st.Voice.WhisperModel == "" {
		t.Fatalf("defaults missing: %+v", st)
	}
	// A user who turned auto-start off keeps it off on the next load.
	st.Endpoints[1].AutoStart = false
	st.AutoTitle = false
	st2 := normalizeSettings(st)
	if st2.Endpoints[1].AutoStart || st2.AutoTitle {
		t.Fatal("upgrade defaults applied twice")
	}
}

func TestGenParams(t *testing.T) {
	cases := []struct {
		kind, thinking string
		want           string
	}{
		{"ds4", "off", `"think":false`},
		{"ds4", "on", `"think":true`},
		{"lmstudio", "off", `"reasoning_effort":"none"`},
		{"ollama", "off", `"reasoning_effort":"none"`},
		{"lmstudio", "on", `{"max_tokens":100}`},
		{"ds4", "", `{"max_tokens":100}`},
	}
	for _, c := range cases {
		body := map[string]any{}
		applyGenParams(body, chatOptions{Kind: c.kind, Thinking: c.thinking, MaxTokens: 100})
		b, _ := json.Marshal(body)
		if !strings.Contains(string(b), c.want) {
			t.Errorf("%s/%s: %s", c.kind, c.thinking, b)
		}
	}
}

func TestResolveParamsAndChatRequest(t *testing.T) {
	up := newRecUpstream(t)
	a := newTestApp(t, Endpoint{ID: "lm", Name: "LM", BaseURL: up.URL + "/v1", Kind: "lmstudio"})
	_, err := a.updateSettings(func(st *Settings) {
		st.Temperature = 0.7
		st.ModelParams = map[string]Params{"lm": {MaxTokens: 500}, "lm/m1": {Thinking: "off", Temperature: 0.2}}
	})
	if err != nil {
		t.Fatal(err)
	}
	ep, _ := a.endpoint("lm")
	p := a.resolveParams(ep, "m1", &Params{MaxTokens: 50})
	if p.Temperature != 0.2 || p.MaxTokens != 50 || p.Thinking != "off" {
		t.Fatalf("params %+v", p)
	}
	if p := a.resolveParams(ep, "other", nil); p.Temperature != 0.7 || p.MaxTokens != 500 || p.Thinking != "" {
		t.Fatalf("defaults %+v", p)
	}
	// StartChat sends them, plus folder excerpts in the system prompt.
	r := &rec{done: make(chan DoneEvent, 4)}
	a.chat = NewChatService(r.emit)
	err = a.StartChat(ChatRequest{StreamID: "s1", EndpointID: "lm", Model: "m1", Messages: []Message{{ID: "u", Role: "user", Content: "hi"}},
		Sources: []Source{{Path: "/x/notes.md", StartLine: 3, EndLine: 9, Text: "the secret word is plum"}}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.has("chat:done") })
	body := up.last()
	b, _ := json.Marshal(body)
	if !strings.Contains(string(b), `"reasoning_effort":"none"`) || body["temperature"] != 0.2 || !strings.Contains(string(b), "the secret word is plum") || !strings.Contains(string(b), `lines=\"3-9\"`) {
		t.Fatalf("request %s", b)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func (r *rec) has(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.ev {
		if e == name {
			return true
		}
	}
	return false
}

func TestGenerateTitle(t *testing.T) {
	up := newRecUpstream(t)
	up.reply = "<think>hmm</think>\n\"Go Mutex Basics.\"\nextra"
	a := newTestApp(t, Endpoint{ID: "o", Name: "O", BaseURL: up.URL + "/v1", Kind: "ollama"})
	title, err := a.GenerateTitle("o", "m1", "what is a mutex", "A mutex is...")
	if err != nil || title != "Go Mutex Basics" {
		t.Fatalf("%q %v", title, err)
	}
	if up.last()["reasoning_effort"] != "none" || up.last()["stream"] != false {
		t.Fatalf("body %v", up.last())
	}
	// doesn't start a server that's down
	a2 := newTestApp(t, Endpoint{ID: "d", Name: "D", BaseURL: "http://127.0.0.1:1/v1", Kind: "openai"})
	if _, err := a2.GenerateTitle("d", "", "q", "a"); err == nil {
		t.Fatal("expected error for unreachable server")
	}
}

// ---------- auto-start ----------

func TestRuntimeStarter(t *testing.T) {
	// A "server" that only starts answering after lms server start runs.
	var mu sync.Mutex
	up := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ok := up
		mu.Unlock()
		if !ok {
			// simulate a closed port with a hijacked connection drop
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()
	var ran []string
	rs := NewRuntimeStarter()
	rs.Wait = 5 * time.Second
	rs.LMS = func() string { return "/fake/lms" }
	rs.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		mu.Lock()
		up = true
		mu.Unlock()
		return []byte("Success! Server is now running"), nil
	}
	ep := Endpoint{ID: "lm", Name: "LM Studio", BaseURL: srv.URL + "/v1", Kind: "lmstudio", AutoStart: true}
	var statuses []string
	if err := rs.Ensure(context.Background(), ep, func(s string) { statuses = append(statuses, s) }); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || ran[0] != "/fake/lms server start" || statuses[0] != "Starting LM Studio…" {
		t.Fatalf("ran %v statuses %v", ran, statuses)
	}
	// Already running: nothing happens.
	if err := rs.Ensure(context.Background(), ep, func(string) {}); err != nil || len(ran) != 1 {
		t.Fatal("started twice")
	}
	// Auto-start off: friendly error.
	mu.Lock()
	up = false
	mu.Unlock()
	ep.AutoStart = false
	if err := rs.Ensure(context.Background(), ep, func(string) {}); err == nil || !strings.Contains(err.Error(), "Start automatically") {
		t.Fatalf("got %v", err)
	}
	// Ollama: opens the app if installed, otherwise runs ollama serve.
	var spawned []string
	rs.OllamaApp = filepath.Join(t.TempDir(), "missing.app")
	rs.Ollama = func() string { return "/fake/ollama" }
	rs.spawn = func(name string, args ...string) error {
		spawned = append(spawned, name+" "+strings.Join(args, " "))
		mu.Lock()
		up = true
		mu.Unlock()
		return nil
	}
	oep := Endpoint{ID: "ol", Name: "Ollama", BaseURL: srv.URL + "/v1", Kind: "ollama", AutoStart: true}
	mu.Lock()
	up = false
	mu.Unlock()
	if err := rs.Ensure(context.Background(), oep, func(string) {}); err != nil || len(spawned) != 1 || spawned[0] != "/fake/ollama serve" {
		t.Fatalf("%v %v", err, spawned)
	}
	app := t.TempDir()
	rs.OllamaApp = app
	mu.Lock()
	up = false
	mu.Unlock()
	if err := rs.Ensure(context.Background(), oep, func(string) {}); err != nil || spawned[1] != "open -g -a "+app {
		t.Fatalf("%v %v", err, spawned)
	}
}

// ---------- memory ----------

func TestParseVMStat(t *testing.T) {
	s := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               100000.
Pages active:                            2000000.
Pages inactive:                           300000.
Pages speculative:                         50000.
Pages throttled:                               0.
Pages wired down:                         900000.
Pages purgeable:                           10000.
`
	if got, want := parseVMStat(s), int64(460000*16384); got != want {
		t.Fatalf("got %d want %d", got, want)
	}
}

func TestLoadedModelsAndFit(t *testing.T) {
	var mu sync.Mutex
	var unloaded []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/models":
			fmt.Fprint(w, `{"models":[{"type":"llm","key":"qwen4-35b","display_name":"Qwen4 35B","size_bytes":21474836480,"loaded_instances":[{"id":"qwen4-35b"}]},
				{"type":"llm","key":"big-one","display_name":"Big","size_bytes":107374182400,"loaded_instances":[]}]}`)
		case "/api/ps":
			fmt.Fprint(w, `{"models":[{"name":"llama3:8b","model":"llama3:8b","size":6000000000}]}`)
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"llama3:8b","size":5000000000},{"name":"mistral:latest","size":4000000000}]}`)
		case "/api/v1/models/unload", "/api/generate":
			unloaded = append(unloaded, r.URL.Path+" "+string(b))
			fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := newTestApp(t,
		Endpoint{ID: "lm", Name: "LM", BaseURL: srv.URL + "/v1", Kind: "lmstudio"},
		Endpoint{ID: "ol", Name: "OL", BaseURL: srv.URL + "/v1", Kind: "ollama"})
	// both endpoints share a URL here, so use two servers' worth via different roots
	a.settings.Endpoints[1].BaseURL = strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
	old := sysMem
	sysMem = func() (int64, int64, string, error) { return 128 << 30, 40 << 30, "normal", nil }
	defer func() { sysMem = old }()

	ms := a.Memory()
	if ms.TotalBytes != 128<<30 || ms.UsedBytes != 88<<30 || len(ms.Models) != 2 {
		t.Fatalf("memory %+v", ms)
	}
	if ms.Models[0].Name != "Qwen4 35B" || ms.Models[1].Name != "llama3:8b" {
		t.Fatalf("models %+v", ms.Models)
	}
	// Already loaded: fits. Too big: doesn't, and lists what can be unloaded.
	if fc := a.CheckFit("lm", "qwen4-35b"); !fc.Fits || !fc.Loaded {
		t.Fatalf("loaded %+v", fc)
	}
	fc := a.CheckFit("lm", "big-one")
	if fc.Fits || fc.Loaded || len(fc.Others) != 2 || !strings.Contains(fc.Message, "needs about") {
		t.Fatalf("big %+v", fc)
	}
	if fc := a.CheckFit("ol", "mistral"); !fc.Fits {
		t.Fatalf("small %+v", fc)
	}
	if err := a.UnloadModel("lmstudio", "lm", "qwen4-35b"); err != nil {
		t.Fatal(err)
	}
	if err := a.UnloadModel("ollama", "ol", "llama3:8b"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(unloaded) != 2 || !strings.Contains(unloaded[0], `"instance_id":"qwen4-35b"`) || !strings.Contains(unloaded[1], `"keep_alive":0`) {
		t.Fatalf("unloads %v", unloaded)
	}
}

// ---------- folder index ----------

func TestFolderIndex(t *testing.T) {
	a := newTestApp(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "auth.go"), []byte("package auth\n\n// ValidateToken checks the JWT signature.\nfunc ValidateToken(tok string) error { return nil }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Billing\nInvoices are generated monthly by the billing worker.\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "logo.png"), []byte{0x89, 'P', 'N', 'G'}, 0o644)
	os.WriteFile(filepath.Join(dir, "blob.dat"), []byte{1, 0, 2, 0}, 0o644)
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", "x", "index.js"), []byte("ValidateToken"), 0o644)
	var long strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&long, "line %d about payments and retries\n", i)
	}
	os.WriteFile(filepath.Join(dir, "long.txt"), []byte(long.String()), 0o644)

	p, err := a.SaveProject(Project{Name: "Code", Folders: []string{dir, dir, " "}})
	if err != nil || len(p.Folders) != 1 {
		t.Fatalf("%v %v", p.Folders, err)
	}
	st, err := a.IndexProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 3 || st.Chunks < 5 || st.Skipped != 1 {
		t.Fatalf("status %+v", st)
	}
	src, _ := a.SearchProject(p.ID, "how is the token validated?", nil, 3)
	if len(src) == 0 || src[0].Name != "auth.go" || src[0].StartLine != 1 {
		t.Fatalf("search %+v", src)
	}
	src, _ = a.SearchProject(p.ID, "monthly invoices", nil, 3)
	if len(src) == 0 || src[0].Name != "README.md" {
		t.Fatalf("search2 %+v", src)
	}
	// Embeddings: fake 3-d vectors where README is closest to the query.
	pending, _ := a.IndexPending(p.ID, "test-model", 0)
	if len(pending) != st.Chunks {
		t.Fatalf("pending %d", len(pending))
	}
	var vecs []ChunkVector
	for _, c := range pending {
		v := []float32{0, 0, 1}
		if strings.Contains(c.Text, "Invoices") {
			v = []float32{1, 0, 0}
		}
		vecs = append(vecs, ChunkVector{ID: c.ID, Vector: v})
	}
	st, err = a.IndexStoreVectors(p.ID, "test-model", vecs)
	if err != nil || st.Embedded != st.Chunks {
		t.Fatalf("%+v %v", st, err)
	}
	src, _ = a.SearchProject(p.ID, "zzz unrelated words", []float32{0.9, 0.1, 0}, 1)
	if len(src) != 1 || src[0].Name != "README.md" {
		t.Fatalf("vector search %+v", src)
	}
	// Survives a restart (new manager reads from disk).
	a.index = NewIndexManager(a.store)
	if st := a.IndexStatus(p.ID); st.Embedded != st.Chunks || st.Chunks == 0 {
		t.Fatalf("reload %+v", st)
	}
	// Changes: edit one file, delete another.
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Shipping\nParcels leave on Fridays.\n"), 0o644)
	os.Remove(filepath.Join(dir, "long.txt"))
	st, _ = a.IndexProject(p.ID)
	if st.Files != 2 || st.Embedded != 1 {
		t.Fatalf("after change %+v", st)
	}
	if src, _ := a.SearchProject(p.ID, "parcels fridays", nil, 1); len(src) == 0 || src[0].Name != "README.md" {
		t.Fatalf("after change search %+v", src)
	}
	// A different embedding model starts over.
	if pend, _ := a.IndexPending(p.ID, "other-model", 0); len(pend) != st.Chunks {
		t.Fatalf("model switch pending %d", len(pend))
	}
	// Deleting the project removes its index.
	if err := a.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.store.Dir(), "index", p.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("index file left behind")
	}
}

func TestChunkText(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&b, "this is line number %03d of the file\n", i)
	}
	chunks := chunkText(b.String())
	if len(chunks) < 3 {
		t.Fatalf("%d chunks", len(chunks))
	}
	for i, c := range chunks {
		if len(c.text) > chunkChars+100 || c.start < 1 || c.end < c.start {
			t.Fatalf("chunk %d: %d chars %d-%d", i, len(c.text), c.start, c.end)
		}
		if i > 0 && c.start >= chunks[i-1].end+1 {
			t.Fatalf("no overlap between %d and %d", i-1, i)
		}
	}
	if chunks[len(chunks)-1].end != 201 && chunks[len(chunks)-1].end != 200 {
		t.Fatalf("last chunk ends at %d", chunks[len(chunks)-1].end)
	}
	if tk := tokenize("ValidateToken HTTPServer user_id"); strings.Join(tk, ",") != "validate,token,httpserver,user,id" {
		t.Fatalf("tokens %v", tk)
	}
}

func TestIndexEncrypted(t *testing.T) {
	a := newTestApp(t)
	if err := a.store.SetEncryption(true); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("confidential plans for the launch"), 0o644)
	p, _ := a.SaveProject(Project{Name: "P", Folders: []string{dir}})
	if _, err := a.IndexProject(p.ID); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(a.store.Dir(), "index", p.ID+".json"))
	if strings.Contains(string(raw), "confidential") || !isEncrypted(raw) {
		t.Fatal("index stored in plain text while encryption is on")
	}
	if err := a.store.SetEncryption(false); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(a.store.Dir(), "index", p.ID+".json"))
	if !strings.Contains(string(raw), "confidential") {
		t.Fatal("index not decrypted")
	}
}

// ---------- downloads, embedder and library ----------

func fakeHF(t *testing.T, files map[string]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/models/") && strings.HasSuffix(r.URL.Path, "/tree/main") {
			fmt.Fprint(w, `[{"type":"file","path":"README.md","size":10},
				{"type":"file","path":"m-Q4_K_M.gguf","size":134,"lfs":{"size":12}},
				{"type":"file","path":"big/m-Q8_0-00001-of-00002.gguf","size":134,"lfs":{"size":20}},
				{"type":"file","path":"big/m-Q8_0-00002-of-00002.gguf","size":134,"lfs":{"size":21}},
				{"type":"directory","path":"big"}]`)
			return
		}
		if r.URL.Path == "/api/models" {
			if r.URL.Query().Get("filter") != "gguf" {
				http.Error(w, "missing filter", 400)
				return
			}
			fmt.Fprint(w, `[{"id":"org/model-GGUF","downloads":1234,"likes":5,"lastModified":"2026-11-01T00:00:00Z"}]`)
			return
		}
		for name, body := range files {
			if strings.HasSuffix(r.URL.Path, "/resolve/main/"+name) {
				http.ServeContent(w, r, name, time.Time{}, strings.NewReader(body))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadResume(t *testing.T) {
	body := strings.Repeat("0123456789", 1000)
	srv := fakeHF(t, map[string]string{"f.bin": body})
	dest := filepath.Join(t.TempDir(), "sub", "f.bin")
	os.MkdirAll(filepath.Dir(dest), 0o755)
	os.WriteFile(dest+".part", []byte(body[:3000]), 0o644)
	var last int64
	if err := downloadFile(context.Background(), srv.URL+"/x/resolve/main/f.bin", dest, func(d, tot int64) { last = d }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != body || last != int64(len(body)) {
		t.Fatalf("got %d bytes, last progress %d", len(got), last)
	}
	if err := downloadFile(context.Background(), srv.URL+"/x/resolve/main/missing", dest+"2", nil); err == nil {
		t.Fatal("expected 404 error")
	}
}

func TestEmbedderDownloadAndServe(t *testing.T) {
	files := map[string]string{}
	for _, f := range embedFiles {
		files[f] = "content of " + f
	}
	srv := fakeHF(t, files)
	old := hfBase
	hfBase = srv.URL
	defer func() { hfBase = old }()
	a := newTestApp(t)
	if a.EmbedderStatus().Ready {
		t.Fatal("ready before download")
	}
	a.DownloadEmbedder()
	waitFor(t, func() bool { s := a.EmbedderStatus(); return !s.Downloading && (s.Ready || s.Error != "") })
	if st := a.EmbedderStatus(); !st.Ready {
		t.Fatalf("%+v", st)
	}
	h := modelFiles{a}
	for path, want := range map[string]int{
		"/local-models/" + embedModelID + "/onnx/model_quantized.onnx": 200,
		"/local-models/../settings.json":                               404,
		"/local-models/" + embedModelID:                                404,
		"/other":                                                       404,
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != want {
			t.Errorf("%s: %d", path, rr.Code)
		}
	}
}

func TestLibrary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := fakeHF(t, map[string]string{"m-Q4_K_M.gguf": "twelve bytes", "big/m-Q8_0-00001-of-00002.gguf": "part one of twenty", "big/m-Q8_0-00002-of-00002.gguf": "part two of twentyone"})
	old := hfBase
	hfBase = srv.URL
	defer func() { hfBase = old }()

	ds4 := filepath.Join(home, "ds4")
	os.MkdirAll(filepath.Join(ds4, "gguf"), 0o755)
	os.WriteFile(filepath.Join(ds4, "gguf", "DeepSeek-V4-Flash-Q2.gguf"), []byte("model-bytes"), 0o644)
	os.Symlink(filepath.Join(ds4, "gguf", "DeepSeek-V4-Flash-Q2.gguf"), filepath.Join(ds4, "ds4flash.gguf"))
	lm := filepath.Join(home, ".lmstudio", "models", "qwen", "Qwen4-GGUF")
	os.MkdirAll(lm, 0o755)
	os.WriteFile(filepath.Join(lm, "q.gguf"), []byte("1234567"), 0o644)

	a := newTestApp(t, Endpoint{ID: "ds4", Name: "ds4", Managed: true}, Endpoint{ID: "lm", Name: "LM", BaseURL: "http://127.0.0.1:1/v1", Kind: "lmstudio"})
	a.settings.Server.Ds4Dir = "~/ds4"
	info := a.Library()
	if len(info.Models) != 2 {
		t.Fatalf("models %+v", info.Models)
	}
	if m := info.Models[0]; m.Source != "ds4" || !m.Active || m.Bytes != 11 {
		t.Fatalf("ds4 %+v", m)
	}
	if m := info.Models[1]; m.Name != "qwen/Qwen4-GGUF" || m.Bytes != 7 || m.Format != "gguf" {
		t.Fatalf("lm %+v", m)
	}
	// Search and files (split files grouped).
	repos, err := a.SearchHF("qwen")
	if err != nil || len(repos) != 1 || repos[0].ID != "org/model-GGUF" {
		t.Fatalf("%v %v", repos, err)
	}
	hf, err := a.HFFiles("org/model-GGUF")
	if err != nil || len(hf) != 2 || hf[0].Quant != "Q4_K_M" || hf[1].Name != "big/m-Q8_0.gguf" || len(hf[1].Files) != 2 || hf[1].Bytes != 41 {
		t.Fatalf("%+v %v", hf, err)
	}
	if _, err := a.HFFiles("../etc"); err == nil {
		t.Fatal("bad repo accepted")
	}
	id, err := a.DownloadHF("org/model-GGUF", hf[1])
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, j := range a.DownloadJobs() {
			if j.ID == id && j.Status != "downloading" {
				return true
			}
		}
		return false
	})
	for _, j := range a.DownloadJobs() {
		if j.ID == id && (j.Status != "done" || j.Done != 41) {
			t.Fatalf("job %+v", j)
		}
	}
	b, _ := os.ReadFile(filepath.Join(home, ".lmstudio", "models", "org", "model-GGUF", "big", "m-Q8_0-00002-of-00002.gguf"))
	if string(b) != "part two of twentyone" {
		t.Fatalf("file %q", b)
	}
	if _, err := a.DownloadHF("org/model-GGUF", HFFile{Name: "x", Files: []string{"../../evil.gguf"}}); err == nil {
		t.Fatal("path escape accepted")
	}
	// Delete goes to the Trash, and only inside the model folders.
	if err := a.DeleteModel(InstalledModel{Source: "lmstudio", Path: filepath.Join(home, "Documents")}); err == nil {
		t.Fatal("deleted outside the models folder")
	}
	if err := a.DeleteModel(info.Models[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "Qwen4-GGUF", "q.gguf")); err != nil {
		t.Fatal("not in Trash")
	}
	if err := a.DeleteModel(info.Models[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "DeepSeek-V4-Flash-Q2.gguf")); err != nil {
		t.Fatal("ds4 model not in Trash")
	}
}

// ---------- voice ----------

func TestVoiceHelpers(t *testing.T) {
	v := parseVoices("Albert              en_US    # Hello! My name is Albert.\nAmélie              fr_CA    # Bonjour !\nbad line\n")
	if strings.Join(v, "|") != "Albert (en_US)|Amélie (fr_CA)" {
		t.Fatalf("%v", v)
	}
	if got := cleanTranscript(" [BLANK_AUDIO]  Hello   there \n world "); got != "Hello there world" {
		t.Fatalf("%q", got)
	}
	if got := speakable("**Bold** and [a link](http://x).\n```go\ncode\n```\nDone"); got != "Bold and a link. (code omitted) Done" {
		t.Fatalf("%q", got)
	}
}

func TestTranscribe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	bin := t.TempDir()
	// Fake whisper-cli: writes the text file named by -of.
	script := `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in -of) OUT="$2"; shift;; -l) LANG_ARG="$2"; shift;; esac; shift; done
printf ' [BLANK_AUDIO] hello from %s \n' "$LANG_ARG" > "$OUT.txt"
`
	os.WriteFile(filepath.Join(bin, "whisper-cli"), []byte(script), 0o755)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	a := newTestApp(t)
	if _, err := a.Transcribe("AAAA"); err == nil {
		t.Fatal("transcribed without a model")
	}
	os.MkdirAll(filepath.Dir(a.whisperModelPath("base")), 0o755)
	os.WriteFile(a.whisperModelPath("base"), make([]byte, 2<<20), 0o644)
	wav := base64.StdEncoding.EncodeToString(make([]byte, 4000))
	got, err := a.Transcribe(wav)
	if err != nil || got != "hello from auto" {
		t.Fatalf("%q %v", got, err)
	}
}

// ---------- sandboxed runner ----------

func TestSandboxProfile(t *testing.T) {
	p := sandboxProfile("/Users/r/Library/x/run-1", "/Users/r", []string{"/Users/r/sdk/go"})
	for _, want := range []string{"(deny network*)", "(deny file-write*)", `(allow file-write* (subpath "/Users/r/Library/x/run-1")`,
		`(deny file-read* (subpath "/Users/r"))`, `(allow file-read* (subpath "/Users/r/Library/x/run-1"))`, `(allow file-read* (subpath "/Users/r/sdk/go"))`} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %s in\n%s", want, p)
		}
	}
	// The scratch allow must come after the home deny (later rules win).
	if strings.Index(p, `(deny file-read* (subpath "/Users/r"))`) > strings.Index(p, `(allow file-read* (subpath "/Users/r/Library/x/run-1"))`) {
		t.Fatal("rule order")
	}
}

func TestRunCodeWithFakeSandbox(t *testing.T) {
	if findPython() == "" {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "sandbox-exec")
	// Drops "-p PROFILE" and runs the rest, recording the profile.
	os.WriteFile(fake, []byte("#!/bin/sh\nshift\nprintf '%s' \"$1\" > \""+dir+"/profile.sb\"\nshift\nexec \"$@\"\n"), 0o755)
	old := sandboxExec
	sandboxExec = fake
	defer func() { sandboxExec = old }()
	root := filepath.Join(dir, "sandbox")
	res, err := runSandboxed(root, "python", "import os\nprint('hi', 6*7)\nopen('out.txt','w').write('x')\nprint(os.environ['HOME'] == os.getcwd())\n")
	if err != nil || res.ExitCode != 0 || res.Stdout != "hi 42\nTrue\n" || len(res.Files) != 1 || res.Files[0] != "out.txt" {
		t.Fatalf("%+v %v", res, err)
	}
	prof, _ := os.ReadFile(filepath.Join(dir, "profile.sb"))
	if !strings.Contains(string(prof), "(deny network*)") {
		t.Fatal("profile not passed")
	}
	res, _ = runSandboxed(root, "python", "import sys\nprint('bad', file=sys.stderr)\nsys.exit(3)")
	if res.ExitCode != 3 || res.Stderr != "bad\n" {
		t.Fatalf("%+v", res)
	}
	if findGo() != "" {
		res, err = runSandboxed(root, "go", "package main\nimport \"fmt\"\nfunc main(){ fmt.Println(\"go says\", 2+2) }\n")
		if err != nil || res.Stdout != "go says 4\n" {
			t.Fatalf("go: %+v %v", res, err)
		}
	}
	if _, err := runSandboxed(root, "ruby", "puts 1"); err == nil {
		t.Fatal("ruby accepted")
	}
	sandboxExec = filepath.Join(dir, "missing")
	if _, err := runSandboxed(root, "python", "print(1)"); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("ran without a sandbox: %v", err)
	}
	for i := 0; i < 12; i++ {
		os.MkdirAll(filepath.Join(root, fmt.Sprintf("run-old%02d", i)), 0o700)
	}
	pruneRuns(root, 10)
	if m, _ := filepath.Glob(filepath.Join(root, "run-*")); len(m) != 10 {
		t.Fatalf("%d run folders kept", len(m))
	}
}

// ---------- model testing ----------

func TestModelTesting(t *testing.T) {
	up := newRecUpstream(t)
	a := newTestApp(t, Endpoint{ID: "a", Name: "A", BaseURL: up.URL + "/v1", Kind: "openai"}, Endpoint{ID: "b", Name: "B", BaseURL: up.URL + "/v1", Kind: "ollama"})
	var mu sync.Mutex
	var events []TestRun
	a.ctx = nil
	emitter := func(name string, data any) {
		if r, ok := data.(TestRun); ok {
			mu.Lock()
			events = append(events, r)
			mu.Unlock()
		}
	}
	_ = emitter
	suite := a.GetSettings().TestSuites[0]
	id, err := a.RunTests(suite.ID, []TestTarget{{EndpointID: "a", Model: "m1", Label: "A"}, {EndpointID: "b", Model: "m2", Label: "B"}}, false, "off")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { r, err := a.GetTestRun(id); return err == nil && r.Status == "done" })
	r, _ := a.GetTestRun(id)
	if len(r.Results) != 2*len(suite.Prompts) {
		t.Fatalf("%d results", len(r.Results))
	}
	for _, res := range r.Results {
		if res.Answer != "hello from the model" || res.Error != "" {
			t.Fatalf("%+v", res)
		}
	}
	if up.last()["reasoning_effort"] != "none" {
		t.Fatal("thinking off not sent")
	}
	r, err = a.RateTestResult(id, 1, 2, 1)
	if err != nil || r.Results[len(suite.Prompts)+2].Rating != 1 {
		t.Fatalf("rating %v", err)
	}
	list, _ := a.ListTestRuns()
	if len(list) != 1 || list[0].Models != 2 {
		t.Fatalf("%+v", list)
	}
	if _, err := a.GetTestRun("../x"); err == nil {
		t.Fatal("bad id accepted")
	}
	if err := a.DeleteTestRun(id); err != nil {
		t.Fatal(err)
	}
	if list, _ := a.ListTestRuns(); len(list) != 0 {
		t.Fatal("not deleted")
	}
	// A bad endpoint records errors instead of hanging.
	id, _ = a.RunTests(suite.ID, []TestTarget{{EndpointID: "nope", Label: "X"}}, false, "")
	waitFor(t, func() bool { r, err := a.GetTestRun(id); return err == nil && r.Status == "done" })
	if r, _ := a.GetTestRun(id); r.Results[0].Error == "" {
		t.Fatal("expected error")
	}
}

// ---------- schedules ----------

func TestDailyDue(t *testing.T) {
	loc := time.Local
	sc := Schedule{Kind: "daily", Time: "08:00"}
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, loc) // Friday
	at, due := dailyDue(sc, now, 0)
	if !due || at.Hour() != 8 || at.Day() != 18 {
		t.Fatalf("%v %v", at, due)
	}
	if _, due := dailyDue(sc, now, at.UnixMilli()+1); due {
		t.Fatal("ran twice")
	}
	if _, due := dailyDue(sc, time.Date(2026, 12, 18, 7, 0, 0, 0, loc), 0); due {
		t.Fatal("due before 8 (yesterday's run should not be caught up)")
	}
	sc.Days = []int{1, 2, 3, 4} // Mon-Thu
	if _, due := dailyDue(sc, now, 0); due {
		t.Fatal("due on a Friday")
	}
	if n := nextDaily(sc, now); n.Weekday() != time.Monday || n.Hour() != 8 {
		t.Fatalf("next %v", n)
	}
}

func TestSchedules(t *testing.T) {
	up := newRecUpstream(t)
	up.reply = "Here is your summary."
	a := newTestApp(t, Endpoint{ID: "a", Name: "A", BaseURL: up.URL + "/v1", Kind: "openai"})
	var mu sync.Mutex
	var notes []string
	a.sched.notify = func(title, body string) { mu.Lock(); notes = append(notes, title+": "+body); mu.Unlock() }
	inbox := t.TempDir()
	os.WriteFile(filepath.Join(inbox, "old.txt"), []byte("already here"), 0o644)
	past := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(inbox, "old.txt"), past, past)
	_, err := a.updateSettings(func(st *Settings) {
		st.Schedules = []Schedule{
			{ID: "s1", Name: "Hourly digest", Enabled: true, Prompt: "Summarize my day", EndpointID: "a", Kind: "interval", IntervalMinutes: 60, Notify: true},
			{ID: "s2", Name: "Inbox", Enabled: true, Prompt: "Summarize this file", EndpointID: "a", Kind: "folder", Folder: inbox},
			{ID: "s3", Name: "Off", Enabled: false, Prompt: "x", Kind: "interval"},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	a.checkSchedules()
	waitFor(t, func() bool { a.sched.mu.Lock(); defer a.sched.mu.Unlock(); return len(a.sched.running) == 0 })
	list, _ := a.store.ListConversations("", "")
	if len(list) != 1 || !strings.HasPrefix(list[0].Title, "Hourly digest") {
		t.Fatalf("after first check %+v", list)
	}
	mu.Lock()
	if len(notes) != 1 || notes[0] != "Hourly digest: Here is your summary." {
		t.Fatalf("notes %v", notes)
	}
	mu.Unlock()
	// The folder baseline ignores old.txt; a new file triggers a run.
	os.WriteFile(filepath.Join(inbox, "new.txt"), []byte("quarterly numbers went up"), 0o644)
	os.Chtimes(filepath.Join(inbox, "new.txt"), past, past)
	a.checkSchedules()
	waitFor(t, func() bool { a.sched.mu.Lock(); defer a.sched.mu.Unlock(); return len(a.sched.running) == 0 })
	list, _ = a.store.ListConversations("", "")
	if len(list) != 2 || list[0].Title != "Inbox · new.txt" {
		t.Fatalf("after file %+v", list)
	}
	b, _ := json.Marshal(up.last())
	if !strings.Contains(string(b), "quarterly numbers went up") {
		t.Fatalf("file not sent: %s", b)
	}
	// Interval not due again yet; state survives a restart.
	a.sched = scheduler{notify: a.sched.notify}
	a.checkSchedules()
	time.Sleep(100 * time.Millisecond)
	if list, _ := a.store.ListConversations("", ""); len(list) != 2 {
		t.Fatalf("ran again: %d", len(list))
	}
	info := a.ScheduleInfo()
	if len(info) != 3 || info[0].LastStatus != "ok" || info[0].NextRun == 0 {
		t.Fatalf("%+v", info)
	}
	if err := a.RunScheduleNow("s1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { l, _ := a.store.ListConversations("", ""); return len(l) == 3 })
}

// ---------- phone ----------

func TestPhone(t *testing.T) {
	up := newRecUpstream(t)
	up.reply = "phone answer"
	a := newTestApp(t, Endpoint{ID: "a", Name: "A", BaseURL: up.URL + "/v1", Kind: "openai"})
	old, oldName := tailscaleAddrs, tailscaleName
	tailscaleAddrs = func() []string { return []string{"127.0.0.1"} }
	tailscaleName = func() string { return "my-mac.tail1234.ts.net" }
	defer func() { tailscaleAddrs, tailscaleName = old, oldName }()

	a.updateSettings(func(st *Settings) { st.Phone.Enabled, st.Phone.Port = true, 18688 })
	a.applyPhone(PhoneConfig{Enabled: true, Port: 18688})
	defer a.applyPhone(PhoneConfig{})
	ps := a.PhoneStatus()
	if !ps.Running || ps.URL != "http://127.0.0.1:18688" || ps.NameURL != "http://my-mac.tail1234.ts.net:18688" {
		t.Fatalf("%+v", ps)
	}
	base := ps.URL
	client := &http.Client{}
	do := func(method, path, body, cookie string, hdr map[string]string) (*http.Response, string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if method == "POST" {
			req.Header.Set("X-Owlbright", "1")
		}
		for k, v := range hdr {
			if k == "Host" {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "owlbright_device", Value: cookie})
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	if r, body := do("GET", "/", "", "", nil); r.StatusCode != 200 || !strings.Contains(body, "Pair this phone") {
		t.Fatalf("page %d", r.StatusCode)
	}
	if r, _ := do("GET", "/api/state", "", "", nil); r.StatusCode != 401 {
		t.Fatalf("unpaired state %d", r.StatusCode)
	}
	// Wrong host (DNS rebinding) and missing header are refused.
	if r, _ := do("GET", "/", "", "", map[string]string{"Host": "evil.example:18688"}); r.StatusCode != 403 {
		t.Fatalf("host check %d", r.StatusCode)
	}
	req, _ := http.NewRequest("POST", base+"/api/pair", strings.NewReader(`{}`))
	if r, _ := client.Do(req); r.StatusCode != 403 {
		t.Fatalf("header check %d", r.StatusCode)
	}
	// No code yet, then a wrong code, then the right one.
	if r, _ := do("POST", "/api/pair", `{"code":"000000"}`, "", nil); r.StatusCode != 403 {
		t.Fatal("paired without a code")
	}
	code := a.StartPairing().PairCode
	if len(code) != 6 {
		t.Fatalf("code %q", code)
	}
	wrong := "111111"
	if code == wrong {
		wrong = "222222"
	}
	if r, _ := do("POST", "/api/pair", `{"code":"`+wrong+`"}`, "", nil); r.StatusCode != 403 {
		t.Fatal("wrong code accepted")
	}
	r, _ := do("POST", "/api/pair", `{"code":"`+code+`","name":"Sam's iPhone"}`, "", nil)
	if r.StatusCode != 200 {
		t.Fatalf("pair %d", r.StatusCode)
	}
	var token string
	for _, c := range r.Cookies() {
		if c.Name == "owlbright_device" {
			token = c.Value
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Fatal("cookie flags")
			}
		}
	}
	if token == "" {
		t.Fatal("no cookie")
	}
	devs := a.GetSettings().Phone.Devices
	if len(devs) != 1 || devs[0].Name != "Sam's iPhone" || devs[0].TokenHash == token || devs[0].TokenHash != hashToken(token) {
		t.Fatalf("devices %+v", devs)
	}
	// The code is single-use.
	if r, _ := do("POST", "/api/pair", `{"code":"`+code+`"}`, "", nil); r.StatusCode != 403 {
		t.Fatal("code reused")
	}
	// A settings save from the Mac can't drop the paired phone.
	stale := a.GetSettings()
	stale.Phone.Devices = nil
	if saved, _ := a.SaveSettings(stale); len(saved.Phone.Devices) != 1 {
		t.Fatal("settings save dropped the phone")
	}
	if r, body := do("GET", "/api/state", "", token, nil); r.StatusCode != 200 || !strings.Contains(body, `"device":"Sam's iPhone"`) {
		t.Fatalf("state %d %s", r.StatusCode, body)
	}
	// Send streams and saves the chat.
	req, _ = http.NewRequest("POST", base+"/api/send", strings.NewReader(`{"text":"hello from my phone"}`))
	req.Header.Set("X-Owlbright", "1")
	req.AddCookie(&http.Cookie{Name: "owlbright_device", Value: token})
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var chatID, text string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]any
		json.Unmarshal([]byte(line[6:]), &ev)
		switch ev["type"] {
		case "chat":
			chatID, _ = ev["id"].(string)
		case "delta":
			text += ev["text"].(string)
		case "done":
			if ev["error"] != nil {
				t.Fatalf("done error %v", ev["error"])
			}
		}
	}
	resp.Body.Close()
	if chatID == "" || text != "phone answer" {
		t.Fatalf("chat %q text %q", chatID, text)
	}
	// The model names the chat in the background.
	waitFor(t, func() bool { c, err := a.store.GetConversation(chatID); return err == nil && c.TitleSet && c.Title == "phone answer" })
	_, body := do("GET", "/api/chat?id="+chatID, "", token, nil)
	if !strings.Contains(body, "hello from my phone") || !strings.Contains(body, "phone answer") {
		t.Fatalf("chat %s", body)
	}
	_, body = do("GET", "/api/chats", "", token, nil)
	if !strings.Contains(body, chatID) {
		t.Fatalf("list %s", body)
	}
	// Removing the device signs it out.
	a.RemoveDevice(devs[0].ID)
	if r, _ := do("GET", "/api/state", "", token, nil); r.StatusCode != 401 {
		t.Fatal("removed device still works")
	}
	// Five wrong tries cancel the code.
	code = a.StartPairing().PairCode
	for i := 0; i < 5; i++ {
		do("POST", "/api/pair", `{"code":"x"}`, "", nil)
	}
	if r, _ := do("POST", "/api/pair", `{"code":"`+code+`"}`, "", nil); r.StatusCode != 403 {
		t.Fatal("code still valid after 5 wrong tries")
	}
	// Turning it off stops the server.
	a.applyPhone(PhoneConfig{})
	if a.PhoneStatus().Running {
		t.Fatal("still running")
	}
	// No Tailscale: clear error.
	tailscaleAddrs = func() []string { return nil }
	a.applyPhone(PhoneConfig{Enabled: true, Port: 18688})
	if st := a.PhoneStatus(); st.Running || !strings.Contains(st.Error, "Tailscale") {
		t.Fatalf("%+v", st)
	}
}

func TestNativeRecording(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "whisper-cli"), []byte("#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -of) OUT=\"$2\"; shift;; esac; shift; done\necho 'spoken words' > \"$OUT.txt\"\n"), 0o755)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	// Fake recorder: says "recording", then writes audio when stdin closes.
	rec := filepath.Join(bin, "rec")
	os.WriteFile(rec, []byte("#!/bin/sh\necho recording\ncat > /dev/null\nhead -c 5000 /dev/zero > \"$1\"\n"), 0o755)
	denied := filepath.Join(bin, "denied")
	os.WriteFile(denied, []byte("#!/bin/sh\necho 'microphone access denied' >&2\nexit 2\n"), 0o755)
	old := recorderBin
	defer func() { recorderBin = old }()
	a := newTestApp(t)
	os.MkdirAll(filepath.Dir(a.whisperModelPath("base")), 0o755)
	os.WriteFile(a.whisperModelPath("base"), make([]byte, 2<<20), 0o644)

	recorderBin = func(string) (string, error) { return rec, nil }
	if err := a.StartRecording(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	text, err := a.StopRecording()
	if err != nil || text != "spoken words" {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := a.StopRecording(); err == nil {
		t.Fatal("stopped twice")
	}
	recorderBin = func(string) (string, error) { return denied, nil }
	if err := a.StartRecording(); err == nil || !strings.Contains(err.Error(), "Privacy & Security") {
		t.Fatalf("got %v", err)
	}
	recorderBin = func(string) (string, error) { return rec, nil }
	_ = a.StartRecording()
	a.CancelRecording()
	if a.rec.cmd != nil {
		t.Fatal("not cancelled")
	}
}
