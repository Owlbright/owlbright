export interface Endpoint {
  id: string;
  name: string;
  baseUrl: string;
  apiKey: string;
  model: string;
  managed: boolean;
  contextTokens: number;
  kind: "ds4" | "lmstudio" | "ollama" | "openai" | "anthropic" | "claude-code" | "codex";
  autoStart: boolean;
  keyInKeychain?: boolean;
}

// isCLI is true for the Claude Code and Codex command line tools, which run
// on the user's own plan.
export function isCLI(ep: Pick<Endpoint, "kind">): boolean {
  return ep.kind === "claude-code" || ep.kind === "codex";
}

// cloudCompany names who receives what is sent to a cloud endpoint.
export function cloudCompany(ep: Pick<Endpoint, "kind">): string {
  return ep.kind === "anthropic" || ep.kind === "claude-code" ? "Anthropic" : "OpenAI";
}

// CLIStatus mirrors the Go CLIStatus: whether a CLI is installed and signed in.
export interface CLIStatus {
  kind: string;
  installed: boolean;
  path: string;
  signedIn: boolean;
  checked: boolean;
  detail: string;
  install: string;
  signIn: string;
}

// isCloud matches the Go side: Claude, OpenAI's own API, or the Claude Code
// and Codex CLIs.
export function isCloud(ep: Pick<Endpoint, "kind" | "baseUrl">): boolean {
  if (ep.kind === "anthropic" || isCLI(ep)) return true;
  try {
    return new URL(ep.baseUrl).hostname.toLowerCase() === "api.openai.com";
  } catch {
    return false;
  }
}

export interface Params {
  temperature?: number;
  maxTokens?: number;
  thinking?: "" | "on" | "off";
}

export interface VoiceConfig {
  whisperModel: string;
  language: string;
  sayVoice: string;
  sayRate: number;
}

export interface PairedDevice {
  id: string;
  name: string;
  tokenHash: string;
  createdAt: number;
  lastSeen: number;
  push?: { endpoint: string; p256dh: string; auth: string };
}

export interface PhoneConfig {
  enabled: boolean;
  allowPilot?: boolean;
  allowCoding?: boolean;
  port: number;
  devices: PairedDevice[];
  https?: boolean;
}

export interface Schedule {
  id: string;
  name: string;
  enabled: boolean;
  prompt: string;
  endpointId: string;
  model: string;
  projectId?: string;
  kind: "daily" | "interval" | "folder";
  time: string;
  days: number[];
  intervalMinutes: number;
  folder: string;
  notify: boolean;
  action?: "" | "pilot";
}

export interface ScheduleInfo {
  id: string;
  lastRun: number;
  lastStatus: string;
  nextRun?: number;
  running: boolean;
}

export interface TestSuite {
  id: string;
  name: string;
  prompts: string[];
}

export interface TestTarget {
  endpointId: string;
  model: string;
  label: string;
}

export interface TestResult {
  target: number;
  prompt: number;
  answer: string;
  stats?: Stats;
  error?: string;
  rating: number;
}

export interface TestRun {
  id: string;
  suiteName: string;
  prompts: string[];
  targets: TestTarget[];
  results: TestResult[];
  status: "running" | "done" | "stopped";
  current?: string;
  unload: boolean;
  thinking?: string;
  createdAt: number;
  finishedAt?: number;
}

export interface TestRunSummary {
  id: string;
  suiteName: string;
  models: number;
  prompts: number;
  status: string;
  createdAt: number;
}

export interface Source {
  path: string;
  name: string;
  startLine: number;
  endLine: number;
  text?: string;
  score?: number;
}

export interface IndexStatus {
  files: number;
  chunks: number;
  embedded: number;
  skipped: number;
  truncated: boolean;
  updatedAt: number;
  error?: string;
}

export interface ChunkText {
  id: string;
  text: string;
}

export interface EmbedderStatus {
  ready: boolean;
  model: string;
  downloading: boolean;
  done: number;
  total: number;
  error?: string;
}

export interface LoadedModel {
  source: "ds4" | "lmstudio" | "ollama";
  endpointId: string;
  name: string;
  id: string;
  bytes: number;
  canUnload: boolean;
  note?: string;
}

export interface MemoryStatus {
  totalBytes: number;
  usedBytes: number;
  availableBytes: number;
  pressure: "normal" | "warning" | "critical" | "unknown";
  models: LoadedModel[];
  error?: string;
}

export interface FitCheck {
  fits: boolean;
  loaded: boolean;
  needBytes: number;
  availableBytes: number;
  others: LoadedModel[];
  message?: string;
}

export interface InstalledModel {
  source: "ds4" | "lmstudio" | "ollama";
  endpointId: string;
  name: string;
  id: string;
  path: string;
  bytes: number;
  format?: string;
  active?: boolean;
}

export interface LibraryInfo {
  models: InstalledModel[];
  diskFree: number;
  diskTotal: number;
  notes: string[];
  lmDir: string;
}

export interface HFRepo {
  id: string;
  downloads: number;
  likes: number;
  updated: string;
}

export interface HFFile {
  name: string;
  files: string[];
  bytes: number;
  quant?: string;
}

export interface PilotSmallModel {
  name: string;
  model: string;
  engine: string;
  sizeGB: number;
  installed: boolean;
  inUse: boolean;
  problem?: string;
  needsEngine: boolean;
  canInstall: boolean;
}

export interface DownloadJob {
  id: string;
  target: "lmstudio" | "ollama" | "ds4";
  name: string;
  done: number;
  total: number;
  status: "downloading" | "done" | "error" | "cancelled";
  message?: string;
}

export interface VoiceStatus {
  whisperPath: string;
  brewPath: string;
  model: string;
  modelReady: boolean;
  ready: boolean;
  models: string[];
  busy?: string;
  done: number;
  total: number;
  error?: string;
  // The speech model that suits this Mac.
  recommended?: string;
}

export interface RunResult {
  stdout: string;
  stderr: string;
  exitCode: number;
  durationMs: number;
  timedOut: boolean;
  truncated: boolean;
  files: string[];
  folder: string;
}

export interface PhoneStatus {
  running: boolean;
  url: string;
  nameUrl?: string;
  error?: string;
  devices: PairedDevice[];
  pairCode?: string;
  pairEnds?: number;
  https?: boolean;
  httpsError?: string;
}

export interface ServerConfig {
  ds4Dir: string;
  port: number;
  ctx: number;
  autoStart: boolean;
  extraArgs: string;
  idleMinutes: number;
}

export interface APIConfig {
  enabled: boolean;
  port: number;
  token: string;
  mcpEnabled: boolean;
  allowTools: boolean;
  allowPilot?: boolean;
}

export interface APIStatus {
  running: boolean;
  url: string;
  error?: string;
}

export interface Prompt {
  id: string;
  name: string;
  title: string;
  body: string;
}

export interface Project {
  id: string;
  name: string;
  instructions: string;
  files: Attachment[];
  folders: string[];
  createdAt: number;
  updatedAt: number;
}

export interface StorageStatus {
  encrypted: boolean;
  error?: string;
  dataDir: string;
}

export interface Settings {
  endpoints: Endpoint[];
  activeEndpoint: string;
  activeModel: string;
  server: ServerConfig;
  systemPrompt: string;
  temperature: number;
  mcpServers: MCPServer[];
  toolsEnabled: boolean;
  prompts: Prompt[];
  api: APIConfig;
  modelParams: Record<string, Params>;
  autoTitle: boolean;
  voice: VoiceConfig;
  phone: PhoneConfig;
  coding?: CodingConfig;
  schedules: Schedule[];
  testSuites: TestSuite[];
  mediaEnabled: boolean;
  search: { braveKey?: string; braveKeyInKeychain?: boolean };
  pilot: PilotConfig;
  theme?: Theme;
  language?: string;
  showAdvanced?: boolean;
  setupDone?: boolean;
  openAtLogin?: boolean;
  noUpdateCheck?: boolean;
  version: number;
}

export interface PilotConfig {
  enabled: boolean;
  endpointId: string;
  model: string;
  maxSteps: number;
  screenshots: "auto" | "always" | "never";
  askBefore: "risky" | "every";
  thinking: "off" | "on";
  fastModel: string;
  handsFree: boolean;
  showMarker: boolean;
  neverApps?: string[];
  readAloud?: boolean;
  recipes?: PilotRecipe[];
  // Click finder: a small vision model that finds described controls.
  groundEndpointId?: string;
  groundModel?: string;
  // Seconds before an unanswered approval is skipped; 0 or missing waits.
  approvalTimeoutSec?: number;
  // Apps Pilot never sees (names or bundle IDs), and private mode's one app.
  hiddenApps?: string[];
  privateApp?: string;
  // Turns off the careful whisper pass over spoken tasks.
  noWhisperPass?: boolean;
  // "" (drive) | background | dryrun | guide
  mode?: PilotMode;
  stream?: boolean;
  preferences?: string[];
  live?: LiveConfig;
}

export type PilotMode = "" | "background" | "dryrun" | "guide";

export interface PilotTarget {
  role: string;
  label: string;
}

export interface PilotAction {
  tool: string;
  args: Record<string, unknown>;
  target?: PilotTarget;
  from?: PilotTarget;
  to?: PilotTarget;
  app?: string;
  desc: string;
  expect?: string;
}

export interface PilotWorkflow {
  id: string;
  name: string;
  task: string;
  created: number;
  steps: PilotAction[];
  placeholders: string[];
}

// Live mode: a realtime model hears you and sees the screen while it works.
export interface LiveConfig {
  provider: "" | "gemini" | "openai";
  model: string;
  idleMinutes: number;
}

export interface LiveState {
  on: boolean;
  provider: "gemini" | "openai";
  model: string;
  // Where the key comes from: Live's own saved key, an endpoint's key, or none.
  keySource: "" | "saved" | "endpoint";
  error: string;
}

export interface PilotRecipe {
  id: string;
  name: string;
  task: string;
}

export interface PilotRun {
  id: string;
  task: string;
  started: number;
  ms: number;
  outcome: "done" | "error" | "stopped";
  result: string;
  model: string;
  asked: number;
  steps: { text: string; ms?: number }[];
  actions?: PilotAction[];
  timings?: unknown[];
  mode?: string;
}

export interface PilotEvalTask {
  id: string;
  name: string;
  task: string;
}

export interface PilotEvalResult {
  id: string;
  name: string;
  passed: boolean;
  ms: number;
  steps: number;
  asked: number;
  outcome: string;
  note: string;
}

export interface PilotEvalRun {
  id: string;
  started: number;
  model: string;
  results: PilotEvalResult[];
  passed: number;
  total: number;
  medianMs: number;
  running: boolean;
}

export interface SetupEngine {
  id: string;
  name: string;
  kind: string;
  installed: boolean;
  running: boolean;
}

export interface SetupModel {
  endpointId: string;
  engine: string;
  model: string;
  name: string;
  vision: boolean;
  sizeBytes: number;
  note: string;
}

export interface SetupStatus {
  ramBytes: number;
  engines: SetupEngine[];
  models: SetupModel[];
  recommended: number;
  advice: string;
  accessibility: boolean;
  screen: boolean;
  pilotReady: boolean;
}

export interface PilotEvent {
  kind: "start" | "step" | "status" | "ask" | "question" | "redirect" | "done" | "error" | "stopped" | "result";
  text: string;
  step?: number;
  action?: string;
  time: number;
  ms?: number;
}

export interface PilotState {
  enabled: boolean;
  ready: boolean;
  building: boolean;
  accessibility: boolean;
  screen: boolean;
  running: boolean;
  task: string;
  waiting: "" | "approve" | "question";
  prompt: string;
  askApp?: string;
  axPane?: string;
  listening: boolean;
  error: string;
  log: PilotEvent[];
}

export interface MCPServer {
  id: string;
  name: string;
  enabled: boolean;
  transport: "stdio" | "http";
  command: string;
  args: string[] | null;
  env: Record<string, string> | null;
  cwd: string;
  url: string;
  headers: Record<string, string> | null;
  autoApprove: boolean;
  allowedTools: string[] | null;
  disabledTools: string[] | null;
}

export interface MCPToolInfo {
  name: string;
  description: string;
  disabled: boolean;
}

export interface MCPServerStatus {
  id: string;
  state: "off" | "connecting" | "connected" | "error";
  message: string;
  protocol?: string;
  tools: MCPToolInfo[] | null;
}

export type ToolStatus = "pending" | "awaiting_approval" | "running" | "done" | "error" | "denied" | "cancelled";

export interface ToolCall {
  id: string;
  name: string;
  server?: string;
  tool?: string;
  arguments: string;
  result?: string;
  isError?: boolean;
  status: ToolStatus;
  progress?: string;
  media?: MediaFile[];
}

export interface MediaFile {
  kind: "image" | "video";
  name: string;
}

export interface Segment {
  content: string;
  reasoning?: string;
  toolCalls?: ToolCall[];
}

export interface ToolEvent {
  streamId: string;
  call: ToolCall;
}

export interface Attachment {
  name: string;
  content: string; // text, or a data: URL for images
  size: number;
  kind?: "image";
  mimeType?: string;
}

export interface Stats {
  ttftMs: number;
  completionTokens: number;
  promptTokens?: number;
  tokensPerSec: number;
  estimated?: boolean;
  trimmed?: number;
}

export interface Message {
  id: string;
  role: "user" | "assistant";
  content: string;
  reasoning?: string;
  attachments?: Attachment[];
  model?: string;
  error?: string;
  segments?: Segment[];
  parentId?: string;
  compareGroup?: string;
  stats?: Stats;
  sources?: Source[];
  createdAt: number;
}

export interface Conversation {
  id: string;
  title: string;
  endpointId: string;
  model: string;
  projectId?: string;
  leafId?: string;
  params?: Params;
  titleSet?: boolean;
  createdAt: number;
  updatedAt: number;
  messages: Message[];
}

export interface ConversationSummary {
  id: string;
  title: string;
  updatedAt: number;
  projectId?: string;
  snippet?: string;
}

export interface ChatRequest {
  streamId: string;
  endpointId: string;
  model: string;
  projectId?: string;
  messages: Message[];
  params?: Params;
  sources?: Source[];
}

export type ServerState = "stopped" | "starting" | "ready" | "external" | "error";

export interface ServerStatus {
  state: ServerState;
  message: string;
  pid: number;
  port: number;
  logPath: string;
  since: number;
}

export interface DeltaEvent {
  streamId: string;
  content?: string;
  reasoning?: string;
}

export interface DoneEvent {
  streamId: string;
  error?: string;
  stopped?: boolean;
  finishReason?: string;
  model?: string;
  stats?: Stats;
}

export interface StatusEvent {
  streamId: string;
  text: string;
}

export type Theme = "dark" | "light" | "auto";

export interface UpdateInfo {
  current: string;
  latest: string;
  available: boolean;
  url: string;
  command: string; // empty when not installed with Homebrew
  download?: string;
  error?: string;
}

export interface CodingConfig {
  folders?: string[];
  autoEdits?: boolean;
}

export interface CodingEntry {
  kind: "user" | "text" | "tool" | "ask" | "answer" | "error" | "done";
  text: string;
  detail?: string;
  at: number;
}

export interface CodingAsk {
  id: string;
  kind: "command" | "edit" | "tool" | "question" | "permission";
  title: string;
  detail?: string;
  options?: string[];
  session: boolean;
}

export interface CodingSession {
  id: string;
  agent: string;
  folder: string;
  title: string;
  status: "starting" | "working" | "waiting" | "idle" | "stopped" | "error";
  source: string;
  error?: string;
  started: number;
  updated: number;
  log: CodingEntry[];
  ask?: CodingAsk;
}
