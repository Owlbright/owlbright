package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is the object the frontend calls (window.go.main.App.*).
type App struct {
	ctx context.Context
	// coding holds the running coding agents (coding.go).
	coding codingManager
	store  *Store
	// sysLang caches the macOS language (language.go).
	sysLang string
	chat    *ChatService
	server  *ServerManager
	mcp     *MCPManager
	api     *APIServer

	runtimes *RuntimeStarter
	index    *IndexManager
	emb      embedder
	lib      library
	voice    voiceState
	rec      nativeRec
	tests    tester
	sched    scheduler
	phone    phoneServer
	pilot    pilotManager
	live     liveManager
	stopBg   context.CancelFunc

	mu              sync.Mutex
	settingsMu      sync.Mutex         // serializes read-modify-write of settings
	pilotHistMu     sync.Mutex         // serializes Pilot history writes
	pilotEvalCancel context.CancelFunc // stops the running Pilot test set
	settings        Settings
	bootErr         string
}

func NewApp() *App { return &App{runtimes: NewRuntimeStarter()} }

func (a *App) emit(name string, data any) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, name, data)
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	// Apps opened from Finder get a bare PATH; use the login shell's so that
	// MCP servers launched with npx, uvx, node or docker are found.
	_ = os.Setenv("PATH", LoginShellPath())

	store, err := NewStore("", MacKeychain{Service: keychainService, Account: "storage-key"})
	if err != nil {
		a.bootErr = err.Error()
		runtime.LogErrorf(ctx, "store: %v", err)
		return
	}
	store.Secrets = MacSecrets{Service: keychainService}
	a.store = store
	// Chats are encrypted by default. If the Keychain can't be used, carry on
	// unencrypted and try again next launch.
	if err := store.EnableByDefault(); err != nil {
		runtime.LogErrorf(ctx, "default encryption: %v", err)
	}
	st, err := store.LoadSettings()
	if err != nil {
		a.bootErr = err.Error()
		runtime.LogErrorf(ctx, "settings: %v", err)
		st = normalizeSettings(DefaultSettings())
	}
	a.settings = st
	a.chat = NewChatService(a.emit)
	a.server = NewServerManager(a.emit, filepath.Join(store.Dir(), "ds4-server.log"), st.Server)
	a.server.OnFound = a.rememberDs4Dir
	a.server.OnState = a.rememberServerOn
	a.index = NewIndexManager(store)
	bg, stop := context.WithCancel(context.Background())
	a.stopBg = stop
	go a.schedulerLoop(bg)
	go a.applyPhone(st.Phone)
	a.mcp = NewMCPManager(a.emit, filepath.Join(store.Dir(), "mcp-logs"))
	a.api = NewAPIServer(apiBridge{a})
	if st.Server.AutoStart {
		go func() { _ = a.server.Start() }()
	} else {
		go a.server.Refresh()
	}
	go a.mcp.Sync(st.MCPServers)
	go a.checkModels()
	go a.autoUpdateCheck(bg)
	if st.Pilot.Enabled {
		go a.applyPilot(st.Pilot)
	}
	go func() {
		_ = a.api.Apply(st.API)
		a.emit("api:status", a.api.Status())
	}()
}

func (a *App) shutdown(ctx context.Context) {
	if a.stopBg != nil {
		a.stopBg()
	}
	a.applyPhone(PhoneConfig{})
	a.StopSpeaking()
	a.closeKokoro()
	a.CancelRecording()
	a.closePilot()
	a.closeCoding()
	stopWarmCLI()
	var wg sync.WaitGroup
	if a.mcp != nil {
		wg.Add(1)
		go func() { defer wg.Done(); a.mcp.CloseAll() }()
	}
	if a.api != nil {
		a.api.Close()
	}
	if a.server != nil {
		_ = a.server.Stop()
	}
	wg.Wait()
}

// ---- settings ----

func (a *App) GetSettings() Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
}

func (a *App) SaveSettings(st Settings) (Settings, error) {
	a.settingsMu.Lock()
	// Paired phones are only added by pairing and removed with RemoveDevice,
	// so a settings window opened before pairing can't drop them.
	st.Phone.Devices = a.GetSettings().Phone.Devices
	oldLang := a.GetSettings().Language
	saved, err := a.store.SaveSettings(st)
	if err != nil {
		a.settingsMu.Unlock()
		return Settings{}, err
	}
	a.mu.Lock()
	a.settings = saved
	a.mu.Unlock()
	a.settingsMu.Unlock()
	a.server.SetConfig(saved.Server)
	go a.applyPhone(saved.Phone)
	go a.mcp.Sync(saved.MCPServers)
	if saved.Language != oldLang {
		a.pilotRelaunch()
	}
	go a.applyPilot(saved.Pilot)
	go a.applyLogin(saved.OpenAtLogin)
	go func() {
		_ = a.api.Apply(saved.API)
		a.emit("api:status", a.api.Status())
	}()
	return saved, nil
}

// rememberDs4Dir saves a ds4 folder that was found automatically.
// rememberServerOn keeps whether ds4 was left on or off, so the next launch
// starts it only if it was on. Quitting the app doesn't count as off.
func (a *App) rememberServerOn(on bool) {
	if a.store == nil || a.GetSettings().Server.AutoStart == on {
		return
	}
	_, _ = a.updateSettings(func(st *Settings) { st.Server.AutoStart = on })
}

func (a *App) rememberDs4Dir(dir string) {
	if a.GetSettings().Server.Ds4Dir == dir {
		return
	}
	_, _ = a.updateSettings(func(st *Settings) { st.Server.Ds4Dir = dir })
}

// FindDs4Folder searches for ds4-server and returns its folder as ~/...,
// or an error when it can't be found. It does not save anything.
func (a *App) FindDs4Folder() (string, error) {
	d := FindDs4(a.GetSettings().Server.Ds4Dir)
	if d == "" {
		return "", errors.New("couldn't find ds4-server in your home folder. Build ds4 first (make), or type the folder in yourself")
	}
	return tildePath(d), nil
}

func (a *App) RegenerateAPIToken() (Settings, error) {
	st := a.GetSettings()
	st.API.Token = randomToken()
	return a.SaveSettings(st)
}

func (a *App) APIStatus() APIStatus { return a.api.Status() }

func (a *App) endpoint(id string) (Endpoint, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.settings.Endpoints {
		if e.ID == id {
			return e, nil
		}
	}
	return Endpoint{}, fmt.Errorf("unknown endpoint %q", id)
}

// ---- storage and encryption ----

type StorageStatus struct {
	Encrypted bool   `json:"encrypted"`
	Error     string `json:"error,omitempty"`
	DataDir   string `json:"dataDir"`
}

func (a *App) StorageStatus() StorageStatus {
	if a.store == nil {
		return StorageStatus{Error: a.bootErr}
	}
	errText := a.store.LockError()
	if errText == "" {
		errText = a.bootErr
	}
	return StorageStatus{Encrypted: a.store.Encrypted(), Error: errText, DataDir: a.store.Dir()}
}

func (a *App) SetEncryption(on bool) (StorageStatus, error) {
	if err := a.store.SetEncryption(on); err != nil {
		return a.StorageStatus(), err
	}
	return a.StorageStatus(), nil
}

// ---- conversations ----

func (a *App) ListConversations(query, projectID string) ([]ConversationSummary, error) {
	return a.store.ListConversations(query, projectID)
}

func (a *App) GetConversation(id string) (*Conversation, error) {
	return a.store.GetConversation(id)
}

func (a *App) SaveConversation(c Conversation) error {
	return a.store.SaveConversation(c)
}

func (a *App) DeleteConversation(id string) error {
	return a.store.DeleteConversation(id)
}

// ImportChats asks for a ChatGPT or Claude export and adds its chats.
func (a *App) ImportChats() (string, error) {
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Import a ChatGPT or Claude export",
		Filters: []runtime.FileFilter{{DisplayName: "Chat exports (*.zip, *.json, *.jsonl)", Pattern: "*.zip;*.json;*.jsonl"}},
	})
	if err != nil || path == "" {
		return "", err
	}
	convs, source, err := ParseChatExport(path)
	if err != nil {
		return "", err
	}
	for _, c := range convs {
		if err := a.store.SaveConversation(c); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Imported %d chats from %s.", len(convs), source), nil
}

// SaveTextFile shows a save dialog and writes content. It returns the path,
// or "" if the user cancelled.
func (a *App) SaveTextFile(defaultName, content string) (string, error) {
	ext := strings.TrimPrefix(filepath.Ext(defaultName), ".")
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		DefaultFilename: defaultName,
		Filters:         []runtime.FileFilter{{DisplayName: strings.ToUpper(ext) + " file", Pattern: "*." + ext}},
	})
	if err != nil || path == "" {
		return "", err
	}
	return path, os.WriteFile(path, []byte(content), 0o644)
}

// ---- projects ----

func (a *App) ListProjects() ([]Project, error)       { return a.store.ListProjects() }
func (a *App) SaveProject(p Project) (Project, error) { return a.store.SaveProject(p) }
func (a *App) DeleteProject(id string) error {
	if err := a.store.DeleteProject(id); err != nil {
		return err
	}
	a.index.Drop(id)
	return nil
}

// ---- chat ----

func (a *App) ListModels(endpointID string) ([]string, error) {
	ep, err := a.endpoint(endpointID)
	if err != nil {
		return nil, err
	}
	return a.chat.ListModels(ep)
}

func (a *App) StartChat(req ChatRequest) error {
	ep, err := a.endpoint(req.EndpointID)
	if err != nil {
		return err
	}
	model := req.Model
	if model == "" {
		model = ep.Model
	}
	p := a.resolveParams(ep, model, req.Params)
	a.mu.Lock()
	system := a.settings.SystemPrompt
	opt := chatOptions{Model: model, Temperature: p.Temperature, MaxTokens: p.MaxTokens, Thinking: p.Thinking, Kind: ep.Kind, ContextTokens: ep.ContextTokens}
	if a.settings.ToolsEnabled {
		opt.Tools = toolBridge{a: a, job: &mediaJob{a: a, inputs: a.saveInputImages(req.Messages), ep: ep, model: model}}
	}
	a.mu.Unlock()
	if req.ProjectID != "" {
		if p, err := a.store.GetProject(req.ProjectID); err == nil {
			system = strings.TrimSpace(system + "\n\n" + projectContext(p))
		}
	}
	if len(req.Sources) > 0 {
		system = strings.TrimSpace(system + "\n\n" + sourcesContext(req.Sources))
	}
	opt.System = withLanguage(withToday(system, time.Now()), a.replyLanguage())
	var release func()
	opt.Before = func(ctx context.Context, status func(string)) error {
		r, err := a.prepareEndpoint(ctx, ep, status)
		release = r
		if err == nil {
			chatEnsureContext(ctx, ep, model, status)
		}
		return err
	}
	opt.After = func() {
		if release != nil {
			release()
		}
	}
	return a.chat.Start(ep, opt, req)
}

// prepareEndpoint gets a model server ready: ds4 is started and loaded, LM
// Studio and Ollama are started if allowed. Call release when done.
func (a *App) prepareEndpoint(ctx context.Context, ep Endpoint, status func(string)) (func(), error) {
	if ep.Managed {
		release := a.server.Acquire()
		if err := a.server.EnsureReady(ctx, status); err != nil {
			release()
			return func() {}, err
		}
		return release, nil
	}
	if err := a.runtimes.Ensure(ctx, ep, status); err != nil {
		return func() {}, err
	}
	return func() {}, nil
}

// resolveParams merges, lowest priority first: the global temperature, the
// endpoint's defaults, the model's defaults, then the chat's own settings.
func (a *App) resolveParams(ep Endpoint, model string, chat *Params) Params {
	st := a.GetSettings()
	p := Params{Temperature: st.Temperature}
	merge := func(q Params) {
		if q.Temperature > 0 {
			p.Temperature = q.Temperature
		}
		if q.MaxTokens > 0 {
			p.MaxTokens = q.MaxTokens
		}
		if q.Thinking != "" {
			p.Thinking = q.Thinking
		}
	}
	merge(st.ModelParams[ep.ID])
	if model != "" {
		merge(st.ModelParams[ep.ID+"/"+model])
	}
	if chat != nil {
		merge(*chat)
	}
	return p
}

// GenerateTitle asks the model for a short title for a chat. It doesn't
// start a stopped model server just for this.
func (a *App) GenerateTitle(endpointID, model, question, answer string) (string, error) {
	ep, err := a.endpoint(endpointID)
	if err != nil {
		return "", err
	}
	if ep.Managed {
		if s := a.server.Status().State; s != "ready" && s != "external" {
			return "", errors.New("model not loaded")
		}
	} else if !isCLIModel(ep) && !reachable(ep) {
		return "", errors.New("model server not running")
	}
	if model == "" {
		model = ep.Model
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	release := func() {}
	if ep.Managed {
		release = a.server.Acquire()
	}
	defer release()
	msgs := []oaMessage{
		{Role: "system", Content: "You write short titles for chats. Reply with the title only: 2 to 6 words, no quotes, no period, in the language of the chat."},
		{Role: "user", Content: "Question:\n" + truncate(question, 1500) + "\n\nAnswer:\n" + truncate(answer, 1500) + "\n\nTitle:"},
	}
	out, err := a.chat.completeOnce(ctx, ep, chatOptions{Model: model, Temperature: 0.3, MaxTokens: 400, Thinking: "off", Kind: ep.Kind}, msgs)
	if err != nil {
		return "", err
	}
	return cleanTitle(out), nil
}

func cleanTitle(s string) string {
	s = thinkBlockRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(strings.Split(strings.TrimSpace(s), "\n")[0])
	s = strings.TrimPrefix(s, "Title:")
	s = strings.Trim(strings.TrimSpace(s), "\"'`*#. ")
	return truncate(s, 60)
}

var thinkBlockRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

// autoTitle titles a saved chat (used for chats started from a phone).
func (a *App) autoTitle(convID string) {
	c, err := a.store.GetConversation(convID)
	if err != nil || c.TitleSet {
		return
	}
	msgs := branch(c)
	if len(msgs) < 2 {
		return
	}
	title, err := a.GenerateTitle(c.EndpointID, c.Model, msgs[0].Content, answerText(msgs[1]))
	if err != nil || title == "" {
		return
	}
	c, err = a.store.GetConversation(convID)
	if err != nil || c.TitleSet {
		return
	}
	c.Title, c.TitleSet = title, true
	if a.store.SaveConversation(*c) == nil {
		a.emit("conversations:changed", c.ID)
	}
}

// ---- folders ("chat with your folders") ----

// ChooseFolder shows a folder picker and returns the chosen path as ~/....
func (a *App) ChooseFolder() (string, error) {
	p, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Choose a folder to search"})
	if err != nil || p == "" {
		return "", err
	}
	return tildePath(p), nil
}

func (a *App) IndexProject(projectID string) (IndexStatus, error) {
	p, err := a.store.GetProject(projectID)
	if err != nil {
		return IndexStatus{}, err
	}
	return a.index.Scan(projectID, p.Folders)
}

func (a *App) IndexStatus(projectID string) IndexStatus { return a.index.Status(projectID) }

func (a *App) IndexPending(projectID, model string, max int) ([]ChunkText, error) {
	return a.index.Pending(projectID, model, max)
}

func (a *App) IndexStoreVectors(projectID, model string, vecs []ChunkVector) (IndexStatus, error) {
	return a.index.StoreVectors(projectID, model, vecs)
}

func (a *App) SearchProject(projectID, query string, vector []float32, k int) ([]Source, error) {
	return a.index.Search(projectID, query, vector, k)
}

// OpenSource opens a file from search results in its default app.
func (a *App) OpenSource(path string) error {
	return exec.Command("open", expandHome(path)).Run()
}

func (a *App) StopChat(streamID string) {
	a.chat.Stop(streamID)
}

// ResolveToolCall answers an approval prompt: "allow", "always" or "deny".
func (a *App) ResolveToolCall(streamID, callID, decision string) error {
	if !a.chat.Resolve(streamID, callID, decision) {
		return errors.New("this tool call is no longer waiting")
	}
	return nil
}

// ---- ToolProvider ----

// toolBridge implements ToolProvider. It is a separate type so Wails does not
// expose these methods to the frontend.
type toolBridge struct {
	a   *App
	job *mediaJob // nil when image and video generation aren't offered
}

func (t toolBridge) mediaOn() bool {
	if t.job == nil {
		return false
	}
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	return t.a.settings.MediaEnabled
}

// braveKey is the Brave Search key, or "" when web search through Brave is off.
func (t toolBridge) braveKey() string {
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	return strings.TrimSpace(t.a.settings.Search.BraveKey)
}

func (t toolBridge) ToolDefs() []ToolDef {
	var defs []ToolDef
	brave := t.braveKey() != ""
	if brave {
		defs = append(defs, webSearchToolDef())
	}
	for _, d := range t.a.mcp.ToolDefs() {
		if brave {
			// With Brave on, DuckDuckGo's search would be a second search tool.
			if e, _, ok := t.a.mcp.Lookup(d.Name); ok && e.ServerID == builtinSearchID {
				continue
			}
			if d.Name == toolWebSearch {
				continue
			}
		}
		defs = append(defs, d)
	}
	if t.mediaOn() {
		defs = append(defs, mediaToolDefs()...)
	}
	return defs
}

// CallMedia runs an image or video tool, reporting progress as it goes.
func (t toolBridge) CallMedia(ctx context.Context, name, args string, progress func(string)) (string, []MediaFile, bool, error) {
	if !isMediaTool(name) || !t.mediaOn() {
		return "", nil, false, nil
	}
	j := *t.job
	j.progress = progress
	text, media, err := j.run(ctx, name, args)
	return text, media, true, err
}

func (t toolBridge) Describe(name string) (string, string, bool) {
	if name == toolWebSearch && t.braveKey() != "" {
		return "Brave Search", name, true
	}
	if isMediaTool(name) && t.mediaOn() {
		return "Owlbright", name, true
	}
	e, _, ok := t.a.mcp.Lookup(name)
	return e.ServerName, e.Tool.Name, ok
}

func (t toolBridge) NeedsApproval(name string) bool {
	if name == toolWebSearch && t.braveKey() != "" {
		return false // a search query, like the built-in search before it
	}
	if isMediaTool(name) && t.mediaOn() {
		return false
	}
	e, _, ok := t.a.mcp.Lookup(name)
	if !ok {
		return true
	}
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	for _, s := range t.a.settings.MCPServers {
		if s.ID == e.ServerID {
			return !s.AutoApprove && !contains(s.AllowedTools, e.Tool.Name)
		}
	}
	return true
}

func (t toolBridge) AlwaysAllow(name string) {
	a := t.a
	e, _, ok := a.mcp.Lookup(name)
	if !ok {
		return
	}
	a.mu.Lock()
	st := a.settings
	st.MCPServers = append([]MCPServer{}, st.MCPServers...)
	for i, s := range st.MCPServers {
		if s.ID == e.ServerID && !contains(s.AllowedTools, e.Tool.Name) {
			st.MCPServers[i].AllowedTools = append(append([]string{}, s.AllowedTools...), e.Tool.Name)
		}
	}
	a.mu.Unlock()
	if saved, err := a.store.SaveSettings(st); err == nil {
		a.mu.Lock()
		a.settings = saved
		a.mu.Unlock()
		a.emit("settings:changed", saved)
	}
}

func (t toolBridge) CallTool(ctx context.Context, name, args string) (string, bool, error) {
	if name == toolWebSearch {
		if key := t.braveKey(); key != "" {
			text, err := braveSearch(ctx, key, args)
			return text, false, err
		}
	}
	if isMediaTool(name) && t.mediaOn() {
		text, _, _, err := t.CallMedia(ctx, name, args, func(string) {})
		return text, false, err
	}
	return t.a.mcp.Call(ctx, name, args)
}

// apiTools offers API callers only the tools that need no approval.
type apiTools struct{ toolBridge }

func (t apiTools) ToolDefs() []ToolDef {
	var out []ToolDef
	for _, d := range t.toolBridge.ToolDefs() {
		if !t.toolBridge.NeedsApproval(d.Name) {
			out = append(out, d)
		}
	}
	return out
}
func (t apiTools) NeedsApproval(string) bool { return false }
func (t apiTools) AlwaysAllow(string)        {}
func (t apiTools) CallTool(ctx context.Context, name, args string) (string, bool, error) {
	if t.toolBridge.NeedsApproval(name) {
		return "", true, errors.New("this tool needs approval in the app and can't be used over the API")
	}
	return t.toolBridge.CallTool(ctx, name, args)
}

// ---- local API backend ----

type apiBridge struct{ a *App }

func (b apiBridge) Settings() Settings { return b.a.GetSettings() }

func (b apiBridge) Resolve(model string) (Endpoint, string, error) {
	st := b.a.GetSettings()
	find := func(id string) (Endpoint, bool) {
		for _, e := range st.Endpoints {
			if e.ID == id {
				return e, true
			}
		}
		return Endpoint{}, false
	}
	model = strings.TrimSpace(model)
	if model == "" || model == "default" {
		ep, _ := find(st.ActiveEndpoint)
		m := st.ActiveModel
		if m == "" {
			m = ep.Model
		}
		return apiAllowed(ep, m)
	}
	if i := strings.Index(model, "/"); i > 0 {
		if ep, ok := find(model[:i]); ok {
			return apiAllowed(ep, model[i+1:])
		}
	}
	if ep, ok := find(model); ok {
		return apiAllowed(ep, ep.Model)
	}
	ep, _ := find(st.ActiveEndpoint)
	return apiAllowed(ep, model)
}

// apiAllowed keeps paid cloud models (Claude, OpenAI) away from other apps
// that use Owlbright's local API: they would spend the user's credits and
// send data off the Mac without the user choosing it in Owlbright.
func apiAllowed(ep Endpoint, model string) (Endpoint, string, error) {
	if isCloud(ep) {
		return Endpoint{}, "", fmt.Errorf("%s is a cloud model; Owlbright doesn't share cloud models with other apps. Pick a local model", ep.Name)
	}
	return ep, model, nil
}

func (b apiBridge) Prepare(ctx context.Context, ep Endpoint) (func(), error) {
	release, err := b.a.prepareEndpoint(ctx, ep, func(string) {})
	if err != nil {
		return nil, err
	}
	return release, nil
}

func (b apiBridge) EnsureContext(ctx context.Context, ep Endpoint, model string, min int) {
	if ep.Kind != "lmstudio" || model == "" {
		return
	}
	want := max(ep.ContextTokens, min)
	if want > 65536 {
		want = 65536
	}
	_, _ = lmEnsureContext(ctx, ep, model, want, func(string) {})
}

// CodingToolModels lists the model names coding tools can use through the
// local API.
func (a *App) CodingToolModels() []string {
	var out []string
	for _, m := range apiModels(a.GetSettings()) {
		out = append(out, m.ID)
	}
	return out
}

func (b apiBridge) APITools() ToolProvider {
	st := b.a.GetSettings()
	if !st.API.AllowTools || !st.ToolsEnabled {
		return nil
	}
	return apiTools{toolBridge{a: b.a}}
}

func (b apiBridge) QuickAsk(text string) {
	if b.a.ctx != nil {
		runtime.WindowUnminimise(b.a.ctx)
		runtime.WindowShow(b.a.ctx)
	}
	b.a.emit("app:quick-ask", text)
}

// ---- MCP ----

func (a *App) MCPStatus() []MCPServerStatus { return a.mcp.Statuses() }
func (a *App) ReconnectMCP(id string) error { return a.mcp.Reconnect(id) }
func (a *App) MCPLog(id string) string      { return a.mcp.Log(id) }
func (a *App) ParseMCPConfig(text string) ([]MCPServer, error) {
	return ParseMCPConfig(text)
}

// ---- ds4-server ----

func (a *App) GetServerStatus() ServerStatus { return a.server.Refresh() }
func (a *App) StartServer() error            { return a.server.Start() }
func (a *App) StopServer() error {
	a.rememberServerOn(false)
	return a.server.Stop()
}
func (a *App) ServerLog() string { return a.server.Log(64 * 1024) }
func (a *App) DataDir() string   { return a.store.Dir() }

// withToday adds today's date to a system prompt. Models can't know it, and
// without it they go looking on the web. Only the day is given, not the time:
// a prompt that changes every minute would defeat the model's prompt cache.
func withToday(system string, now time.Time) string {
	zone := now.Location().String()
	if zone == "Local" {
		zone, _ = now.Zone()
	}
	line := fmt.Sprintf("Today is %s (time zone %s).", now.Format("Monday, 2 January 2006"), zone)
	if strings.TrimSpace(system) == "" {
		return line
	}
	return strings.TrimSpace(system) + "\n\n" + line
}

// chatEnsureContext makes LM Studio load the chat's model with the context
// the endpoint is set up for. Loaded on demand, LM Studio uses 8K, and a chat
// with tools outgrows that; LM Studio then silently cuts the middle out of
// the conversation.
func chatEnsureContext(ctx context.Context, ep Endpoint, model string, status func(string)) {
	if ep.Kind != "lmstudio" || model == "" {
		return
	}
	want := ep.ContextTokens
	if want <= 0 {
		want = 16384
	}
	if want > 65536 {
		want = 65536
	}
	_, _ = lmEnsureContext(ctx, ep, model, want, status)
}
