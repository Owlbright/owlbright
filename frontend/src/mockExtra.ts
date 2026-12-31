// Mock implementations of the newer backend methods, for `npm run dev`.
import type {

  Conversation,
  DownloadJob,
  InstalledModel,
  LoadedModel,
  PhoneStatus,
  Project,
  ScheduleInfo,
  Settings,
  Source,
  TestRun,
  TestTarget,
} from "./types";

export let smallDone = false;
import { mockEvents } from "./mock";

const GB = 1 << 30;
let loaded: LoadedModel[] = [
  { source: "ds4", endpointId: "ds4", name: "DeepSeek V4 Flash (ds4)", id: "ds4", bytes: 81 * GB, canUnload: true },
  { source: "lmstudio", endpointId: "lmstudio", name: "Qwen4 35B A3B", id: "qwen4-35b-a3b", bytes: 21 * GB, canUnload: true },
];
let installed: InstalledModel[] = [
  { source: "ds4", endpointId: "ds4", name: "DeepSeek-V4-Flash-Q2.gguf", id: "DeepSeek-V4-Flash-Q2.gguf", path: "~/research/ds4/gguf/DeepSeek-V4-Flash-Q2.gguf", bytes: 81 * GB, format: "gguf", active: true },
  { source: "lmstudio", endpointId: "lmstudio", name: "qwen/Qwen4-35B-A3B-GGUF", id: "Qwen4-35B-A3B-GGUF", path: "~/.lmstudio/models/qwen/Qwen4-35B-A3B-GGUF", bytes: 21 * GB, format: "gguf" },
  { source: "ollama", endpointId: "ollama", name: "llama3.3:8b", id: "llama3.3:8b", path: "", bytes: 5 * GB },
];
const jobs = new Map<string, DownloadJob>();
const index = new Map<string, { files: number; chunks: number; embedded: number }>();
const runs = new Map<string, TestRun>();
let embedderReady = false;
let voiceReady = false;
let phone: PhoneStatus = { running: false, url: "", devices: [] };
const schedInfo = new Map<string, ScheduleInfo>();

const FAKE_FILES: Source[] = [
  { path: "~/Projects/acme-api/auth/token.go", name: "token.go", startLine: 1, endLine: 42, text: "// ValidateToken checks the JWT signature and expiry.\nfunc ValidateToken(tok string) error {" },
  { path: "~/Projects/acme-api/README.md", name: "README.md", startLine: 10, endLine: 30, text: "Acme API serves orders and invoices. Billing is monthly." },
  { path: "~/Projects/acme-api/billing/invoice.go", name: "invoice.go", startLine: 5, endLine: 60, text: "// Invoices are generated on the first of the month." },
];

export async function mockExtra(
  method: string,
  args: unknown[],
  getSettings: () => Settings,
  setSettings: (s: Settings) => void,
  convs: Map<string, Conversation>,
  projects: Map<string, Project>,
): Promise<unknown | undefined> {
  const settings = getSettings();
  switch (method) {
    case "Memory": {
      const used = loaded.reduce((s, m) => s + m.bytes, 0) + 9 * GB;
      return { totalBytes: 128 * GB, usedBytes: used, availableBytes: 128 * GB - used, pressure: used > 110 * GB ? "warning" : "normal", models: loaded };
    }
    case "CheckFit": {
      const [ep, model] = args as [string, string];
      const isLoaded = loaded.some((m) => m.endpointId === ep && (ep === "ds4" || !model || m.id === model));
      if (isLoaded) return { fits: true, loaded: true, needBytes: 0, availableBytes: 0, others: [] };
      const need = model.includes("120b") ? 70 * GB : 12 * GB;
      const used = loaded.reduce((s, m) => s + m.bytes, 0) + 9 * GB;
      const avail = 128 * GB - used;
      return {
        fits: need <= avail,
        loaded: false,
        needBytes: need,
        availableBytes: avail,
        others: loaded.filter((m) => m.endpointId !== ep),
        message: need > avail ? `${model || ep} needs about ${Math.round(need / GB)} GB, but only about ${Math.round(avail / GB)} GB is free.` : undefined,
      };
    }
    case "UnloadModel": {
      const [src, , id] = args as string[];
      loaded = loaded.filter((m) => !(m.source === src && m.id === id));
      return null;
    }
    case "GenerateTitle": {
      const q = String(args[2]);
      await new Promise((r) => setTimeout(r, 300));
      return q.split(/\s+/).slice(0, 4).map((w) => w[0]?.toUpperCase() + w.slice(1)).join(" ").replace(/[?.!]/g, "");
    }
    // ---- folders ----
    case "ChooseFolder":
      return "~/Projects/acme-api";
    case "IndexProject": {
      const st = { files: 128, chunks: 412, embedded: index.get(String(args[0]))?.embedded ?? 0 };
      index.set(String(args[0]), st);
      return { ...st, skipped: 3, truncated: false, updatedAt: Date.now() };
    }
    case "IndexStatus": {
      const st = index.get(String(args[0])) ?? { files: 0, chunks: 0, embedded: 0 };
      return { ...st, skipped: 0, truncated: false, updatedAt: st.files ? Date.now() : 0 };
    }
    case "IndexPending": {
      const st = index.get(String(args[0]));
      if (!st) return [];
      const n = Math.min(Number(args[2]) || 32, st.chunks - st.embedded);
      return Array.from({ length: n }, (_, i) => ({ id: `c${st.embedded + i}`, text: "chunk text " + i }));
    }
    case "IndexStoreVectors": {
      const st = index.get(String(args[0]))!;
      st.embedded += (args[2] as unknown[]).length;
      return { ...st, skipped: 3, truncated: false, updatedAt: Date.now() };
    }
    case "SearchProject": {
      const q = String(args[1]).toLowerCase();
      const hits = FAKE_FILES.filter((f) => q.split(/\W+/).some((w) => w.length > 2 && (f.text ?? "").toLowerCase().includes(w)));
      return hits.length ? hits : FAKE_FILES.slice(0, 2);
    }
    case "OpenSource":
    case "RevealPath":
      return null;
    case "EmbedderStatus":
      return { ready: embedderReady, model: "Xenova/all-MiniLM-L6-v2", downloading: false, done: 0, total: 0 };
    case "DownloadEmbedder": {
      let done = 0;
      const total = 23 * 1024 * 1024;
      const t = setInterval(() => {
        done += total / 5;
        if (done >= total) {
          clearInterval(t);
          embedderReady = true;
          mockEvents.emit("embedder:progress", { ready: true, model: "Xenova/all-MiniLM-L6-v2", downloading: false, done: total, total });
          return;
        }
        mockEvents.emit("embedder:progress", { ready: false, model: "Xenova/all-MiniLM-L6-v2", downloading: true, done, total });
      }, 200);
      return null;
    }
    // ---- library ----
    case "Library":
      return { models: installed, diskFree: 612 * GB, diskTotal: 2000 * GB, notes: [], lmDir: "~/.lmstudio/models" };
    case "DeleteModel": {
      const m = args[0] as InstalledModel;
      installed = installed.filter((x) => !(x.source === m.source && x.name === m.name));
      return null;
    }
    case "SearchHF":
      return [
        { id: "unsloth/Qwen4-35B-A3B-GGUF", downloads: 812345, likes: 920, updated: "2026-11-20" },
        { id: "bartowski/GLM-5.3-Flash-GGUF", downloads: 401200, likes: 410, updated: "2026-12-02" },
      ];
    case "HFFiles":
      return [
        { name: "Qwen4-35B-A3B-Q4_K_M.gguf", files: ["Qwen4-35B-A3B-Q4_K_M.gguf"], bytes: 21 * GB, quant: "Q4_K_M" },
        { name: "Qwen4-35B-A3B-Q8_0.gguf", files: ["Qwen4-35B-A3B-Q8_0-00001-of-00002.gguf", "Qwen4-35B-A3B-Q8_0-00002-of-00002.gguf"], bytes: 37 * GB, quant: "Q8_0" },
      ];
    case "DownloadHF":
    case "PullOllama":
    case "DownloadDs4": {
      const id = "job-" + Date.now();
      const name = method === "DownloadHF" ? String(args[0]) : String(args[method === "PullOllama" ? 1 : 0]);
      const total = method === "DownloadHF" ? (args[1] as { bytes: number }).bytes : 5 * GB;
      const job: DownloadJob = { id, target: method === "DownloadHF" ? "lmstudio" : method === "PullOllama" ? "ollama" : "ds4", name, done: 0, total, status: "downloading" };
      jobs.set(id, job);
      const t = setInterval(() => {
        job.done = Math.min(total, job.done + total / 8);
        if (job.done >= total) {
          job.status = "done";
          clearInterval(t);
        }
        mockEvents.emit("library:job", { ...job });
      }, 300);
      return id;
    }
    case "DownloadJobs":
      return [...jobs.values()];
    case "PilotSmallModelStatus":
      return { name: "Qwen3-VL 4B", model: "qwen/qwen3-vl-4b", engine: "lmstudio", sizeGB: 3, installed: smallDone, inUse: smallDone, needsEngine: !smallDone, canInstall: true };
    case "InstallSmallModel":
    case "InstallPilotSmallModel": {
      const id = "small-" + Date.now();
      const job = { id, target: "lmstudio", name: "Qwen3-VL 4B", done: 0, total: 3e9, status: "downloading", message: "" };
      jobs.set(id, job as never);
      const t = setInterval(() => {
        job.done = Math.min(job.total, job.done + 6e8);
        job.message = job.done < 1.3e9 ? "Installing LM Studio, the free app that runs models on your Mac…" : "";
        if (job.done >= job.total) {
          job.status = "done";
          smallDone = true;
          clearInterval(t);
        }
        mockEvents.emit("library:job", { ...job });
      }, 300);
      return id;
    }
    case "CancelDownload": {
      const j = jobs.get(String(args[0]));
      if (j) {
        j.status = "cancelled";
        mockEvents.emit("library:job", { ...j });
      }
      return null;
    }
    // ---- voice ----
    case "VoiceStatus":
      return { whisperPath: voiceReady ? "/opt/homebrew/bin/whisper-cli" : "", brewPath: "/opt/homebrew/bin/brew", model: settings.voice.whisperModel, modelReady: voiceReady, ready: voiceReady, models: ["base", "base.en", "large-v3-turbo-q5_0", "small", "small.en", "tiny"], done: 0, total: 0, recommended: "large-v3-turbo-q5_0" };
    case "SetupVoice": {
      const steps = ["Installing whisper.cpp with Homebrew…", "Downloading the base speech model…"];
      steps.forEach((b, i) => setTimeout(() => mockEvents.emit("voice:status", { whisperPath: "", brewPath: "/opt/homebrew/bin/brew", model: "base", modelReady: false, ready: false, models: [], busy: b, done: i, total: 2 }), 300 * (i + 1)));
      setTimeout(() => {
        voiceReady = true;
        mockEvents.emit("voice:status", { whisperPath: "/opt/homebrew/bin/whisper-cli", brewPath: "/opt/homebrew/bin/brew", model: "base", modelReady: true, ready: true, models: ["base"], done: 0, total: 0 });
      }, 1000);
      return null;
    }
    case "Transcribe":
    case "StopRecording":
      return "What does the billing worker do?";
    case "StartRecording":
    case "CancelRecording":
      return null;
    case "Voices":
      return ["Samantha (en_US)", "Daniel (en_GB)", "Thomas (fr_FR)", "Amélie (fr_CA)"];
    case "Speak":
      setTimeout(() => mockEvents.emit("voice:spoken", null), 1500);
      return null;
    case "StopSpeaking":
      mockEvents.emit("voice:spoken", null);
      return null;
    // ---- code ----
    case "RunCode": {
      await new Promise((r) => setTimeout(r, 500));
      const code = String(args[1]);
      if (code.includes("raise")) return { stdout: "", stderr: "Traceback (most recent call last):\n  ValueError: boom", exitCode: 1, durationMs: 120, timedOut: false, truncated: false, files: [], folder: "/tmp/run-1" };
      return { stdout: "area 12.57\n", stderr: "", exitCode: 0, durationMs: 84, timedOut: false, truncated: false, files: [], folder: "~/Library/Application Support/Owlbright/sandbox/run-1" };
    }
    // ---- tests ----
    case "RunTests": {
      const [suiteId, targets, unload, thinking] = args as [string, TestTarget[], boolean, string];
      const suite = settings.testSuites.find((s) => s.id === suiteId)!;
      const run: TestRun = { id: "run-" + Date.now(), suiteName: suite.name, prompts: suite.prompts, targets, results: [], status: "running", unload, thinking, createdAt: Date.now() };
      runs.set(run.id, run);
      let ti = 0;
      let pi = 0;
      const t = setInterval(() => {
        if (run.status !== "running") {
          clearInterval(t);
          return;
        }
        run.current = `${targets[ti].label} · prompt ${pi + 1} of ${suite.prompts.length}`;
        const fast = ti % 2 === 1;
        run.results.push({ target: ti, prompt: pi, answer: `Answer from ${targets[ti].label} to: ${suite.prompts[pi]}\n\nThis is a **mock** answer.`, rating: 0, stats: { ttftMs: fast ? 210 : 830, completionTokens: 120 + pi * 10, tokensPerSec: fast ? 91.2 : 37.8 } });
        pi++;
        if (pi >= suite.prompts.length) {
          pi = 0;
          ti++;
        }
        if (ti >= targets.length) {
          run.status = "done";
          run.current = "";
          run.finishedAt = Date.now();
          clearInterval(t);
        }
        mockEvents.emit("tests:progress", structuredClone(run));
      }, 250);
      return run.id;
    }
    case "StopTests": {
      const r = runs.get(String(args[0]));
      if (r) {
        r.status = "stopped";
        mockEvents.emit("tests:progress", structuredClone(r));
      }
      return null;
    }
    case "ListTestRuns":
      return [...runs.values()].map((r) => ({ id: r.id, suiteName: r.suiteName, models: r.targets.length, prompts: r.prompts.length, status: r.status, createdAt: r.createdAt })).reverse();
    case "GetTestRun":
      return structuredClone(runs.get(String(args[0])));
    case "RateTestResult": {
      const [id, target, prompt, rating] = args as [string, number, number, number];
      const r = runs.get(id)!;
      r.results.forEach((x) => {
        if (x.target === target && x.prompt === prompt) x.rating = rating;
      });
      return structuredClone(r);
    }
    case "DeleteTestRun":
      runs.delete(String(args[0]));
      return null;
    // ---- schedules ----
    case "ScheduleInfo":
      return settings.schedules.map((s) => schedInfo.get(s.id) ?? { id: s.id, lastRun: 0, lastStatus: "", nextRun: s.enabled && s.kind === "daily" ? Date.now() + 3600_000 * 10 : undefined, running: false });
    case "RunScheduleNow": {
      const id = String(args[0]);
      const sc = settings.schedules.find((s) => s.id === id)!;
      schedInfo.set(id, { id, lastRun: 0, lastStatus: "", running: true });
      mockEvents.emit("schedules:changed", null);
      setTimeout(() => {
        const cid = "sched-" + Date.now();
        convs.set(cid, { id: cid, title: `${sc.name} · now`, titleSet: true, endpointId: "ds4", model: "", createdAt: Date.now(), updatedAt: Date.now(), leafId: "a", projectId: sc.projectId, messages: [
          { id: "u", role: "user", content: sc.prompt, createdAt: Date.now() },
          { id: "a", role: "assistant", content: "Here is your scheduled answer.", parentId: "u", createdAt: Date.now() },
        ] });
        schedInfo.set(id, { id, lastRun: Date.now(), lastStatus: "ok", running: false });
        mockEvents.emit("schedules:changed", null);
        mockEvents.emit("conversations:changed", cid);
      }, 600);
      return null;
    }
    // ---- phone ----
    case "PhoneStatus":
      phone = settings.phone.enabled
        ? { ...phone, running: true, url: "http://100.101.102.103:" + settings.phone.port, nameUrl: "http://my-mac.tail1234.ts.net:" + settings.phone.port, devices: settings.phone.devices }
        : { running: false, url: "", devices: settings.phone.devices };
      return phone;
    case "StartPairing":
      phone = { ...phone, pairCode: "482915", pairEnds: Date.now() + 5 * 60_000 };
      setTimeout(() => {
        const st = getSettings();
        setSettings({ ...st, phone: { ...st.phone, devices: [...st.phone.devices, { id: "dev-1", name: "Sam's iPhone", tokenHash: "x", createdAt: Date.now(), lastSeen: Date.now() }] } });
        phone = { ...phone, pairCode: undefined };
        mockEvents.emit("settings:changed", getSettings());
      }, 4000);
      return phone;
    case "RemoveDevice": {
      const st = getSettings();
      setSettings({ ...st, phone: { ...st.phone, devices: st.phone.devices.filter((d) => d.id !== args[0]) } });
      return structuredClone(getSettings());
    }
  }
  void projects;
  return undefined;
}
