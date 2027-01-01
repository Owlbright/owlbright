package main

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Store keeps settings, projects and conversations as JSON files under
// ~/Library/Application Support/Owlbright. When encryption is on, each file is
// sealed with AES-256-GCM using a key kept in the macOS Keychain.
type Store struct {
	dir  string
	mu   sync.Mutex
	keys KeyStore

	encOn   bool
	aead    cipher.AEAD
	lockErr error // set when encryption is on but the key can't be read

	// Secrets keeps endpoint API keys in the Keychain. nil keeps them in
	// settings.json (tests).
	Secrets  SecretStore
	keyCache map[string]string // endpoint id -> key known to be in Secrets
}

type encState struct {
	Enabled bool `json:"enabled"`
}

func NewStore(dir string, keys KeyStore) (*Store, error) {
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, dataDirName)
	}
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, keys: keys}
	if b, err := os.ReadFile(filepath.Join(dir, "encryption.json")); err == nil {
		var st encState
		if json.Unmarshal(b, &st) == nil && st.Enabled {
			s.encOn = true
			key, err := keys.Get()
			if err != nil {
				s.lockErr = err
			} else if s.aead, err = newAEAD(key); err != nil {
				s.lockErr = err
			}
		}
	}
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

// EnableByDefault turns encryption on the first time the app runs with this
// data folder (no encryption.json yet). Someone who turned it off keeps it
// off, because that choice is saved in encryption.json.
func (s *Store) EnableByDefault() error {
	if _, err := os.Stat(filepath.Join(s.dir, "encryption.json")); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return s.SetEncryption(true)
}

func (s *Store) Encrypted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.encOn
}

// LockError explains why encrypted data can't be read, or is "".
func (s *Store) LockError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		return s.lockErr.Error()
	}
	return ""
}

// ---- raw file access (callers hold s.mu) ----

func (s *Store) readFile(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if isEncrypted(b) {
		if s.lockErr != nil {
			return nil, fmt.Errorf("%s is encrypted: %v", filepath.Base(p), s.lockErr)
		}
		return decryptBytes(s.aead, b)
	}
	return b, nil
}

func (s *Store) writeFile(p string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if s.encOn {
		if s.aead == nil {
			return errors.New("can't save: encryption is on but the key isn't available")
		}
		if b, err = encryptBytes(s.aead, b); err != nil {
			return err
		}
	}
	return atomicWrite(p, b)
}

// ReadData and WriteData read and write any data file, encrypted when
// encryption is on. They take the store lock.
func (s *Store) ReadData(p string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readFile(p)
}

func (s *Store) WriteData(p string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return s.writeFile(p, v)
}

func atomicWrite(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (s *Store) dataFiles() []string {
	files := []string{filepath.Join(s.dir, "settings.json"), filepath.Join(s.dir, "projects.json")}
	for _, sub := range []string{"conversations", "index", "tests", "pilot-evals"} {
		more, _ := filepath.Glob(filepath.Join(s.dir, sub, "*.json"))
		files = append(files, more...)
	}
	return append(files, filepath.Join(s.dir, "schedule-state.json"), filepath.Join(s.dir, "pilot-history.json"))
}

// SetEncryption turns encryption on or off and rewrites every data file.
func (s *Store) SetEncryption(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on == s.encOn && s.lockErr == nil {
		return nil
	}
	if on {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		aead, err := newAEAD(key)
		if err != nil {
			return err
		}
		if err := s.keys.Set(key); err != nil {
			return err
		}
		for _, f := range s.dataFiles() {
			raw, err := os.ReadFile(f)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if isEncrypted(raw) {
				continue
			}
			enc, err := encryptBytes(aead, raw)
			if err != nil {
				return err
			}
			if err := atomicWrite(f, enc); err != nil {
				return err
			}
		}
		s.encOn, s.aead, s.lockErr = true, aead, nil
		return atomicWrite(filepath.Join(s.dir, "encryption.json"), []byte(`{"enabled": true}`))
	}
	if s.lockErr != nil {
		return fmt.Errorf("can't turn encryption off without the key: %v", s.lockErr)
	}
	for _, f := range s.dataFiles() {
		raw, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !isEncrypted(raw) {
			continue
		}
		plain, err := decryptBytes(s.aead, raw)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		if err := atomicWrite(f, plain); err != nil {
			return err
		}
	}
	s.encOn, s.aead = false, nil
	if err := atomicWrite(filepath.Join(s.dir, "encryption.json"), []byte(`{"enabled": false}`)); err != nil {
		return err
	}
	return s.keys.Delete()
}

// ---- settings ----

func DefaultPrompts() []Prompt {
	return []Prompt{
		{ID: "p-summarize", Name: "summarize", Title: "Summarize", Body: "Summarize the following in 5 bullet points, then give a one-sentence takeaway:\n\n"},
		{ID: "p-review", Name: "review-code", Title: "Review code", Body: "Review this code. List bugs first, then risky patterns, then style issues. Quote the exact lines and suggest fixes:\n\n"},
		{ID: "p-explain", Name: "explain", Title: "Explain simply", Body: "Explain this in plain language, as if to a smart colleague from another field:\n\n"},
		{ID: "p-rewrite", Name: "rewrite", Title: "Rewrite clearly", Body: "Rewrite this to be clearer and shorter. Keep the meaning and tone. Plain, direct sentences:\n\n"},
		{ID: "p-translate", Name: "translate", Title: "Translate", Body: "Translate the following into English (or into French if it is already English), keeping formatting:\n\n"},
	}
}

func DefaultSettings() Settings {
	home, _ := os.UserHomeDir()
	return Settings{
		Endpoints: []Endpoint{
			{ID: "ds4", Name: "DeepSeek V4 Flash (ds4)", BaseURL: "http://127.0.0.1:8585/v1", Managed: true, Kind: "ds4"},
			{ID: "lmstudio", Name: "LM Studio", BaseURL: "http://127.0.0.1:1234/v1", ContextTokens: 32768, Kind: "lmstudio", AutoStart: true},
			{ID: "ollama", Name: "Ollama", BaseURL: "http://127.0.0.1:11434/v1", ContextTokens: 32768, Kind: "ollama", AutoStart: true},
		},
		ActiveEndpoint: "ds4",
		ToolsEnabled:   true,
		MCPServers:     builtinMCPServers(),
		Prompts:        DefaultPrompts(),
		API:            APIConfig{Port: 8686, MCPEnabled: true},
		ModelParams:    map[string]Params{},
		MediaEnabled:   true,
		Pilot:          normalizePilot(PilotConfig{Enabled: true, HandsFree: true, ShowMarker: true, FastModel: "auto", Stream: true}),
		AutoTitle:      true,
		Voice:          VoiceConfig{WhisperModel: "base", Language: "auto", SayVoice: kokoroDefault},
		Phone:          PhoneConfig{Port: 8687, Devices: []PairedDevice{}},
		Schedules:      []Schedule{},
		TestSuites: []TestSuite{{ID: "suite-default", Name: "Everyday mix", Prompts: []string{
			"Explain the difference between a mutex and a channel in Go, with a short example of each.",
			"Write a polite two-sentence email declining a meeting next Tuesday.",
			"A train leaves at 14:35 and arrives at 18:10. How long is the trip? Show the steps.",
			"Summarize the trade-offs of microservices versus a monolith for a 10-person team in 5 bullets.",
		}}},
		Version: settingsVersion,
		Theme:   "dark",
		Server: ServerConfig{
			Ds4Dir:      filepath.Join(home, "ds4"),
			Port:        8585,
			Ctx:         32768,
			AutoStart:   false, // remembered from then on: on if left running
			IdleMinutes: 30,
		},
	}
}

func (s *Store) LoadSettings() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.readFile(filepath.Join(s.dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return normalizeSettings(DefaultSettings()), nil
	}
	if err != nil {
		return Settings{}, err
	}
	st := DefaultSettings()
	if err := json.Unmarshal(b, &st); err != nil {
		return Settings{}, fmt.Errorf("settings.json is not valid JSON: %w", err)
	}
	st = normalizeSettings(st)
	s.fillKeys(&st)
	return st, nil
}

// ownSlices gives st its own copies of the lists normalizeSettings edits in
// place, so a save never writes into a Settings value another goroutine is
// reading (the MCP sync and phone saves raced on MCPServers).
func ownSlices(st Settings) Settings {
	st.Endpoints = slices.Clone(st.Endpoints)
	st.Schedules = slices.Clone(st.Schedules)
	st.TestSuites = slices.Clone(st.TestSuites)
	st.Pilot.Recipes = slices.Clone(st.Pilot.Recipes)
	st.MCPServers = slices.Clone(st.MCPServers)
	st.Prompts = slices.Clone(st.Prompts)
	st.Coding.Folders = slices.Clone(st.Coding.Folders)
	return st
}

func (s *Store) SaveSettings(st Settings) (Settings, error) {
	st = normalizeSettings(ownSlices(st))
	s.mu.Lock()
	defer s.mu.Unlock()
	disk := s.stripKeys(st)
	// Keep the flag in what the app holds too, so a later save knows the key
	// lives in the Keychain.
	for i := range st.Endpoints {
		st.Endpoints[i].KeyInKeychain = disk.Endpoints[i].KeyInKeychain
	}
	st.Search.BraveKeyInKeychain = disk.Search.BraveKeyInKeychain
	return st, s.writeFile(filepath.Join(s.dir, "settings.json"), disk)
}

func randomToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "owl_" + hex.EncodeToString(b)
}

const settingsVersion = 10

// endpointKind guesses what kind of server an endpoint is.
func endpointKind(e Endpoint) string {
	switch {
	case e.Managed:
		return "ds4"
	case e.Kind == "ds4" || e.Kind == "lmstudio" || e.Kind == "ollama" || e.Kind == "openai" || e.Kind == "anthropic" || e.Kind == kindClaudeCode || e.Kind == kindCodex:
		return e.Kind
	case strings.Contains(e.BaseURL, ":1234") || strings.Contains(strings.ToLower(e.ID+e.Name), "lm studio") || e.ID == "lmstudio":
		return "lmstudio"
	case strings.Contains(e.BaseURL, ":11434") || strings.Contains(strings.ToLower(e.ID+e.Name), "ollama"):
		return "ollama"
	}
	return "openai"
}

// normalizeSettings fills gaps and keeps the managed endpoint pointed at the
// port ds4-server is started on.
func normalizeSettings(st Settings) Settings {
	st.Coding.Folders = cleanCodingFolders(st.Coding.Folders)
	def := DefaultSettings()
	if st.Server.Port == 0 {
		st.Server.Port = def.Server.Port
	}
	if st.Server.Ctx == 0 {
		st.Server.Ctx = def.Server.Ctx
	}
	if st.Server.IdleMinutes < 0 {
		st.Server.IdleMinutes = 0
	}
	if strings.TrimSpace(st.Server.Ds4Dir) == "" {
		st.Server.Ds4Dir = def.Server.Ds4Dir
	}
	if len(st.Endpoints) == 0 {
		st.Endpoints = def.Endpoints
	}
	for i := range st.Endpoints {
		e := &st.Endpoints[i]
		if e.ID == "" {
			e.ID = newID()
		}
		e.BaseURL = strings.TrimRight(strings.TrimSpace(e.BaseURL), "/")
		if e.Managed {
			e.BaseURL = fmt.Sprintf("http://127.0.0.1:%d/v1", st.Server.Port)
			e.ContextTokens = st.Server.Ctx
		} else if e.ContextTokens <= 0 {
			e.ContextTokens = 32768
		}
		hadKind := e.Kind != ""
		e.Kind = endpointKind(*e)
		if !hadKind && st.Version < 2 && (e.Kind == "lmstudio" || e.Kind == "ollama") {
			e.AutoStart = true
		}
	}
	if st.ModelParams == nil {
		st.ModelParams = map[string]Params{}
	}
	if st.Version < 2 {
		st.AutoTitle = true
		if len(st.TestSuites) == 0 {
			st.TestSuites = def.TestSuites
		}
	}
	if st.Voice.WhisperModel == "" {
		st.Voice.WhisperModel = def.Voice.WhisperModel
	}
	if st.Voice.Language == "" {
		st.Voice.Language = def.Voice.Language
	}
	if st.Phone.Port <= 0 || st.Phone.Port > 65535 {
		st.Phone.Port = def.Phone.Port
	}
	if st.Phone.Devices == nil {
		st.Phone.Devices = []PairedDevice{}
	}
	if st.Schedules == nil {
		st.Schedules = []Schedule{}
	}
	for i := range st.Schedules {
		sc := &st.Schedules[i]
		if sc.ID == "" {
			sc.ID = "sch-" + newID()
		}
		if sc.Kind != "interval" && sc.Kind != "folder" {
			sc.Kind = "daily"
		}
		if sc.Time == "" {
			sc.Time = "08:00"
		}
		if sc.IntervalMinutes < 5 {
			sc.IntervalMinutes = 60
		}
		if sc.Days == nil {
			sc.Days = []int{}
		}
	}
	if st.TestSuites == nil {
		st.TestSuites = []TestSuite{}
	}
	for i := range st.TestSuites {
		if st.TestSuites[i].ID == "" {
			st.TestSuites[i].ID = "suite-" + newID()
		}
		if st.TestSuites[i].Prompts == nil {
			st.TestSuites[i].Prompts = []string{}
		}
	}
	if st.MCPServers == nil {
		st.MCPServers = []MCPServer{}
	}
	st.Pilot = normalizePilot(st.Pilot)
	// Version 3 ships web search and page fetching as built-in tools.
	if st.Version < 3 {
		st.MCPServers = addMissingBuiltins(st.MCPServers)
	}
	// Version 4 adds image and video generation.
	if st.Version < 4 {
		st.MediaEnabled = true
	}
	// Version 5 turns Pilot on, with hands-free voice and the click marker.
	if st.Version < 5 {
		st.Pilot.Enabled, st.Pilot.HandsFree, st.Pilot.ShowMarker = true, true, true
		if st.Pilot.FastModel == "" {
			st.Pilot.FastModel = "auto"
		}
	}
	// Version 6 makes the step limit a high backstop; Pilot now asks when
	// it's stuck instead.
	if st.Version < 6 && st.Pilot.MaxSteps == 30 {
		st.Pilot.MaxSteps = 200
	}
	// Version 8 adds the first-run screen and hides expert tools for new
	// users. People upgrading have set things up already and may use those
	// tools, so they keep seeing them.
	// Version 10 adds the natural Kokoro voice. People on the default
	// system voice move to it (a voice they picked stays); without Kokoro
	// installed, read-aloud falls back to the system voice.
	if st.Version < 10 && st.Voice.SayVoice == "" {
		st.Voice.SayVoice = kokoroDefault
	}
	if st.Version < 9 {
		// ds4 used to start with the app and hold about 85 GB. From now on it
		// starts only if it was left on, so begin with it off.
		st.Server.AutoStart = false
	}
	if st.Version < 8 {
		st.SetupDone = true
		st.ShowAdvanced = true
	}
	if st.Pilot.NeverApps == nil {
		st.Pilot.NeverApps = defaultNeverApps()
	}
	for i := range st.Pilot.Recipes {
		if st.Pilot.Recipes[i].ID == "" {
			st.Pilot.Recipes[i].ID = newID()
		}
	}
	// Version 7 makes dark the default look. Before it there was no theme
	// setting, so nobody has chosen one yet.
	switch st.Theme {
	case "dark", "light", "auto":
	default:
		st.Theme = "dark"
	}
	st.Version = settingsVersion
	for i := range st.MCPServers {
		s := &st.MCPServers[i]
		if s.ID == "" || strings.ContainsAny(s.ID, `/\.`) {
			s.ID = "mcp-" + newID()
		}
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" {
			s.Name = "server"
		}
		if s.Transport != "http" && s.Transport != "stdio" {
			if s.URL != "" {
				s.Transport = "http"
			} else {
				s.Transport = "stdio"
			}
		}
	}
	if st.Prompts == nil {
		st.Prompts = []Prompt{}
	}
	for i := range st.Prompts {
		p := &st.Prompts[i]
		if p.ID == "" {
			p.ID = "p-" + newID()
		}
		p.Name = strings.ToLower(strings.Trim(strings.Join(strings.Fields(p.Name), "-"), "/"))
	}
	if st.API.Port <= 0 || st.API.Port > 65535 {
		st.API.Port = def.API.Port
	}
	if st.API.Token == "" {
		st.API.Token = randomToken()
	}
	found := false
	for _, e := range st.Endpoints {
		if e.ID == st.ActiveEndpoint {
			found = true
		}
	}
	if !found {
		st.ActiveEndpoint = st.Endpoints[0].ID
	}
	return st
}

// ---- projects ----

func (s *Store) projectsPath() string { return filepath.Join(s.dir, "projects.json") }

func (s *Store) loadProjects() ([]Project, error) {
	b, err := s.readFile(s.projectsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []Project{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Project
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	if list == nil {
		list = []Project{}
	}
	return list, nil
}

func (s *Store) ListProjects() ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadProjects()
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	return list, nil
}

func (s *Store) GetProject(id string) (*Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadProjects()
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.ID == id {
			return &p, nil
		}
	}
	return nil, fmt.Errorf("project %q not found", id)
}

func (s *Store) SaveProject(p Project) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadProjects()
	if err != nil {
		return Project{}, err
	}
	if p.ID == "" {
		p.ID = "proj-" + newID()
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return Project{}, errors.New("give the project a name")
	}
	if p.Files == nil {
		p.Files = []Attachment{}
	}
	folders := []string{}
	for _, f := range p.Folders {
		f = strings.TrimSpace(f)
		if f != "" && !contains(folders, f) {
			folders = append(folders, f)
		}
	}
	p.Folders = folders
	replaced := false
	for i := range list {
		if list[i].ID == p.ID {
			list[i] = p
			replaced = true
		}
	}
	if !replaced {
		list = append(list, p)
	}
	return p, s.writeFile(s.projectsPath(), list)
}

// DeleteProject removes a project. Its chats stay, outside any project.
func (s *Store) DeleteProject(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadProjects()
	if err != nil {
		return err
	}
	out := list[:0]
	for _, p := range list {
		if p.ID != id {
			out = append(out, p)
		}
	}
	if err := s.writeFile(s.projectsPath(), out); err != nil {
		return err
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "conversations", "*.json"))
	for _, f := range files {
		c, err := s.readConv(f)
		if err != nil || c.ProjectID != id {
			continue
		}
		c.ProjectID = ""
		_ = s.writeFile(f, c)
	}
	return nil
}

func projectContext(p *Project) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Project: %s\n", p.Name)
	if strings.TrimSpace(p.Instructions) != "" {
		b.WriteString(strings.TrimSpace(p.Instructions) + "\n")
	}
	for _, f := range p.Files {
		if f.Kind == "image" {
			continue
		}
		fmt.Fprintf(&b, "\n<file name=%q>\n%s\n</file>\n", f.Name, f.Content)
	}
	return b.String()
}

// ---- conversations ----

func (s *Store) convPath(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("bad conversation id %q", id)
	}
	return filepath.Join(s.dir, "conversations", id+".json"), nil
}

func (s *Store) SaveConversation(c Conversation) error {
	p, err := s.convPath(c.ID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeFile(p, c)
}

func (s *Store) GetConversation(id string) (*Conversation, error) {
	p, err := s.convPath(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readConv(p)
}

func (s *Store) DeleteConversation(id string) error {
	p, err := s.convPath(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ListConversations returns conversations newest first. projectID filters to
// one project ("" means all). If query is not empty, only conversations whose
// title or messages contain it are returned, with a snippet around the match.
func (s *Store) ListConversations(query, projectID string) ([]ConversationSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := filepath.Glob(filepath.Join(s.dir, "conversations", "*.json"))
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := []ConversationSummary{}
	for _, f := range files {
		c, err := s.readConv(f)
		if err != nil {
			continue
		}
		if projectID != "" && c.ProjectID != projectID {
			continue
		}
		sum := ConversationSummary{ID: c.ID, Title: c.Title, UpdatedAt: c.UpdatedAt, ProjectID: c.ProjectID}
		if q != "" {
			if strings.Contains(strings.ToLower(c.Title), q) {
				out = append(out, sum)
				continue
			}
			matched := false
			for _, m := range c.Messages {
				if snip, ok := snippet(m.Content, q); ok {
					sum.Snippet = snip
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func snippet(text, q string) (string, bool) {
	lower := strings.ToLower(text)
	i := strings.Index(lower, q)
	if i < 0 {
		return "", false
	}
	r := []rune(text)
	// convert byte index to rune index
	ri := len([]rune(text[:i]))
	start, end := ri-40, ri+len([]rune(q))+60
	if start < 0 {
		start = 0
	}
	if end > len(r) {
		end = len(r)
	}
	s := strings.Join(strings.Fields(string(r[start:end])), " ")
	if start > 0 {
		s = "…" + s
	}
	if end < len(r) {
		s += "…"
	}
	return s, true
}

func (s *Store) readConv(p string) (*Conversation, error) {
	b, err := s.readFile(p)
	if err != nil {
		return nil, err
	}
	var c Conversation
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.Messages == nil {
		c.Messages = []Message{}
	}
	return &c, nil
}

func normalizePilot(p PilotConfig) PilotConfig {
	if p.MaxSteps <= 0 {
		p.MaxSteps = 200
	}
	if p.MaxSteps > 500 {
		p.MaxSteps = 500
	}
	switch p.Screenshots {
	case "auto", "always", "never":
	default:
		p.Screenshots = "auto"
	}
	if p.AskBefore != "every" {
		p.AskBefore = "risky"
	}
	if p.Thinking != "on" {
		p.Thinking = "off"
	}
	p.Mode = normalizePilotMode(p.Mode)
	p.Preferences = cleanPreferences(p.Preferences)
	return p
}

// defaultNeverApps are apps Pilot stays out of unless the user changes the
// list: password managers, keychains and common banking apps.
func defaultNeverApps() []string {
	return []string{"1Password", "Bitwarden", "Dashlane", "LastPass", "Keeper", "Proton Pass", "Passwords", "Keychain Access", "Enpass"}
}
