package main

import "encoding/json"

// Endpoint is an OpenAI-style chat server the app can talk to.
type Endpoint struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"` // e.g. http://127.0.0.1:8585/v1
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`   // default model id; empty means let the server pick
	Managed bool   `json:"managed"` // true for the ds4-server the app starts and stops
	// ContextTokens is the model's context window. For the managed ds4 server
	// the server's --ctx value is used instead.
	ContextTokens int `json:"contextTokens"`
	// Kind is ds4 | lmstudio | ollama | openai | anthropic | claude-code | codex. It decides how the
	// app starts the server, lists loaded models and turns thinking off.
	// anthropic is Claude through the Messages API; openai covers OpenAI's
	// own API and any OpenAI-style server. claude-code and codex run the
	// user's own CLI, signed in with their plan (cli_models.go).
	Kind string `json:"kind"`
	// KeyInKeychain is set when APIKey is kept in the macOS Keychain rather
	// than in settings.json. The app fills APIKey in from there on launch.
	KeyInKeychain bool `json:"keyInKeychain,omitempty"`
	// AutoStart starts LM Studio or Ollama when this endpoint is used and
	// isn't running.
	AutoStart bool `json:"autoStart"`
}

// Params are generation settings. Zero values mean "use the default".
type Params struct {
	Temperature float64 `json:"temperature,omitempty"` // 0: server default
	MaxTokens   int     `json:"maxTokens,omitempty"`   // 0: no limit
	Thinking    string  `json:"thinking,omitempty"`    // "" (model default) | on | off
}

// VoiceConfig controls speech input and read-aloud.
type VoiceConfig struct {
	WhisperModel string `json:"whisperModel"` // e.g. base, base.en, small
	Language     string `json:"language"`     // auto, en, fr, ...
	SayVoice     string `json:"sayVoice"`     // "Kokoro <name> (...)" or a macOS voice; "" = system default
	SayRate      int    `json:"sayRate"`      // words per minute; 0 = default
}

// PairedDevice is a phone allowed to use the app over Tailscale.
type PairedDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	TokenHash string `json:"tokenHash"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
	// Push is set when the phone turned on notifications.
	Push *PushSub `json:"push,omitempty"`
}

// PhoneConfig controls access from phones over Tailscale.
type PhoneConfig struct {
	Enabled bool `json:"enabled"`
	// AllowPilot lets paired phones give Pilot tasks and answer its
	// approvals. Off unless the user turns it on.
	AllowPilot bool `json:"allowPilot"`
	// AllowCoding lets paired phones start coding agents in the project
	// folders chosen on the Mac and answer their questions. Off by default.
	AllowCoding bool           `json:"allowCoding,omitempty"`
	Port        int            `json:"port"`
	Devices     []PairedDevice `json:"devices"`
	// HTTPS serves the phone page with a Tailscale certificate, which the
	// phone needs for notifications and the microphone. Off by default:
	// Tailscale certificates put the Mac's Tailscale name in public
	// certificate logs.
	HTTPS bool `json:"https,omitempty"`
}

// Schedule runs a prompt at a time of day, on an interval, or when files
// appear in a folder. Results are saved as chats.
type Schedule struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Enabled         bool   `json:"enabled"`
	Prompt          string `json:"prompt"`
	EndpointID      string `json:"endpointId"`
	Model           string `json:"model"`
	ProjectID       string `json:"projectId,omitempty"`
	Kind            string `json:"kind"`            // daily | interval | folder
	Time            string `json:"time"`            // "08:00" for daily
	Days            []int  `json:"days"`            // 0=Sunday..6; empty = every day
	IntervalMinutes int    `json:"intervalMinutes"` // for interval
	Folder          string `json:"folder"`          // for folder
	Notify          bool   `json:"notify"`
	// Action is "" to send the prompt to a model, or "pilot" to give it to
	// Pilot as a task.
	Action string `json:"action,omitempty"`
}

// TestSuite is a saved set of prompts to compare models on.
type TestSuite struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Prompts []string `json:"prompts"`
}

// ServerConfig controls the ds4-server process the app manages.
type ServerConfig struct {
	Ds4Dir    string `json:"ds4Dir"`    // folder that holds the ds4-server binary
	Port      int    `json:"port"`      // --port
	Ctx       int    `json:"ctx"`       // --ctx
	AutoStart bool   `json:"autoStart"` // start when the app opens
	ExtraArgs string `json:"extraArgs"` // anything else to pass, space separated
	// IdleMinutes stops the server after this long without use, to free
	// memory. 0 keeps it running.
	IdleMinutes int `json:"idleMinutes"`
}

// APIConfig controls the local OpenAI-style API and MCP server.
type APIConfig struct {
	Enabled    bool   `json:"enabled"`
	Port       int    `json:"port"`
	Token      string `json:"token"`
	MCPEnabled bool   `json:"mcpEnabled"` // serve /mcp too
	AllowTools bool   `json:"allowTools"` // let API callers use auto-approved MCP tools
	// AllowPilot adds Pilot's tools (see and use the screen) to the MCP
	// server, so other agents can drive this Mac through Pilot's safety rules.
	AllowPilot bool `json:"allowPilot,omitempty"`
}

// Prompt is a saved prompt inserted with /name in the message box.
type Prompt struct {
	ID    string `json:"id"`
	Name  string `json:"name"` // command, e.g. "summarize"
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Project groups chats and adds instructions and reference files to them.
type Project struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Instructions string       `json:"instructions"`
	Files        []Attachment `json:"files"`
	Folders      []string     `json:"folders"` // indexed for search ("chat with your folders")
	CreatedAt    int64        `json:"createdAt"`
	UpdatedAt    int64        `json:"updatedAt"`
}

type Settings struct {
	Endpoints      []Endpoint   `json:"endpoints"`
	ActiveEndpoint string       `json:"activeEndpoint"`
	ActiveModel    string       `json:"activeModel"`
	Server         ServerConfig `json:"server"`
	SystemPrompt   string       `json:"systemPrompt"`
	Temperature    float64      `json:"temperature"` // 0 means use the server default
	MCPServers     []MCPServer  `json:"mcpServers"`
	ToolsEnabled   bool         `json:"toolsEnabled"`
	Prompts        []Prompt     `json:"prompts"`
	API            APIConfig    `json:"api"`
	// ModelParams holds per-model defaults, keyed "endpointId/model" or
	// "endpointId" for the endpoint's default model.
	ModelParams map[string]Params `json:"modelParams"`
	AutoTitle   bool              `json:"autoTitle"`
	Voice       VoiceConfig       `json:"voice"`
	Phone       PhoneConfig       `json:"phone"`
	// Coding runs the user's own coding agents in folders they chose.
	Coding     CodingConfig `json:"coding"`
	Schedules  []Schedule   `json:"schedules"`
	TestSuites []TestSuite  `json:"testSuites"`
	// MediaEnabled offers the model image and video generation tools.
	MediaEnabled bool `json:"mediaEnabled"`
	// Search is the built-in web search through Brave's API (websearch.go).
	Search SearchConfig `json:"search"`
	// Pilot lets a local vision model use the Mac's apps.
	Pilot PilotConfig `json:"pilot"`
	// Theme is the app's look: "dark", "light" or "auto" (follow macOS).
	Theme string `json:"theme"`
	// Language is the interface language: "" follows macOS, else en, fr,
	// es, pt, it or de (frontend/src/locales).
	Language string `json:"language,omitempty"`
	// ShowAdvanced shows the tools for experts: model tests, compare,
	// connections (MCP), the local API, schedules and the ds4 server.
	ShowAdvanced bool `json:"showAdvanced"`
	// SetupDone is false until the first-run screen has been finished.
	SetupDone bool `json:"setupDone"`
	// OpenAtLogin starts Owlbright in the background when you log in.
	OpenAtLogin bool `json:"openAtLogin"`
	// NoUpdateCheck turns off the daily check for a newer release on GitHub.
	// Named in the negative so it is on by default without a migration.
	NoUpdateCheck bool `json:"noUpdateCheck,omitempty"`
	// Version lets normalizeSettings turn on new defaults once.
	Version int `json:"version"`
}

// Source is a piece of a file found by folder search and given to the model.
type Source struct {
	Path      string  `json:"path"`
	Name      string  `json:"name"`
	StartLine int     `json:"startLine"`
	EndLine   int     `json:"endLine"`
	Text      string  `json:"text,omitempty"`
	Score     float64 `json:"score,omitempty"`
}

// MCPServer is one MCP server the app connects to.
type MCPServer struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Enabled       bool              `json:"enabled"`
	Transport     string            `json:"transport"` // stdio | http
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	Cwd           string            `json:"cwd"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers"`
	AutoApprove   bool              `json:"autoApprove"`   // run every tool without asking
	AllowedTools  []string          `json:"allowedTools"`  // tools approved with "always allow"
	DisabledTools []string          `json:"disabledTools"` // tools hidden from the model
}

type MCPToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Disabled    bool   `json:"disabled"`
}

type MCPServerStatus struct {
	ID       string        `json:"id"`
	State    string        `json:"state"` // off | connecting | connected | error
	Message  string        `json:"message"`
	Protocol string        `json:"protocol,omitempty"`
	Tools    []MCPToolInfo `json:"tools"`
}

// ToolDef is a tool as offered to the model.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolCall records one tool call inside an assistant reply.
type ToolCall struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`             // name the model used
	Server    string      `json:"server,omitempty"` // display name of the MCP server
	Tool      string      `json:"tool,omitempty"`   // tool name on that server
	Arguments string      `json:"arguments"`
	Result    string      `json:"result,omitempty"`
	IsError   bool        `json:"isError,omitempty"`
	Status    string      `json:"status"`             // pending | awaiting_approval | running | done | error | denied | cancelled
	Progress  string      `json:"progress,omitempty"` // live status while running
	Media     []MediaFile `json:"media,omitempty"`    // images or videos the tool made
}

// Segment is one model turn inside an assistant reply: optional reasoning,
// text, and the tool calls it made. A reply that uses tools has several.
type Segment struct {
	Content   string     `json:"content"`
	Reasoning string     `json:"reasoning,omitempty"`
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`
}

type Attachment struct {
	Name     string `json:"name"`
	Content  string `json:"content"` // text, or a data: URL for images
	Size     int    `json:"size"`
	Kind     string `json:"kind,omitempty"` // "" (text) | "image"
	MimeType string `json:"mimeType,omitempty"`
}

// Stats describes how fast a reply was generated.
type Stats struct {
	TTFTMs           int64   `json:"ttftMs"`
	CompletionTokens int     `json:"completionTokens"`
	PromptTokens     int     `json:"promptTokens,omitempty"`
	TokensPerSec     float64 `json:"tokensPerSec"`
	Estimated        bool    `json:"estimated,omitempty"` // token counts guessed from text length
	Trimmed          int     `json:"trimmed,omitempty"`   // earlier messages left out to fit the context
}

type Message struct {
	ID          string       `json:"id"`
	Role        string       `json:"role"` // user | assistant
	Content     string       `json:"content"`
	Reasoning   string       `json:"reasoning,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Model       string       `json:"model,omitempty"`
	Error       string       `json:"error,omitempty"`
	Segments    []Segment    `json:"segments,omitempty"`
	ParentID    string       `json:"parentId,omitempty"` // previous message in this branch
	Compare     string       `json:"compareGroup,omitempty"`
	Stats       *Stats       `json:"stats,omitempty"`
	Sources     []Source     `json:"sources,omitempty"` // folder excerpts used for this answer
	CreatedAt   int64        `json:"createdAt"`
}

type Conversation struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	EndpointID string    `json:"endpointId"`
	Model      string    `json:"model"`
	ProjectID  string    `json:"projectId,omitempty"`
	LeafID     string    `json:"leafId,omitempty"`   // last message of the branch on screen
	Params     *Params   `json:"params,omitempty"`   // this chat's settings; nil = model defaults
	TitleSet   bool      `json:"titleSet,omitempty"` // titled by the model or renamed by the user
	CreatedAt  int64     `json:"createdAt"`
	UpdatedAt  int64     `json:"updatedAt"`
	Messages   []Message `json:"messages"` // all branches; ParentID links them
}

type ConversationSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updatedAt"`
	ProjectID string `json:"projectId,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
}

// ChatRequest starts one streamed reply. The frontend picks StreamID so it can
// match events and cancel.
type ChatRequest struct {
	StreamID   string    `json:"streamId"`
	EndpointID string    `json:"endpointId"`
	Model      string    `json:"model"`
	ProjectID  string    `json:"projectId,omitempty"`
	Messages   []Message `json:"messages"` // the branch to send, oldest first
	Params     *Params   `json:"params,omitempty"`
	Sources    []Source  `json:"sources,omitempty"` // folder excerpts to give the model
}

type ServerStatus struct {
	State   string `json:"state"` // stopped | starting | ready | external | error
	Message string `json:"message"`
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	LogPath string `json:"logPath"`
	Since   int64  `json:"since"`
}

// Emitter sends an event to the frontend. In the app it wraps the Wails
// runtime; in tests it records events.
type Emitter func(name string, data any)

// PilotConfig sets up Pilot, which lets a local model use apps on the Mac.
type PilotConfig struct {
	Enabled bool `json:"enabled"`
	// EndpointID and Model pick the model; empty means the chat's current one.
	EndpointID string `json:"endpointId"`
	Model      string `json:"model"`
	MaxSteps   int    `json:"maxSteps"`
	// Screenshots is auto (when the element list isn't enough), always or never.
	Screenshots string `json:"screenshots"`
	// AskBefore is risky (send, delete, buy, post and similar) or every.
	AskBefore string `json:"askBefore"`
	Thinking  string `json:"thinking"` // off | on
	// FastModel handles routine steps; the main model takes over after a
	// mistake. "auto" picks a small vision model in LM Studio, "" turns it off.
	FastModel string `json:"fastModel"`
	// HandsFree listens as soon as the bar opens and sends after a pause.
	HandsFree bool `json:"handsFree"`
	// ShowMarker shows a ring where Pilot is about to click.
	ShowMarker bool `json:"showMarker"`
	// NeverApps are apps Pilot never works in (names or bundle IDs).
	NeverApps []string `json:"neverApps"`
	// ReadAloud speaks the result when a task ends.
	ReadAloud bool `json:"readAloud"`
	// GroundEndpointID and GroundModel pick a small vision model that finds
	// where to click from a description (click_described). Empty model: off.
	GroundEndpointID string `json:"groundEndpointId,omitempty"`
	GroundModel      string `json:"groundModel,omitempty"`
	// ApprovalTimeoutSec cancels an unanswered approval after this many
	// seconds (the action is skipped, never allowed). 0 waits for an answer.
	ApprovalTimeoutSec int `json:"approvalTimeoutSec,omitempty"`
	// HiddenApps (names or bundle IDs) are left out of screenshots and their
	// elements are never read or acted on.
	HiddenApps []string `json:"hiddenApps,omitempty"`
	// PrivateApp, when set, is the only app Pilot sees and works in.
	PrivateApp string `json:"privateApp,omitempty"`
	// NoWhisperPass turns off the second, careful whisper pass over a spoken
	// task (on when whisper is set up).
	NoWhisperPass bool `json:"noWhisperPass,omitempty"`
	// Recipes are saved tasks you can run again in one click.
	Recipes []PilotRecipe `json:"recipes"`
	// Live is Live mode (live.go): off until the user turns it on.
	Live LiveConfig `json:"live"`
	// Mode is how Pilot acts: "" or drive (real mouse and keyboard),
	// background (accessibility only, never moves the pointer), dryrun
	// (shows what it would do, does nothing) or guide (points only).
	Mode string `json:"mode,omitempty"`
	// Stream runs each tool call as soon as the model has written it,
	// instead of waiting for the whole reply.
	Stream bool `json:"stream,omitempty"`
	// Preferences are lasting things the user told Pilot to remember, like
	// "use Apple Mail for email". They go into every task's instructions.
	Preferences []string `json:"preferences,omitempty"`
}

// PilotRecipe is a saved Pilot task.
type PilotRecipe struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Task string `json:"task"`
}

// SearchConfig holds the Brave Search API key. Like endpoint keys, it lives
// in the Keychain (account apikey:brave-search), not in settings.json.
type SearchConfig struct {
	BraveKey           string `json:"braveKey,omitempty"`
	BraveKeyInKeychain bool   `json:"braveKeyInKeychain,omitempty"`
}

// CodingConfig is for coding agents (Claude Code, Codex) run by Owlbright.
type CodingConfig struct {
	// Folders are the projects agents may work in. The phone can only pick
	// from these.
	Folders []string `json:"folders,omitempty"`
	// AutoEdits lets agents change files inside the project without asking.
	// Commands still ask.
	AutoEdits bool `json:"autoEdits,omitempty"`
}
