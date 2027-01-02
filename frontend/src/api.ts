import type {
  CLIStatus,
  ChatRequest,
  ChunkText,
  DownloadJob,
  PilotSmallModel,
  EmbedderStatus,
  FitCheck,
  HFFile,
  HFRepo,
  IndexStatus,
  InstalledModel,
  LibraryInfo,
  MemoryStatus,
  PhoneStatus,
  PilotState,
  PilotRun,
  PilotWorkflow,
  PilotEvalTask,
  PilotEvalRun,
  LiveState,
  SetupStatus,
  RunResult,
  ScheduleInfo,
  Source,
  TestRun,
  TestRunSummary,
  TestTarget,
  VoiceStatus,
  Conversation,
  ConversationSummary,
  APIStatus,
  MCPServer,
  MCPServerStatus,
  Project,
  ServerStatus,
  Settings,
  StorageStatus,
  UpdateInfo,
  CodingSession,
} from "./types";
import { mockBackend, mockEvents } from "./mock";

// Wails injects window.go (bound Go methods) and window.runtime (events).
// When the page runs in a normal browser (npm run dev), a mock backend is used
// so the UI can be worked on without the Go side.
declare global {
  interface Window {
    go?: { main?: { App?: Record<string, (...args: unknown[]) => Promise<unknown>> } };
    runtime?: {
      EventsOn: (name: string, cb: (...data: unknown[]) => void) => (() => void) | void;
      EventsOff: (name: string) => void;
    };
  }
}

export const inWails = () => !!window.go?.main?.App;

function call<T>(method: string, ...args: unknown[]): Promise<T> {
  const app = window.go?.main?.App;
  if (app && typeof app[method] === "function") {
    return app[method](...args) as Promise<T>;
  }
  return mockBackend(method, args) as Promise<T>;
}

export const api = {
  getSettings: () => call<Settings>("GetSettings"),
  systemLanguage: () => call<string>("SystemLanguage"),
  saveSettings: (s: Settings) => call<Settings>("SaveSettings", s),
  listConversations: (q: string, projectId = "") => call<ConversationSummary[]>("ListConversations", q, projectId),
  getConversation: (id: string) => call<Conversation>("GetConversation", id),
  saveConversation: (c: Conversation) => call<void>("SaveConversation", c),
  deleteConversation: (id: string) => call<void>("DeleteConversation", id),
  listModels: (endpointId: string) => call<string[]>("ListModels", endpointId),
  startChat: (r: ChatRequest) => call<void>("StartChat", r),
  stopChat: (streamId: string) => call<void>("StopChat", streamId),
  serverStatus: () => call<ServerStatus>("GetServerStatus"),
  startServer: () => call<void>("StartServer"),
  findDs4Folder: () => call<string>("FindDs4Folder"),
  stopServer: () => call<void>("StopServer"),
  serverLog: () => call<string>("ServerLog"),
  dataDir: () => call<string>("DataDir"),
  resolveToolCall: (streamId: string, callId: string, decision: "allow" | "always" | "deny") =>
    call<void>("ResolveToolCall", streamId, callId, decision),
  mcpStatus: () => call<MCPServerStatus[]>("MCPStatus"),
  reconnectMCP: (id: string) => call<void>("ReconnectMCP", id),
  mcpLog: (id: string) => call<string>("MCPLog", id),
  hasUV: () => call<boolean>("HasUV"),
  installUV: () => call<string>("InstallUV"),
  testBraveKey: (key: string) => call<string>("TestBraveKey", key),
  cliModelStatus: (kind: string) => call<CLIStatus>("CLIModelStatus", kind),
  edition: () => call<{ video: boolean; duckDuckGo: boolean }>("Edition"),
  appVersion: () => call<string>("AppVersion"),
  checkForUpdate: () => call<UpdateInfo>("CheckForUpdate"),
  openUpdatePage: (url: string) => call<void>("OpenUpdatePage", url),
  mediaLog: () => call<string>("MediaLog"),
  revealMedia: (name: string) => call<void>("RevealMedia", name),
  pilotStatus: () => call<PilotState>("PilotStatus"),
  pilotRun: (task: string) => call<void>("PilotRun", task),
  pilotStop: () => call<void>("PilotStop"),
  pilotShowMe: (task: string) => call<void>("PilotShowMe", task),
  pilotSay: (text: string) => call<void>("PilotSay", text),
  pilotAnswer: (answer: string) => call<void>("PilotAnswer", answer),
  pilotPermissions: () => call<PilotState>("PilotPermissions"),
  pilotRecheck: () => call<PilotState>("PilotRecheck"),
  pilotHistory: () => call<PilotRun[]>("PilotHistory"),
  pilotSetMode: (mode: string) => call<void>("PilotSetMode", mode),
  pilotForget: (pref: string) => call<Settings>("PilotForget", pref),
  pilotTimings: (runId: string) => call<string>("PilotTimings", runId),
  pilotWorkflows: () => call<PilotWorkflow[]>("PilotWorkflows"),
  pilotSaveWorkflow: (runId: string, name: string) => call<PilotWorkflow>("PilotSaveWorkflow", runId, name),
  pilotUpdateWorkflow: (wf: PilotWorkflow) => call<PilotWorkflow>("PilotUpdateWorkflow", wf),
  pilotDeleteWorkflow: (id: string) => call<void>("PilotDeleteWorkflow", id),
  pilotRunWorkflow: (id: string, values: Record<string, string>) => call<void>("PilotRunWorkflow", id, values),
  clearPilotHistory: () => call<void>("ClearPilotHistory"),
  pilotEvalTasks: () => call<PilotEvalTask[]>("PilotEvalTasks"),
  runPilotEval: (ids: string[]) => call<void>("RunPilotEval", ids),
  stopPilotEval: () => call<void>("StopPilotEval"),
  pilotEvalRuns: () => call<PilotEvalRun[]>("PilotEvalRuns"),
  liveStatus: () => call<LiveState>("LiveStatus"),
  liveStart: () => call<void>("LiveStart"),
  liveStop: () => call<void>("LiveStop"),
  setLiveKey: (provider: string, key: string) => call<void>("SetLiveKey", provider, key),
  setupStatus: () => call<SetupStatus>("SetupStatus"),
  finishSetup: (endpointId: string, model: string) => call<Settings>("FinishSetup", endpointId, model),
  parseMCPConfig: (text: string) => call<MCPServer[]>("ParseMCPConfig", text),
  listProjects: () => call<Project[]>("ListProjects"),
  saveProject: (p: Project) => call<Project>("SaveProject", p),
  deleteProject: (id: string) => call<void>("DeleteProject", id),
  storageStatus: () => call<StorageStatus>("StorageStatus"),
  setEncryption: (on: boolean) => call<StorageStatus>("SetEncryption", on),
  importChats: () => call<string>("ImportChats"),
  saveTextFile: (name: string, content: string) => call<string>("SaveTextFile", name, content),
  apiStatus: () => call<APIStatus>("APIStatus"),
  regenerateAPIToken: () => call<Settings>("RegenerateAPIToken"),
  // memory
  memory: () => call<MemoryStatus>("Memory"),
  checkFit: (endpointId: string, model: string) => call<FitCheck>("CheckFit", endpointId, model),
  unloadModel: (source: string, endpointId: string, id: string) => call<void>("UnloadModel", source, endpointId, id),
  // titles
  generateTitle: (endpointId: string, model: string, question: string, answer: string) =>
    call<string>("GenerateTitle", endpointId, model, question, answer),
  // folders
  chooseFolder: () => call<string>("ChooseFolder"),
  codingAgents: () => call<string[] | null>("CodingAgents").then((x) => x ?? []),
  codingSessions: () => call<CodingSession[] | null>("CodingSessions").then((x) => x ?? []),
  codingSession: (id: string) => call<CodingSession>("CodingSession", id),
  startCoding: (agent: string, folder: string, prompt: string) => call<CodingSession>("StartCoding", agent, folder, prompt),
  codingSend: (id: string, text: string) => call<void>("CodingSend", id, text),
  codingAnswer: (id: string, askId: string, decision: string, text: string) => call<void>("CodingAnswer", id, askId, decision, text),
  codingStop: (id: string) => call<void>("CodingStop", id),
  codingEnd: (id: string) => call<void>("CodingEnd", id),
  codingRemove: (id: string) => call<void>("CodingRemove", id),
  addCodingFolder: () => call<string>("AddCodingFolder"),
  removeCodingFolder: (p: string) => call<void>("RemoveCodingFolder", p),
  codingToolModels: () => call<string[] | null>("CodingToolModels").then((x) => x ?? []),
  indexProject: (id: string) => call<IndexStatus>("IndexProject", id),
  indexStatus: (id: string) => call<IndexStatus>("IndexStatus", id),
  indexPending: (id: string, model: string, max: number) => call<ChunkText[]>("IndexPending", id, model, max),
  indexStoreVectors: (id: string, model: string, vecs: { id: string; vector: number[] }[]) =>
    call<IndexStatus>("IndexStoreVectors", id, model, vecs),
  searchProject: (id: string, query: string, vector: number[] | null, k: number) =>
    call<Source[]>("SearchProject", id, query, vector, k),
  openSource: (path: string) => call<void>("OpenSource", path),
  embedderStatus: () => call<EmbedderStatus>("EmbedderStatus"),
  downloadEmbedder: () => call<void>("DownloadEmbedder"),
  // library
  library: () => call<LibraryInfo>("Library"),
  deleteModel: (m: InstalledModel) => call<void>("DeleteModel", m),
  revealPath: (p: string) => call<void>("RevealPath", p),
  searchHF: (q: string) => call<HFRepo[]>("SearchHF", q),
  hfFiles: (repo: string) => call<HFFile[]>("HFFiles", repo),
  downloadHF: (repo: string, f: HFFile) => call<string>("DownloadHF", repo, f),
  pullOllama: (endpointId: string, name: string) => call<string>("PullOllama", endpointId, name),
  downloadDs4: (variant: string) => call<string>("DownloadDs4", variant),
  downloadJobs: () => call<DownloadJob[]>("DownloadJobs"),
  pilotSmallModelStatus: () => call<PilotSmallModel>("PilotSmallModelStatus"),
  installPilotSmallModel: () => call<string>("InstallPilotSmallModel"),
  installSmallModel: () => call<string>("InstallSmallModel"),
  cancelDownload: (id: string) => call<void>("CancelDownload", id),
  // voice
  voiceStatus: () => call<VoiceStatus>("VoiceStatus"),
  setupVoice: () => call<void>("SetupVoice"),
  transcribe: (wavBase64: string) => call<string>("Transcribe", wavBase64),
  startRecording: () => call<void>("StartRecording"),
  stopRecording: () => call<string>("StopRecording"),
  cancelRecording: () => call<void>("CancelRecording"),
  voices: () => call<string[]>("Voices"),
  speak: (text: string) => call<void>("Speak", text),
  stopSpeaking: () => call<void>("StopSpeaking"),
  // code
  runCode: (lang: string, code: string) => call<RunResult>("RunCode", lang, code),
  // tests
  runTests: (suiteId: string, targets: TestTarget[], unload: boolean, thinking: string) =>
    call<string>("RunTests", suiteId, targets, unload, thinking),
  stopTests: (id: string) => call<void>("StopTests", id),
  listTestRuns: () => call<TestRunSummary[]>("ListTestRuns"),
  getTestRun: (id: string) => call<TestRun>("GetTestRun", id),
  rateTestResult: (id: string, target: number, prompt: number, rating: number) =>
    call<TestRun>("RateTestResult", id, target, prompt, rating),
  deleteTestRun: (id: string) => call<void>("DeleteTestRun", id),
  // schedules
  scheduleInfo: () => call<ScheduleInfo[]>("ScheduleInfo"),
  runScheduleNow: (id: string) => call<void>("RunScheduleNow", id),
  // phone
  phoneStatus: () => call<PhoneStatus>("PhoneStatus"),
  startPairing: () => call<PhoneStatus>("StartPairing"),
  removeDevice: (id: string) => call<Settings>("RemoveDevice", id),
};

export function onEvent<T>(name: string, cb: (data: T) => void): () => void {
  if (window.runtime?.EventsOn) {
    const off = window.runtime.EventsOn(name, (d: unknown) => cb(d as T));
    return typeof off === "function" ? off : () => window.runtime?.EventsOff(name);
  }
  return mockEvents.on(name, cb as (d: unknown) => void);
}

export function newId(): string {
  const rand = Math.random().toString(36).slice(2, 10);
  return `${Date.now()}-${rand}`;
}

export function errText(e: unknown): string {
  if (e instanceof Error) return e.message;
  return String(e);
}
