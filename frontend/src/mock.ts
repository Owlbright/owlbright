// In-browser stand-in for the Go backend, used only by `npm run dev` outside
// Wails. It keeps data in memory and fakes a streamed reply.
import type { ChatRequest, Conversation, LiveState, MCPServer, MCPServerStatus, PilotConfig, PilotEvent, PilotState, PilotWorkflow, Project, ServerStatus, Settings, Stats, ToolCall } from "./types";

let mockWorkflows: PilotWorkflow[] = [
  { id: "wf1", name: "Weekly report email", task: "Draft the weekly report email to the team", created: Date.now() - 86400_000, placeholders: ["week"],
    steps: [{ tool: "mail_draft", args: { to: "team@example.com", subject: "Weekly report, {week}", body: "Hi all, here is the report for {week}." }, desc: "draft an email to team@example.com" }] },
];
import { smallDone, mockExtra } from "./mockExtra";
import { mockCoding } from "./mockCoding";

type Listener = (d: unknown) => void;
const listeners = new Map<string, Set<Listener>>();

let liveState: LiveState = { on: false, provider: "gemini", model: "gemini-live-1", keySource: "", error: "" };
let pilotState: PilotState = {
  enabled: true, ready: true, building: false, accessibility: true, screen: false, running: false,
  task: "", waiting: "", prompt: "", listening: false, error: "", log: [],
};

export const mockEvents = {
  on(name: string, cb: Listener) {
    if (!listeners.has(name)) listeners.set(name, new Set());
    listeners.get(name)!.add(cb);
    return () => listeners.get(name)?.delete(cb);
  },
  emit(name: string, d: unknown) {
    listeners.get(name)?.forEach((cb) => cb(d));
  },
};

let settings: Settings = {
  endpoints: [
    { id: "ds4", name: "DeepSeek V4 Flash (ds4)", baseUrl: "http://127.0.0.1:8585/v1", apiKey: "", model: "", managed: true, contextTokens: 32768, kind: "ds4", autoStart: false },
    { id: "lmstudio", name: "LM Studio", baseUrl: "http://127.0.0.1:1234/v1", apiKey: "", model: "", managed: false, contextTokens: 32768, kind: "lmstudio", autoStart: true },
    { id: "ollama", name: "Ollama", baseUrl: "http://127.0.0.1:11434/v1", apiKey: "", model: "", managed: false, contextTokens: 32768, kind: "ollama", autoStart: true },
  ],
  activeEndpoint: "ds4",
  activeModel: "",
  server: { ds4Dir: "~/ds4", port: 8585, ctx: 32768, autoStart: false, extraArgs: "", idleMinutes: 30 },
  prompts: [
    { id: "p1", name: "summarize", title: "Summarize", body: "Summarize the following in 5 bullet points, then give a one-sentence takeaway:\n\n" },
    { id: "p2", name: "review-code", title: "Review code", body: "Review this code. List bugs first, then risky patterns, then style issues:\n\n" },
    { id: "p3", name: "explain", title: "Explain simply", body: "Explain this in plain language:\n\n" },
  ],
  api: { enabled: false, port: 8686, token: "owl_example_token_for_the_browser_mock", mcpEnabled: true, allowTools: false, allowPilot: false },
  systemPrompt: "",
  temperature: 0,
  modelParams: {},
  autoTitle: true,
  voice: { whisperModel: "base", language: "auto", sayVoice: "Kokoro Heart (American, female)", sayRate: 0 },
  phone: { enabled: false, port: 8687, devices: [] },
  coding: { folders: ["/Users/me/Projects/shop", "/Users/me/Projects/api"] },
  schedules: [],
  testSuites: [{ id: "suite-default", name: "Everyday mix", prompts: ["Explain the difference between a mutex and a channel in Go.", "Write a polite two-sentence email declining a meeting.", "A train leaves at 14:35 and arrives at 18:10. How long is the trip?"] }],
  theme: "dark",
  showAdvanced: false,
  setupDone: false,
  openAtLogin: false,
  version: 9,
  mediaEnabled: true,
  search: {},
  pilot: { enabled: true, endpointId: "lmstudio", model: "qwen3.8-27b", maxSteps: 200, screenshots: "auto", askBefore: "risky", thinking: "off", fastModel: "auto", handsFree: true, showMarker: true, readAloud: false, recipes: [], neverApps: ["1Password", "Bitwarden", "Passwords", "Keychain Access"], hiddenApps: ["Messages"], privateApp: "", approvalTimeoutSec: 0, groundModel: "", noWhisperPass: false, mode: "", stream: true, preferences: ["Use Apple Mail for email"] },
  toolsEnabled: true,
  mcpServers: [
    { id: "builtin-web-search", name: "Web search", enabled: true, transport: "stdio", command: "uvx", args: ["duckduckgo-mcp-server"], env: {}, cwd: "", url: "", headers: {}, autoApprove: false, allowedTools: [], disabledTools: [] },
    { id: "builtin-fetch", name: "Fetch web pages", enabled: true, transport: "stdio", command: "uvx", args: ["--python", "3.12", "mcp-server-fetch"], env: {}, cwd: "", url: "", headers: {}, autoApprove: false, allowedTools: [], disabledTools: [] },
    { id: "fs", name: "filesystem", enabled: true, transport: "stdio", command: "npx", args: ["-y", "@modelcontextprotocol/server-filesystem", "~/Documents"], env: null, cwd: "", url: "", headers: null, autoApprove: false, allowedTools: [], disabledTools: [] },
    { id: "gh", name: "github", enabled: false, transport: "http", command: "", args: null, env: null, cwd: "", url: "https://api.githubcopilot.com/mcp/", headers: { Authorization: "Bearer …" }, autoApprove: false, allowedTools: [], disabledTools: [] },
  ],
};

function mcpStatuses(): MCPServerStatus[] {
  return settings.mcpServers.map((s) =>
    s.enabled
      ? {
          id: s.id,
          state: "connected",
          message: "3 tools",
          protocol: "2026-07-28",
          tools: [
            { name: "list_directory", description: "List files in a directory", disabled: false },
            { name: "read_file", description: "Read a text file", disabled: (s.disabledTools ?? []).includes("read_file") },
            { name: "write_file", description: "Create or overwrite a file", disabled: (s.disabledTools ?? []).includes("write_file") },
          ],
        }
      : { id: s.id, state: "off", message: "", tools: null },
  );
}
const approvals = new Map<string, (d: string) => void>();

const convs = new Map<string, Conversation>();
const projects = new Map<string, Project>();
let encrypted = true;
function mockStats(chars: number): Stats {
  const tokens = Math.round(chars / 3.5);
  return { ttftMs: 820, completionTokens: tokens, promptTokens: 1840 + tokens, tokensPerSec: 38.4, estimated: false };
}

// ?demo in the URL fills the sidebar with sample chats and shows Pilot as set
// up, for screenshots of the interface.
const demoAnswer = `Here's a plan for a relaxed weekend in Lisbon.

**Saturday**
- Morning: walk up through **Alfama** to the Miradouro de Santa Luzia before it gets busy.
- Lunch: grilled sardines near the Feira da Ladra market (Tuesdays and Saturdays).
- Afternoon: tram 28 to **Estrela**, then the Basilica and the garden across the road.
- Evening: dinner in **Bairro Alto**, then a fado house in Alfama.

**Sunday**
- Morning: train from Cais do Sodré to **Belém** (about 10 minutes) for the tower and pastéis de Belém.
- Afternoon: the MAAT riverside walk back toward the city.

| | Saturday | Sunday |
|---|---|---|
| Walking | about 9 km | about 6 km |
| Transport | tram 28 | train, then walk |

Want me to turn this into a note, or put the fado booking on your calendar?`;
const demo = typeof location !== "undefined" && new URLSearchParams(location.search).has("demo");
if (demo) {
  settings = { ...settings, setupDone: true, activeEndpoint: "lmstudio", activeModel: "qwen3.8-27b" };
  pilotState = { ...pilotState, screen: true };
  const now = Date.now();
  const day = 86_400_000;
  const chats: Array<[string, string, number]> = [
    ["c-lisbon", "Weekend in Lisbon", now - 600_000],
    ["c-budget", "Household budget 2027", now - 3 * 3600_000],
    ["c-review", "Review my cover letter", now - day],
    ["c-go", "Go: retry with backoff", now - 2 * day],
    ["c-garden", "Spring vegetable garden plan", now - 4 * day],
    ["c-recipe", "Weeknight dinners for four", now - 6 * day],
  ];
  for (const [id, title, at] of chats) {
    const isMain = id === "c-lisbon";
    convs.set(id, {
      id, title, endpointId: "lmstudio", model: "qwen3.8-27b", createdAt: at, updatedAt: at,
      messages: [
        { id: id + "-u", role: "user", content: isMain ? "Plan a relaxed weekend in Lisbon for two. We like walking, food and music." : title, createdAt: at },
        { id: id + "-a", role: "assistant", content: isMain ? demoAnswer : "Sure, here's a start.", parentId: id + "-u", model: "qwen3.8-27b", createdAt: at + 1, stats: isMain ? { ...mockStats(demoAnswer.length), tokensPerSec: 41.2, ttftMs: 610 } : undefined },
      ],
      leafId: id + "-a",
    } as Conversation);
  }
}
let status: ServerStatus = { state: "starting", message: "Loading the model (mock).", pid: 4242, port: 8585, logPath: "", since: Date.now() / 1000 };
setTimeout(() => {
  status = { ...status, state: "ready", message: "Running on port 8585 (mock)." };
  mockEvents.emit("server:status", status);
}, 2500);

const timers = new Map<string, number>();

const SAMPLE = `Here's a quick example in **Go**:

\`\`\`go
package main

import "fmt"

func main() {
    fmt.Println("hello from ds4")
}
\`\`\`

| Model | Active params |
|---|---|
| DeepSeek V4 Flash | 13B |
| GLM-5.3-Flash | 18B |

Anything else?`;

function streamText(streamId: string, text: string, done: () => void, speed = 25) {
  const parts = text.match(/[\s\S]{1,6}/g) ?? [];
  let i = 0;
  const t = window.setInterval(() => {
    if (i >= parts.length) {
      window.clearInterval(t);
      timers.delete(streamId);
      done();
      return;
    }
    mockEvents.emit("chat:delta", { streamId, content: parts[i++] });
  }, speed);
  timers.set(streamId, t);
}

function mockToolFlow(streamId: string) {
  mockEvents.emit("chat:delta", { streamId, reasoning: "I should list the folder first, then read the notes file." });
  streamText(streamId, "I'll check what's in your Documents folder.", () => {
    const call: ToolCall = { id: "call_1", name: "filesystem__list_directory", server: "filesystem", tool: "list_directory", arguments: '{"path":"~/Documents"}', status: "awaiting_approval" };
    mockEvents.emit("chat:tool", { streamId, call });
    approvals.set(call.id, (d) => {
      if (d === "deny") {
        mockEvents.emit("chat:tool", { streamId, call: { ...call, status: "denied", result: "The user declined this tool call." } });
        mockEvents.emit("chat:segment", { streamId });
        streamText(streamId, "No problem, I won't look at the folder.", () => mockEvents.emit("chat:done", { streamId, finishReason: "stop" }));
        return;
      }
      mockEvents.emit("chat:tool", { streamId, call: { ...call, status: "running" } });
      setTimeout(() => {
        mockEvents.emit("chat:tool", { streamId, call: { ...call, status: "done", result: "[FILE] budget-2027.xlsx\n[FILE] notes.md\n[DIR] taxes\n[DIR] mba" } });
        mockEvents.emit("chat:segment", { streamId });
        streamText(
          streamId,
          "Your **Documents** folder has:\n\n- `budget-2027.xlsx`\n- `notes.md`\n- two folders: `taxes` and `mba`\n\nWant me to open `notes.md`?",
          () => mockEvents.emit("chat:done", { streamId, finishReason: "stop", model: "deepseek-v4-flash", stats: mockStats(400) }),
        );
      }, 700);
    });
  });
}

function mockImageFlow(streamId: string) {
  streamText(streamId, "Here's a first take.", () => {
    const call: ToolCall = { id: "call_img", name: "create_image", server: "Owlbright", tool: "create_image", arguments: '{"prompt":"a round purple owl reading by lamplight, cozy, painterly","aspect":"landscape"}', status: "running", progress: "Creating the image: getting ready (the first run downloads the model)…" };
    mockEvents.emit("chat:tool", { streamId, call });
    setTimeout(() => mockEvents.emit("chat:tool", { streamId, call: { ...call, progress: "Creating the image: 56%|█████▌    | 5/9 [00:06<00:04]" } }), 500);
    setTimeout(() => {
      mockEvents.emit("chat:tool", { streamId, call: { ...call, status: "done", progress: "", result: "Created the image img-demo.png (1216x832, seed 42). It is shown to the user.", media: [{ kind: "image", name: "img-demo.png" }] } });
      mockEvents.emit("chat:segment", { streamId });
      streamText(streamId, "A purple owl reading by lamplight. Want it wider, or turned into a short video?", () => mockEvents.emit("chat:done", { streamId, finishReason: "stop", model: "deepseek-v4-flash", stats: mockStats(300) }));
    }, 1300);
  });
}

export async function mockBackend(method: string, args: unknown[]): Promise<unknown> {
  switch (method) {
    case "TestBraveKey":
      return "The key works.";
    case "AppVersion":
      return "0.1.0";
    case "OpenUpdatePage":
      return null;
    case "CheckForUpdate":
      return { current: "0.1.0", latest: "0.2.0", available: true, url: "https://github.com/Owlbright/owlbright/releases/tag/v0.2.0", command: "", download: "https://github.com/Owlbright/owlbright/releases/latest/download/Owlbright.dmg" };
    case "CLIModelStatus":
      return args[0] === "codex"
        ? { kind: "codex", installed: false, path: "", signedIn: false, checked: false, detail: "Not installed.", install: "npm install -g @openai/codex", signIn: "codex login" }
        : { kind: "claude-code", installed: true, path: "/Users/you/.local/bin/claude", signedIn: true, checked: true, detail: "Signed in with a Claude plan.", install: "curl -fsSL https://claude.ai/install.sh | bash", signIn: "claude  (then type /login)" };
    case "Edition":
      return { video: true, duckDuckGo: true };
    case "Voices":
      return ["Kokoro Heart (American, female)", "Kokoro Michael (American, male)", "Kokoro Emma (British, female)", "Samantha (en_US)", "Daniel (en_GB)"];
    case "SystemLanguage":
      return new URLSearchParams(location.search).get("lang") || (navigator.language || "en").slice(0, 2);
    case "GetSettings":
      return structuredClone(settings);
    case "SaveSettings":
      settings = { ...structuredClone(args[0] as Settings), phone: { ...(args[0] as Settings).phone, devices: settings.phone.devices } };
      setTimeout(() => mockEvents.emit("mcp:status", mcpStatuses()), 300);
      return structuredClone(settings);
    case "MCPStatus":
      return mcpStatuses();
    case "ReconnectMCP":
      setTimeout(() => mockEvents.emit("mcp:status", mcpStatuses()), 300);
      return;
    case "SetupStatus":
      // ?fresh in the address previews a brand-new Mac: no engines, no models.
      if (location.search.includes("fresh"))
        return {
          ramBytes: 16 * 2 ** 30, accessibility: false, screen: false, pilotReady: false, advice: "",
          engines: [
            { id: "lmstudio", name: "LM Studio", kind: "lmstudio", installed: smallDone, running: smallDone },
            { id: "ollama", name: "Ollama", kind: "ollama", installed: false, running: false },
          ],
          models: smallDone ? [{ endpointId: "lmstudio", engine: "LM Studio", model: "qwen/qwen3-vl-4b", name: "Qwen3-VL 4B", vision: true, sizeBytes: 3 * 2 ** 30, note: "" }] : [],
          recommended: smallDone ? 0 : -1,
        };
      return {
        ramBytes: 128 * 2 ** 30, accessibility: true, screen: false, pilotReady: true, advice: "",
        engines: [
          { id: "lmstudio", name: "LM Studio", kind: "lmstudio", installed: true, running: true },
          { id: "ds4", name: "ds4 (DeepSeek V4 Flash)", kind: "ds4", installed: true, running: false },
          { id: "ollama", name: "Ollama", kind: "ollama", installed: false, running: false },
        ],
        models: [
          { endpointId: "lmstudio", engine: "LM Studio", model: "qwen3.8-27b", name: "Qwen3.8 27B", vision: true, sizeBytes: 17 * 2 ** 30, note: "Sees images, so it can also run Pilot." },
          { endpointId: "ds4", engine: "ds4 (DeepSeek V4 Flash)", model: "", name: "DeepSeek V4 Flash", vision: false, sizeBytes: 81 * 2 ** 30, note: "Strong at writing and code. Text only, so it can't run Pilot. Slow to start." },
        ],
        recommended: 0,
      };
    case "FinishSetup":
      settings = { ...settings, setupDone: true, ...(args[0] ? { activeEndpoint: String(args[0]), activeModel: String(args[1]) } : {}) };
      return structuredClone(settings);
    case "PilotHistory":
      return [
        { id: "h1", task: "Make a shopping list for tacos in Notes", started: Date.now() - 3600_000, ms: 14200, outcome: "done", result: "Made a note called Taco night with 8 items.", model: "qwen3.8-27b", asked: 0, steps: [{ text: "Open Notes", ms: 400 }, { text: "Make a note “Taco night”", ms: 2100 }],
          actions: [{ tool: "open_app", args: { name: "Notes" }, desc: "open Notes" }, { tool: "new_note", args: { title: "Taco night", body: "Tortillas, beans, salsa" }, desc: "make a note “Taco night”" }],
          timings: [{ step: 1, observeMs: 120, firstTokenMs: 380, modelMs: 900, firstActionMs: 420, actionDoneMs: 1100, tools: ["open_app"], streamed: true }] },
        { id: "h2", task: "Reply to Dana that Thursday works", started: Date.now() - 86400_000, ms: 31000, outcome: "stopped", result: "Stopped.", model: "qwen3.8-27b", asked: 1, steps: [{ text: "Open Mail", ms: 500 }, { text: "click Reply", ms: 3200 }] },
      ];
    case "ClearPilotHistory":
      return;
    case "PilotSetMode":
      settings = { ...settings, pilot: { ...settings.pilot, mode: String(args[0] ?? "") as PilotConfig["mode"] } };
      mockEvents.emit("settings:changed", structuredClone(settings));
      return;
    case "PilotForget":
      settings = { ...settings, pilot: { ...settings.pilot, preferences: (settings.pilot.preferences ?? []).filter((p) => p !== args[0]) } };
      return structuredClone(settings);
    case "PilotTimings":
      return "step\tobserve\tfirst token\tmodel\tfirst action\tactions done\ttools\n1\t120 ms\t380 ms\t900 ms\t420 ms\t1100 ms\topen_app (streamed)";
    case "PilotWorkflows":
      return structuredClone(mockWorkflows);
    case "PilotSaveWorkflow": {
      const wf: PilotWorkflow = { id: "wf" + Date.now(), name: String(args[1]), task: "Make a shopping list for tacos in Notes", created: Date.now(), placeholders: [],
        steps: [{ tool: "open_app", args: { name: "Notes" }, desc: "open Notes" }, { tool: "new_note", args: { title: "Taco night", body: "Tortillas, beans, salsa" }, desc: "make a note “Taco night”" }] };
      mockWorkflows = [...mockWorkflows, wf];
      return structuredClone(wf);
    }
    case "PilotUpdateWorkflow": {
      const wf = args[0] as PilotWorkflow;
      const ph = new Set<string>();
      for (const st of wf.steps) for (const m of JSON.stringify(st.args).matchAll(/\{([A-Za-z][\w ]{0,30})\}/g)) ph.add(m[1]);
      const saved = { ...wf, placeholders: [...ph] };
      mockWorkflows = mockWorkflows.map((w) => (w.id === wf.id ? saved : w));
      return structuredClone(saved);
    }
    case "PilotDeleteWorkflow":
      mockWorkflows = mockWorkflows.filter((w) => w.id !== args[0]);
      return;
    case "PilotRunWorkflow":
      return;
    case "PilotEvalTasks":
      return [
        { id: "calc-open", name: "Open an app", task: "Open Calculator" },
        { id: "note-new", name: "Make a note", task: "Make a note in Notes titled \"Owlbright test shopping\"" },
        { id: "file-rename", name: "Rename a file", task: "In Finder, rename draft.txt to final.txt" },
      ];
    case "PilotEvalRuns":
      return [{ id: "20261226-101500", started: Date.now() - 7200_000, model: "qwen3.8-27b", passed: 2, total: 3, medianMs: 9100, running: false,
        results: [
          { id: "calc-open", name: "Open an app", passed: true, ms: 1200, steps: 1, asked: 0, outcome: "done", note: "Calculator running: true" },
          { id: "note-new", name: "Make a note", passed: true, ms: 9100, steps: 3, asked: 0, outcome: "done", note: "tortillas, salsa, limes" },
          { id: "file-rename", name: "Rename a file", passed: false, ms: 42000, steps: 14, asked: 0, outcome: "done", note: "final.txt is missing" },
        ] }];
    case "RunPilotEval":
    case "StopPilotEval":
      return;
    case "PilotStatus":
    case "PilotRecheck":
    case "PilotPermissions":
      return structuredClone(pilotState);
    case "PilotSay":
      pilotState = { ...pilotState, log: [...pilotState.log, { kind: "redirect", text: "Got it: " + String(args[0]), time: Date.now() }] };
      setTimeout(() => mockEvents.emit("pilot:state", structuredClone(pilotState)), 50);
      return;
    case "PilotShowMe":
    case "PilotRun": {
      const task = String(args[0]);
      pilotState = { ...pilotState, running: true, task, error: "", log: [{ kind: "start", text: "Working on: " + task, time: Date.now() }] };
      const steps: PilotEvent[] = [
        { kind: "step", step: 1, action: "open_app", text: "open Notes", time: 0 },
        { kind: "step", step: 2, action: "press_key", text: "press cmd+n in Notes", time: 0 },
        { kind: "step", step: 3, action: "type_text", text: "type “Taco night: tortillas, beef, salsa, limes…” in Notes", time: 0 },
        { kind: "ask", step: 4, action: "click", text: "Allow: click button “Share” in Notes?", time: 0 },
      ];
      steps.forEach((ev, i) =>
        setTimeout(() => {
          pilotState = { ...pilotState, log: [...pilotState.log, { ...ev, time: Date.now() }] };
          if (ev.kind === "ask") pilotState = { ...pilotState, waiting: "approve", prompt: ev.text };
          mockEvents.emit("pilot:state", structuredClone(pilotState));
        }, (demo ? 1300 : 400) * (i + 1)),
      );
      return;
    }
    case "LiveStatus":
      return structuredClone(liveState);
    case "SetLiveKey":
      liveState = { ...liveState, keySource: args[1] ? "saved" : "" };
      return;
    case "LiveStart":
    case "LiveStop":
      liveState = { ...liveState, on: method === "LiveStart" };
      setTimeout(() => mockEvents.emit("live:state", structuredClone(liveState)), 50);
      return;
    case "PilotAnswer":
    case "PilotStop":
      pilotState = {
        ...pilotState, running: false, waiting: "", prompt: "",
        log: [...pilotState.log, method === "PilotStop" ? { kind: "stopped", text: "Stopped.", time: Date.now() } : { kind: "done", text: "Made a note called Taco night with 8 items.", time: Date.now() }],
      };
      setTimeout(() => mockEvents.emit("pilot:state", structuredClone(pilotState)), 50);
      return;
    case "MediaLog":
      return "$ uvx --python 3.12 --from mflux==0.25.0 mflux-generate-z-image-turbo -q 8 --prompt \"a red fox\"\n100%|██████████| 9/9";
    case "RevealMedia":
      return;
    case "HasUV":
      return true;
    case "InstallUV":
      return "uv is already installed.";
    case "MCPLog":
      return "$ npx -y @modelcontextprotocol/server-filesystem ~/Documents\nSecure MCP Filesystem Server running on stdio";
    case "ParseMCPConfig": {
      const j = JSON.parse(String(args[0]));
      const root = j.mcpServers ?? j.servers ?? j;
      return Object.entries(root).map(([name, c]) => {
        const v = c as { command?: string; args?: string[]; env?: Record<string, string>; url?: string; headers?: Record<string, string> };
        return { id: name + "-" + Date.now(), name, enabled: true, transport: v.url ? "http" : "stdio", command: v.command ?? "", args: v.args ?? [], env: v.env ?? null, cwd: "", url: v.url ?? "", headers: v.headers ?? null, autoApprove: false, allowedTools: [], disabledTools: [] } as MCPServer;
      });
    }
    case "ResolveToolCall": {
      const f = approvals.get(String(args[1]));
      approvals.delete(String(args[1]));
      f?.(String(args[2]));
      return;
    }
    case "ListConversations": {
      const q = String(args[0] ?? "").toLowerCase();
      const pid = String(args[1] ?? "");
      return [...convs.values()]
        .filter((c) => !pid || c.projectId === pid)
        .filter((c) => !q || c.title.toLowerCase().includes(q) || c.messages.some((m) => m.content.toLowerCase().includes(q)))
        .sort((a, b) => b.updatedAt - a.updatedAt)
        .map((c) => ({ id: c.id, title: c.title, updatedAt: c.updatedAt, projectId: c.projectId }));
    }
    case "ListProjects":
      return [...projects.values()].sort((a, b) => a.name.localeCompare(b.name));
    case "SaveProject": {
      const p = structuredClone(args[0] as Project);
      if (!p.name.trim()) throw new Error("give the project a name");
      if (!p.id) p.id = "proj-" + Date.now();
      projects.set(p.id, p);
      return p;
    }
    case "DeleteProject":
      projects.delete(String(args[0]));
      for (const c of convs.values()) if (c.projectId === args[0]) c.projectId = undefined;
      return;
    case "StorageStatus":
      return { encrypted, dataDir: "~/Library/Application Support/Owlbright" };
    case "SetEncryption":
      encrypted = Boolean(args[0]);
      return { encrypted, dataDir: "~/Library/Application Support/Owlbright" };
    case "ImportChats":
      convs.set("chatgpt-1", { id: "chatgpt-1", title: "Imported: trip to Seville", endpointId: "ds4", model: "", createdAt: Date.now() - 86400000 * 40, updatedAt: Date.now() - 86400000 * 40, messages: [
        { id: "i1", role: "user", content: "Where should I go in Spain?", createdAt: 1 },
        { id: "i2", role: "assistant", content: "Try Seville.", parentId: "i1", model: "gpt-5", createdAt: 2 },
      ], leafId: "i2" });
      return "Imported 1 chats from ChatGPT.";
    case "SaveTextFile":
      return "/Users/you/Downloads/" + String(args[0]);
    case "APIStatus":
      return settings.api.enabled ? { running: true, url: "http://127.0.0.1:" + settings.api.port } : { running: false, url: "" };
    case "RegenerateAPIToken":
      settings.api.token = "owl_" + Math.random().toString(16).slice(2).padEnd(48, "0");
      return structuredClone(settings);
    case "GetConversation":
      return structuredClone(convs.get(String(args[0])));
    case "SaveConversation": {
      const c = args[0] as Conversation;
      convs.set(c.id, structuredClone(c));
      return;
    }
    case "DeleteConversation":
      convs.delete(String(args[0]));
      return;
    case "ListModels":
      if (String(args[0]).startsWith("claude")) return ["claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5"];
      return args[0] === "ds4" ? ["deepseek-v4-flash"] : ["qwen4-35b-a3b", "gpt-oss-120b"];
    case "StartChat": {
      const r = args[0] as ChatRequest;
      const lastUser = r.messages[r.messages.length - 1]?.content ?? "";
      if (demo && r.endpointId !== "ds4") {
        streamText(r.streamId, demoAnswer, () => mockEvents.emit("chat:done", { streamId: r.streamId, finishReason: "stop", model: r.model || "qwen3.8-27b", stats: { ...mockStats(demoAnswer.length), tokensPerSec: 41.2, ttftMs: 610 } }), 30);
        return;
      }
      if (r.endpointId !== "ds4") {
        const reply = `**${r.model || r.endpointId}** here. A different take: keep it short, test it on one real task, and compare the answers side by side.`;
        streamText(r.streamId, reply, () => mockEvents.emit("chat:done", { streamId: r.streamId, finishReason: "stop", model: r.model || r.endpointId, stats: { ...mockStats(reply.length), tokensPerSec: 92.7, ttftMs: 240 } }), 18);
        return;
      }
      const special = specialReply(lastUser, r);
      if (special) {
        streamText(r.streamId, special, () => mockEvents.emit("chat:done", { streamId: r.streamId, finishReason: "stop", model: "deepseek-v4-flash", stats: mockStats(special.length) }), 8);
        return;
      }
      if (settings.toolsEnabled && settings.mediaEnabled && /\b(image|picture|draw|photo)\b/i.test(lastUser)) {
        mockImageFlow(r.streamId);
        return;
      }
      if (settings.toolsEnabled && /file|folder|document/i.test(lastUser)) {
        mockToolFlow(r.streamId);
        return;
      }
      const parts = SAMPLE.match(/[\s\S]{1,6}/g) ?? [];
      let i = 0;
      mockEvents.emit("chat:delta", { streamId: r.streamId, reasoning: "The user wants an example. I'll show a short Go program and a table." });
      const t = window.setInterval(() => {
        if (i >= parts.length) {
          window.clearInterval(t);
          timers.delete(r.streamId);
          mockEvents.emit("chat:done", { streamId: r.streamId, finishReason: "stop", model: "deepseek-v4-flash", stats: mockStats(SAMPLE.length) });
          return;
        }
        mockEvents.emit("chat:delta", { streamId: r.streamId, content: parts[i++] });
      }, 25);
      timers.set(r.streamId, t);
      return;
    }
    case "StopChat": {
      const id = String(args[0]);
      const t = timers.get(id);
      if (t) {
        window.clearInterval(t);
        timers.delete(id);
        mockEvents.emit("chat:done", { streamId: id, stopped: true });
      }
      return;
    }
    case "GetServerStatus":
      return status;
    case "FindDs4Folder":
      await new Promise((r) => setTimeout(r, 400));
      return "~/research/ds4";
    case "StartServer":
      status = { ...status, state: "starting", message: "Loading the model (mock)." };
      mockEvents.emit("server:status", status);
      setTimeout(() => {
        status = { ...status, state: "ready", message: "Running on port 8585 (mock)." };
        mockEvents.emit("server:status", status);
      }, 1500);
      return;
    case "StopServer":
      status = { ...status, state: "stopped", message: "Server stopped." };
      mockEvents.emit("server:status", status);
      return;
    case "ServerLog":
      return "$ ~/ds4/ds4-server --ctx 32768 --port 8585\n(mock log)";
    case "DataDir":
      return "~/Library/Application Support/Owlbright";
  }
  const coding = await mockCoding(method, args, () => settings, (s) => (settings = s));
  if (coding !== undefined) return coding === null ? undefined : coding;
  const extra = await mockExtra(method, args, () => settings, (s) => (settings = s), convs, projects);
  if (extra !== undefined) return extra === null ? undefined : extra;
  throw new Error(`mock: unknown method ${method}`);
}

// Replies that exercise code preview, running and sources.
function specialReply(text: string, r: ChatRequest): string {
  if (/python/i.test(text)) return "Here's a quick script:\n\n```python\nimport math\nprint('area', round(math.pi * 2 ** 2, 2))\n```\n\nRun it to see the result.";
  if (/html|page/i.test(text)) return "A small page:\n\n```html\n<!doctype html><html><body style=\"font-family:sans-serif\"><h1>Hello</h1><button onclick=\"this.textContent='Clicked'\">Click me</button></body></html>\n```";
  if (/diagram|flow/i.test(text)) return "The flow:\n\n```mermaid\ngraph LR\n  A[Phone] -->|Tailscale| B(Mac)\n  B --> C{Model}\n```";
  if (r.sources?.length) return `Based on **${r.sources[0].name}** (lines ${r.sources[0].startLine}-${r.sources[0].endLine}), tokens are checked by \`ValidateToken\`.`;
  return "";
}
