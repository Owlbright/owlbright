import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type {
  Attachment,
  Conversation,
  ConversationSummary,
  DeltaEvent,
  DoneEvent,
  EmbedderStatus,
  FitCheck,
  MCPServerStatus,
  Message,
  Project,
  Params,
  Segment,
  ServerStatus,
  Settings,
  Source,
  StatusEvent,
  ToolEvent,
} from "./types";
import { api, errText, inWails, newId, onEvent } from "./api";
import { UpdateNotice } from "./components/UpdateNotice";
import Sidebar from "./components/Sidebar";
import MessageView, { answerOf, BranchSwitch } from "./components/MessageView";
import Composer, { type ComposerHandle } from "./components/Composer";
import SettingsModal, { type Tab } from "./components/SettingsModal";
import CodingModal from "./components/CodingModal";
import ModelPicker from "./components/ModelPicker";
import ToolsMenu from "./components/ToolsMenu";
import CompareMenu, { targetLabel, type Target } from "./components/CompareMenu";
import ContextMeter from "./components/ContextMeter";
import CommandPalette, { type Command } from "./components/CommandPalette";
import QuickAsk from "./components/QuickAsk";
import ProjectModal, { type IndexInfo } from "./components/ProjectModal";
import MemoryPill, { FitDialog } from "./components/MemoryPill";
import ChatSettings from "./components/ChatSettings";
import LibraryModal from "./components/LibraryModal";
import TestsModal from "./components/TestsModal";
import PilotModal from "./components/PilotModal";
import PreviewPanel, { type PanelItem } from "./components/PreviewPanel";
import { CodeActionsContext, type CodeActions } from "./components/Markdown";
import { embedProject, queryVector } from "./lib/embed";
import { FolderIcon, ImageIcon, PilotIcon } from "./components/Sidebar";
import { normalize, path, options, deepestLeaf, compareSiblings } from "./lib/tree";
import { contextUsed } from "./lib/tokens";
import { toMarkdown, toHTML, safeFileName } from "./lib/export";
import { applyTheme } from "./theme";
import SetupScreen from "./components/SetupScreen";

import { tx } from "./i18n";
interface Stream {
  streamId: string;
  convId: string;
  msgId: string;
}

type Banner = { text: string; kind: "error" | "info" } | null;

// Older messages have no segments; treat their text as one segment.
function withSegments(m: Message): Segment[] {
  if (m.segments?.length) return m.segments;
  return [{ content: m.content, reasoning: m.reasoning }];
}

export default function App() {
  const [settings, setSettings] = useState<Settings | null>(null);
  useEffect(() => {
    if (settings) applyTheme(settings.theme, true);
  }, [settings?.theme]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [activeProject, setActiveProject] = useState<string | null>(null);
  const [list, setList] = useState<ConversationSummary[]>([]);
  const [query, setQuery] = useState("");
  const [convs, setConvs] = useState<Record<string, Conversation>>({});
  const [activeId, setActiveId] = useState<string | null>(null);
  const [streams, setStreams] = useState<Record<string, Stream>>({});
  const [statusLines, setStatusLines] = useState<Record<string, string>>({});
  const [status, setStatus] = useState<ServerStatus | null>(null);
  const [mcp, setMcp] = useState<MCPServerStatus[]>([]);
  const [showSettings, setShowSettings] = useState<Tab | null>(() => (!inWails() && (new URLSearchParams(location.search).get("settings") as Tab)) || null);
  const [projectModal, setProjectModal] = useState<{ project: Project | null } | null>(null);
  const [palette, setPalette] = useState(false);
  const [quick, setQuick] = useState<{ convId: string | null; text: string } | null>(null);
  const [compare, setCompare] = useState<Target | null>(null);
  const [collapsed, setCollapsed] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [dropped, setDropped] = useState<File[]>([]);
  const [refreshKey, setRefreshKey] = useState(0);
  const [banner, setBanner] = useState<Banner>(null);
  const [library, setLibrary] = useState(false);
  const [tests, setTests] = useState(false);
  // In a plain browser, ?coding opens the coding panel and ?settings=<tab> a settings tab (for previews).
  const [coding, setCoding] = useState(() => !inWails() && new URLSearchParams(location.search).has("coding"));
  const [codingAgents, setCodingAgents] = useState<string[]>([]);
  useEffect(() => {
    api.codingAgents().then(setCodingAgents).catch(() => {});
  }, []);
  const [pilot, setPilot] = useState(false);
  const [panel, setPanel] = useState<PanelItem | null>(null);
  const [fit, setFit] = useState<{ fit: FitCheck; resolve: (ok: boolean) => void } | null>(null);
  const [voiceReady, setVoiceReady] = useState(false);
  const [speakingId, setSpeakingId] = useState<string | null>(null);
  const [draftParams, setDraftParams] = useState<Params | undefined>(undefined);
  const [indexInfo, setIndexInfo] = useState<Record<string, IndexInfo>>({});
  const [embedder, setEmbedder] = useState<EmbedderStatus | null>(null);

  const streamsRef = useRef(new Map<string, Stream>());
  const bufs = useRef(new Map<string, { content: string; reasoning: string }>());
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const queryRef = useRef("");
  const projectRef = useRef<string | null>(null);
  const composerRef = useRef<ComposerHandle>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const convsRef = useRef(convs);
  convsRef.current = convs;
  const settingsRef = useRef(settings);
  settingsRef.current = settings;
  const indexedAt = useRef(new Map<string, number>());

  const refreshList = useCallback(() => {
    api.listConversations(queryRef.current, projectRef.current ?? "").then(setList).catch(() => {});
  }, []);
  const refreshProjects = useCallback(() => {
    api.listProjects().then(setProjects).catch(() => {});
  }, []);

  // ---- message updates ----
  function patchMessage(convId: string, msgId: string, fn: (m: Message) => Message) {
    setConvs((prev) => {
      const c = prev[convId];
      if (!c) return prev;
      return { ...prev, [convId]: { ...c, messages: c.messages.map((m) => (m.id === msgId ? fn(m) : m)) } };
    });
  }

  function flushStream(streamId: string) {
    const s = streamsRef.current.get(streamId);
    const b = bufs.current.get(streamId);
    if (!s || !b || (!b.content && !b.reasoning)) return;
    bufs.current.set(streamId, { content: "", reasoning: "" });
    patchMessage(s.convId, s.msgId, (m) => {
      const segs = withSegments(m);
      const last = segs[segs.length - 1];
      return { ...m, segments: [...segs.slice(0, -1), { ...last, content: last.content + b.content, reasoning: (last.reasoning ?? "") + b.reasoning }] };
    });
  }

  function finish(s: Stream, d: Partial<DoneEvent>) {
    flushStream(s.streamId);
    streamsRef.current.delete(s.streamId);
    bufs.current.delete(s.streamId);
    setStreams((prev) => {
      const next = { ...prev };
      delete next[s.streamId];
      return next;
    });
    setStatusLines((prev) => {
      const next = { ...prev };
      delete next[s.msgId];
      return next;
    });
    setConvs((prev) => {
      const c = prev[s.convId];
      if (!c) return prev;
      const updated: Conversation = {
        ...c,
        updatedAt: Date.now(),
        messages: c.messages.map((m) => {
          if (m.id !== s.msgId) return m;
          const segs = withSegments(m)
            .map((g) => ({
              ...g,
              reasoning: g.reasoning || undefined,
              toolCalls: g.toolCalls?.map((tc) =>
                ["pending", "awaiting_approval", "running"].includes(tc.status) ? { ...tc, status: "cancelled" as const } : tc,
              ),
            }))
            .filter((g, i, all) => g.content || g.reasoning || g.toolCalls?.length || i === all.length - 1);
          const content = segs.map((g) => g.content.trim()).filter(Boolean).join("\n\n");
          return { ...m, content, segments: segs, reasoning: undefined, error: d.error || undefined, model: d.model || m.model, stats: d.stats ?? m.stats };
        }),
      };
      api.saveConversation(updated).then(refreshList).catch(() => {});
      return { ...prev, [s.convId]: updated };
    });
    if (!d.error && !d.stopped) setTimeout(() => void maybeTitle(s.convId, s.msgId), 0);
  }

  // maybeTitle asks the model to name a chat after its first answer.
  async function maybeTitle(convId: string, msgId: string) {
    const st = settingsRef.current;
    const c = convsRef.current[convId];
    if (!st?.autoTitle || !c || c.titleSet) return;
    const answers = c.messages.filter((m) => m.role === "assistant");
    const msg = c.messages.find((m) => m.id === msgId);
    const first = answers[0];
    if (!msg || !first || !(first.id === msg.id || (!!first.compareGroup && first.compareGroup === msg.compareGroup))) return;
    const question = c.messages.find((m) => m.id === msg.parentId);
    const answer = answerOf(msg);
    if (!question || !answer) return;
    try {
      const title = await api.generateTitle(c.endpointId, c.model, question.content || question.attachments?.[0]?.name || "", answer);
      const cur = convsRef.current[convId];
      if (title && cur && !cur.titleSet) commit({ ...cur, title, titleSet: true });
    } catch {
      // keep the first-words title
    }
  }

  // ---- startup and events ----
  useEffect(() => {
    api.getSettings().then(setSettings).catch((e) => setBanner({ text: errText(e), kind: "error" }));
    api.serverStatus().then(setStatus).catch(() => {});
    api.mcpStatus().then(setMcp).catch(() => {});
    api.storageStatus().then((s) => s.error && setBanner({ text: "Storage problem: " + s.error, kind: "error" })).catch(() => {});
    refreshList();
    refreshProjects();

    const offs = [
      onEvent<ServerStatus>("server:status", (s) => {
        setStatus(s);
        if (s.state === "ready" || s.state === "external") setRefreshKey((k) => k + 1);
      }),
      onEvent<MCPServerStatus[]>("mcp:status", setMcp),
      onEvent<Settings>("settings:changed", setSettings),
      onEvent<string>("app:quick-ask", (text) => setQuick({ convId: null, text: text ?? "" })),
      onEvent<DeltaEvent>("chat:delta", (d) => {
        const b = bufs.current.get(d.streamId);
        if (!b) return;
        b.content += d.content ?? "";
        b.reasoning += d.reasoning ?? "";
      }),
      onEvent<StatusEvent>("chat:status", (e) => {
        const s = streamsRef.current.get(e.streamId);
        if (!s) return;
        setStatusLines((prev) => {
          const next = { ...prev };
          if (e.text) next[s.msgId] = e.text;
          else delete next[s.msgId];
          return next;
        });
      }),
      onEvent<ToolEvent>("chat:tool", (e) => {
        const s = streamsRef.current.get(e.streamId);
        if (!s) return;
        flushStream(e.streamId);
        patchMessage(s.convId, s.msgId, (m) => {
          const segs = withSegments(m);
          const last = segs[segs.length - 1];
          const calls = last.toolCalls ?? [];
          const i = calls.findIndex((c) => c.id === e.call.id);
          const nextCalls = i >= 0 ? calls.map((c, j) => (j === i ? e.call : c)) : [...calls, e.call];
          return { ...m, segments: [...segs.slice(0, -1), { ...last, toolCalls: nextCalls }] };
        });
      }),
      onEvent<{ streamId: string }>("chat:segment", (e) => {
        const s = streamsRef.current.get(e.streamId);
        if (!s) return;
        flushStream(e.streamId);
        patchMessage(s.convId, s.msgId, (m) => ({ ...m, segments: [...withSegments(m), { content: "", reasoning: "" }] }));
      }),
      onEvent<DoneEvent>("chat:done", (d) => {
        const s = streamsRef.current.get(d.streamId);
        if (s) finish(s, d);
      }),
      onEvent<string>("conversations:changed", (id) => {
        refreshList();
        // A phone or a schedule changed a chat that's open here: reload it.
        if (id && convsRef.current[id] && ![...streamsRef.current.values()].some((x) => x.convId === id)) {
          api.getConversation(id).then((c) => setConvs((prev) => ({ ...prev, [id]: normalize(c) }))).catch(() => {});
        }
      }),
      onEvent<EmbedderStatus>("embedder:progress", (e) => {
        setEmbedder(e);
        if (e.ready) for (const pid of indexedAt.current.keys()) void runIndex(pid);
      }),
      onEvent<{ ready: boolean }>("voice:status", (v) => setVoiceReady(v.ready)),
      onEvent("voice:spoken", () => setSpeakingId(null)),
    ];
    api.voiceStatus().then((v) => setVoiceReady(v.ready)).catch(() => {});
    api.embedderStatus().then(setEmbedder).catch(() => {});
    return () => offs.forEach((off) => off());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    queryRef.current = query;
    projectRef.current = activeProject;
    const t = setTimeout(refreshList, 150);
    return () => clearTimeout(t);
  }, [query, activeProject, refreshList]);

  const anyStreaming = Object.keys(streams).length > 0;
  useEffect(() => {
    if (!anyStreaming) return;
    const t = setInterval(() => streamsRef.current.forEach((_, id) => flushStream(id)), 50);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [anyStreaming]);

  // ---- derived ----
  const active = activeId ? convs[activeId] : null;
  const pathMsgs = useMemo(() => (active ? path(active) : []), [active]);
  const streamingIds = useMemo(() => new Set(Object.values(streams).map((s) => s.msgId)), [streams]);
  const convStreaming = (id: string | null | undefined) => !!id && Object.values(streams).some((s) => s.convId === id);
  const ep = settings?.endpoints.find((e) => e.id === settings.activeEndpoint);
  const projectOf = (id?: string | null) => projects.find((p) => p.id === id) ?? null;
  const currentProject = projectOf(active ? active.projectId : activeProject);

  useEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [active]);

  useEffect(() => {
    const p = currentProject;
    if (!p?.folders?.length) return;
    const last = indexedAt.current.get(p.id) ?? 0;
    if (Date.now() - last > 10 * 60_000) void runIndex(p.id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentProject?.id, currentProject?.folders?.join("|")]);

  // ---- conversation actions ----
  function commit(c: Conversation) {
    setConvs((prev) => ({ ...prev, [c.id]: c }));
    api.saveConversation(c).then(refreshList).catch((e) => setBanner({ text: errText(e), kind: "error" }));
  }

  const loadConv = async (id: string): Promise<Conversation | null> => {
    if (convs[id]) return convs[id];
    try {
      const c = normalize(await api.getConversation(id));
      setConvs((prev) => ({ ...prev, [id]: c }));
      return c;
    } catch (e) {
      setBanner({ text: errText(e), kind: "error" });
      return null;
    }
  };

  const openConv = async (id: string) => {
    if (await loadConv(id)) {
      stick.current = true;
      setActiveId(id);
    }
  };

  const newChat = () => {
    setActiveId(null);
    stick.current = true;
    setTimeout(() => composerRef.current?.focus(), 0);
  };

  const modelLabel = (t: Target) => {
    const e = settings?.endpoints.find((x) => x.id === t.endpointId);
    return t.model || e?.model || e?.name || t.endpointId;
  };

  function startOne(conv: Conversation, history: Message[], msgId: string, t: Target, sources?: Source[]) {
    const s: Stream = { streamId: newId(), convId: conv.id, msgId };
    streamsRef.current.set(s.streamId, s);
    bufs.current.set(s.streamId, { content: "", reasoning: "" });
    setStreams((prev) => ({ ...prev, [s.streamId]: s }));
    api
      .startChat({ streamId: s.streamId, endpointId: t.endpointId, model: t.model, projectId: conv.projectId, messages: history, params: conv.params, sources })
      .catch((e) => finish(s, { error: errText(e) }));
  }

  // reply adds assistant placeholders under `parent` and streams into them.
  function reply(base: Conversation, history: Message[], parentId: string, extra: Message[], targets: Target[], sources?: Source[]) {
    const now = Date.now();
    const group = targets.length > 1 ? newId() : undefined;
    const placeholders: Message[] = targets.map((t, i) => ({
      id: newId(),
      role: "assistant",
      content: "",
      segments: [{ content: "", reasoning: "" }],
      parentId,
      compareGroup: group,
      model: modelLabel(t),
      sources: sources?.length ? sources.map((x) => ({ ...x, text: undefined })) : undefined,
      createdAt: now + i,
    }));
    const conv: Conversation = { ...base, messages: [...base.messages, ...extra, ...placeholders], leafId: placeholders[0].id, updatedAt: now };
    commit(conv);
    stick.current = true;
    placeholders.forEach((p, i) => startOne(conv, history, p.id, targets[i], sources));
    return conv;
  }

  const targetsFor = (useCompare: boolean): Target[] => {
    if (!settings) return [];
    const main = { endpointId: settings.activeEndpoint, model: settings.activeModel };
    return useCompare && compare ? [main, compare] : [main];
  };

  // checkFit warns before loading a model that won't fit in memory.
  async function checkFit(targets: Target[]): Promise<boolean> {
    for (const t of targets) {
      let f: FitCheck;
      try {
        f = await api.checkFit(t.endpointId, t.model);
      } catch {
        continue;
      }
      if (!f.fits) {
        const ok = await new Promise<boolean>((resolve) => setFit({ fit: f, resolve }));
        setFit(null);
        if (!ok) return false;
      }
    }
    return true;
  }

  // findSources searches the project's folders for this message.
  async function findSources(projectId: string | undefined, text: string): Promise<Source[] | undefined> {
    const p = projects.find((x) => x.id === projectId);
    if (!p?.folders?.length || !text.trim()) return undefined;
    try {
      const vec = await queryVector(text);
      return await api.searchProject(p.id, text, vec, 6);
    } catch {
      return undefined;
    }
  }

  const sendBusy = useRef(false);
  async function send(text: string, files: Attachment[], opts: { quick?: boolean } = {}) {
    if (!settings || sendBusy.current) return;
    const targets = targetsFor(!opts.quick);
    sendBusy.current = true;
    try {
      if (!(await checkFit(targets))) {
        composerRef.current?.setText(text);
        return;
      }
      const projectId = opts.quick ? undefined : (active ? active.projectId : (activeProject ?? undefined));
      const sources = await findSources(projectId, text);
      sendNow(text, files, opts, targets, sources);
    } finally {
      sendBusy.current = false;
    }
  }

  function sendNow(text: string, files: Attachment[], opts: { quick?: boolean }, targets: Target[], sources?: Source[]) {
    if (!settings) return;
    const now = Date.now();
    const existing = opts.quick ? (quick?.convId ? convs[quick.convId] : null) : active;
    if (existing && convStreaming(existing.id)) return;
    const base: Conversation = existing ?? {
      id: newId(),
      title: ((opts.quick ? tx("Quick: ") : "") + (text || files[0]?.name || tx("New chat"))).replace(/\s+/g, " ").slice(0, 60),
      endpointId: settings.activeEndpoint,
      model: settings.activeModel,
      projectId: opts.quick ? undefined : (activeProject ?? undefined),
      params: opts.quick ? undefined : draftParams,
      createdAt: now,
      updatedAt: now,
      messages: [],
    };
    const history = path(base);
    const user: Message = {
      id: newId(),
      role: "user",
      content: text,
      attachments: files.length ? files : undefined,
      parentId: history[history.length - 1]?.id,
      createdAt: now,
    };
    const conv = reply(base, [...history, user], user.id, [user], targets, sources);
    if (opts.quick) setQuick((q) => ({ convId: conv.id, text: q?.text ?? "" }));
    else setActiveId(conv.id);
  }

  async function regenerate(conv: Conversation, msg: Message) {
    if (!msg.parentId || convStreaming(conv.id)) return;
    const targets = targetsFor(false);
    if (!(await checkFit(targets))) return;
    const history = path(conv, msg.parentId);
    const q = history[history.length - 1];
    reply(conv, history, msg.parentId, [], targets, await findSources(conv.projectId, q?.content ?? ""));
  }

  async function editMessage(conv: Conversation, msg: Message, text: string) {
    if (convStreaming(conv.id)) return;
    const targets = targetsFor(true);
    if (!(await checkFit(targets))) return;
    const history = msg.parentId ? path(conv, msg.parentId) : [];
    const user: Message = { ...msg, id: newId(), content: text, createdAt: Date.now() };
    reply(conv, [...history, user], user.id, [user], targets, await findSources(conv.projectId, text));
  }

  // runIndex scans a project's folders, then embeds new pieces for meaning search.
  async function runIndex(pid: string) {
    indexedAt.current.set(pid, Date.now());
    const set = (patch: IndexInfo) => setIndexInfo((m) => ({ ...m, [pid]: { ...m[pid], ...patch } }));
    set({ working: tx("Scanning folders…"), error: undefined });
    try {
      const st = await api.indexProject(pid);
      set({ status: st });
      if (st.embedded < st.chunks) {
        await embedProject(pid, (embedded, chunks) => {
          set({ working: tx("Indexing for search by meaning: {embedded} of {chunks}", { embedded, chunks }), status: { ...st, embedded, chunks } });
        });
        set({ status: await api.indexStatus(pid) });
      }
      set({ working: undefined });
    } catch (e) {
      set({ working: undefined, error: errText(e) });
    }
  }

  const speak = async (m: Message) => {
    if (speakingId === m.id) {
      await api.stopSpeaking();
      setSpeakingId(null);
      return;
    }
    setSpeakingId(m.id);
    try {
      await api.speak(answerOf(m));
    } catch (e) {
      setSpeakingId(null);
      setBanner({ text: errText(e), kind: "error" });
    }
  };

  const openSource = (p: string) => void api.openSource(p).catch((e) => setBanner({ text: errText(e), kind: "error" }));

  const codeActions: CodeActions = {
    preview: (lang, code) => setPanel({ kind: "preview", lang, code }),
    run: (lang, code) => setPanel({ kind: "run", lang, code }),
  };

  const setChatParams = (p: Params | undefined) => {
    if (active) commit({ ...active, params: p });
    else setDraftParams(p);
  };

  function switchTo(conv: Conversation, msgId: string) {
    commit({ ...conv, leafId: deepestLeaf(conv, msgId) });
  }

  const stopConv = (convId: string | null | undefined) => {
    for (const s of streamsRef.current.values()) if (s.convId === convId) void api.stopChat(s.streamId);
  };

  const decideTool = (callId: string, decision: "allow" | "always" | "deny") => {
    for (const s of streamsRef.current.values()) {
      const c = convs[s.convId];
      const m = c?.messages.find((x) => x.id === s.msgId);
      if (m?.segments?.some((g) => g.toolCalls?.some((t) => t.id === callId && t.status === "awaiting_approval"))) {
        api.resolveToolCall(s.streamId, callId, decision).catch((e) => setBanner({ text: errText(e), kind: "error" }));
        return;
      }
    }
  };

  const rename = async (id: string, title: string) => {
    const c = await loadConv(id);
    if (c) commit({ ...c, title, titleSet: true });
  };

  const moveToProject = async (id: string, projectId: string) => {
    const c = await loadConv(id);
    if (c) commit({ ...c, projectId: projectId || undefined });
  };

  const remove = async (id: string) => {
    stopConv(id);
    await api.deleteConversation(id);
    setConvs((prev) => {
      const next = { ...prev };
      delete next[id];
      return next;
    });
    if (activeId === id) setActiveId(null);
    refreshList();
  };

  const saveSettings = async (next: Settings) => {
    setSettings(next);
    try {
      setSettings(await api.saveSettings(next));
    } catch (e) {
      setBanner({ text: errText(e), kind: "error" });
    }
  };

  const copyLastAnswer = async () => {
    const last = [...pathMsgs].reverse().find((m) => m.role === "assistant");
    if (last) {
      await navigator.clipboard.writeText(answerOf(last));
      setBanner({ text: tx("Copied the last answer."), kind: "info" });
    }
  };

  const exportChat = async (kind: "md" | "html") => {
    if (!active) {
      setBanner({ text: tx("Open a chat to export it."), kind: "info" });
      return;
    }
    try {
      const name = safeFileName(active.title) + (kind === "md" ? ".md" : ".html");
      const saved = await api.saveTextFile(name, kind === "md" ? toMarkdown(active) : toHTML(active));
      if (saved) {
        setBanner({
          text: `Saved to ${saved}.` + (kind === "html" ? " To make a PDF, open it in a browser and choose File → Print → Save as PDF." : ""),
          kind: "info",
        });
      }
    } catch (e) {
      setBanner({ text: errText(e), kind: "error" });
    }
  };

  const importChats = async () => {
    try {
      const msg = await api.importChats();
      if (msg) {
        setBanner({ text: msg, kind: "info" });
        refreshList();
      }
    } catch (e) {
      setBanner({ text: errText(e), kind: "error" });
    }
  };

  // ---- keyboard shortcuts ----
  const keyHandler = useRef<(e: KeyboardEvent) => void>(() => {});
  keyHandler.current = (e: KeyboardEvent) => {
    const modal = !!showSettings || !!projectModal || library || tests || pilot || !!fit;
    const mod = e.metaKey || e.ctrlKey;
    const k = e.key.toLowerCase();
    if (mod && e.shiftKey && e.code === "Space") {
      e.preventDefault();
      setPalette(false);
      setQuick({ convId: null, text: "" });
      return;
    }
    if (quick || palette) return; // they handle their own keys
    if (mod && k === "k") {
      e.preventDefault();
      if (!modal) setPalette(true);
    } else if (mod && k === "n" && !e.shiftKey) {
      e.preventDefault();
      if (!modal) newChat();
    } else if (mod && k === ",") {
      e.preventDefault();
      setShowSettings("general");
    } else if (mod && k === "b" && !modal) {
      e.preventDefault();
      setCollapsed((c) => !c);
    } else if (mod && e.shiftKey && k === "c" && !modal) {
      if (!window.getSelection()?.toString()) {
        e.preventDefault();
        void copyLastAnswer();
      }
    } else if (mod && k === "e" && !e.shiftKey && !modal) {
      e.preventDefault();
      void exportChat("md");
    } else if (e.key === "Escape" && !modal && convStreaming(activeId)) {
      e.preventDefault();
      stopConv(activeId);
    } else if (e.key === "Escape" && !modal && panel) {
      setPanel(null);
    }
  };
  useEffect(() => {
    const h = (e: KeyboardEvent) => keyHandler.current(e);
    window.addEventListener("keydown", h);
    return () => window.removeEventListener("keydown", h);
  }, []);

  useEffect(() => {
    if (!banner || banner.kind === "error") return;
    const t = setTimeout(() => setBanner(null), 6000);
    return () => clearTimeout(t);
  }, [banner]);

  // ---- render ----
  if (!settings) {
    return <div className="boot">{banner?.text || tx("Loading…")}</div>;
  }

  const adv = !!settings.showAdvanced;
  const commands: Command[] = [
    { id: "pilot-run", label: tx("Pilot: give your Mac a task"), hint: tx("⌥Space"), group: "Commands", run: () => setPilot(true) },
    { id: "new", label: tx("New chat"), hint: "⌘N", group: "Commands", run: newChat },
    { id: "quick", label: tx("Quick ask"), hint: tx("⌘⇧Space"), group: "Commands", run: () => setQuick({ convId: null, text: "" }) },
    { id: "search", label: tx("Search chats in the sidebar"), group: "Commands", run: () => { setCollapsed(false); setTimeout(() => searchRef.current?.focus(), 0); } },
    { id: "project-new", label: tx("New project"), group: "Commands", run: () => setProjectModal({ project: null }) },
    ...(currentProject ? [{ id: "project-edit", label: tx("Edit project “{name}”", { name: currentProject.name }), group: "Commands", run: () => setProjectModal({ project: currentProject }) }] : []),
    { id: "copy", label: tx("Copy the last answer"), hint: "⌘⇧C", group: "Commands", run: () => void copyLastAnswer() },
    { id: "export-md", label: tx("Export this chat as Markdown"), hint: "⌘E", group: "Commands", run: () => void exportChat("md") },
    { id: "export-html", label: tx("Export this chat as HTML (for PDF)"), group: "Commands", run: () => void exportChat("html") },
    { id: "import", label: tx("Import chats from ChatGPT or Claude…"), group: "Commands", run: () => void importChats() },
    { id: "sidebar", label: collapsed ? tx("Show sidebar") : tx("Hide sidebar"), hint: "⌘B", group: "Commands", run: () => setCollapsed(!collapsed) },
    { id: "tools", label: settings.toolsEnabled ? tx("Turn tools off") : tx("Turn tools on"), group: "Commands", run: () => void saveSettings({ ...settings, toolsEnabled: !settings.toolsEnabled }) },
    {
      id: "server",
      label: status?.state === "ready" || status?.state === "starting" ? tx("Stop the ds4 server") : tx("Start the ds4 server"),
      group: "Commands",
      run: () => void (status?.state === "ready" || status?.state === "starting" ? api.stopServer() : api.startServer()).catch((e) => setBanner({ text: errText(e), kind: "error" })),
    },
    ...(compare ? [{ id: "cmp-off", label: tx("Turn compare off"), group: "Commands", run: () => setCompare(null) }] : []),
    ...settings.endpoints.map((e) => ({ id: "use-" + e.id, label: tx("Use model: {name}", { name: e.name }), group: "Models", run: () => void saveSettings({ ...settings, activeEndpoint: e.id, activeModel: "" }) })),
    ...settings.endpoints.filter((e) => adv && e.id !== settings.activeEndpoint).map((e) => ({ id: "cmp-" + e.id, label: tx("Compare with: {name}", { name: e.name }), group: "Models", run: () => setCompare({ endpointId: e.id, model: "" }) })),
    { id: "library", label: tx("Model library: installed models, downloads, disk space"), group: "Models", run: () => setLibrary(true) },
    ...(adv ? [{ id: "testing", label: tx("Model testing: compare models on your own prompts"), group: "Models", run: () => setTests(true) }] : []),
    { id: "coding", label: tx("Coding: run Claude Code or Codex in a project"), group: "Commands", run: () => setCoding(true) },
    { id: "proj-all", label: tx("Show all chats"), group: "Projects", run: () => setActiveProject(null) },
    ...projects.map((p) => ({ id: "proj-" + p.id, label: tx("Open project: {name}", { name: p.name }), group: "Projects", run: () => { setActiveProject(p.id); newChat(); } })),
    ...(["general", "endpoints", "pilot", "tools", "voice", "phone", "coding", "data", ...(adv ? ["prompts", "schedules", "integrations", "server"] : [])] as Tab[]).map((t) => ({
      id: "set-" + t,
      label: tx("Settings: {v0}", { v0: { general: tx("General, appearance, open at login"), endpoints: tx("Models"), pilot: tx("Pilot and privacy (never-touch apps)"), tools: tx("Tools (images, web search, MCP)"), prompts: tx("Prompts"), voice: tx("Voice (speech input, read aloud)"), schedules: tx("Scheduled prompts"), phone: tx("Phone access (Tailscale)"), coding: tx("Coding agents and coding tools"), integrations: tx("Other apps (API, Claude Code, Shortcuts)"), server: tx("ds4 server"), data: tx("Data, encryption and import") }[t] }),
      hint: t === "general" ? "⌘," : undefined,
      group: "Settings",
      run: () => setShowSettings(t),
    })),
  ];

  const loading = !!ep?.managed && status?.state === "starting";
  const placeholder = loading
    ? tx("The model is loading. You can type now; it will answer when ready.")
    : ep?.managed && (status?.state === "stopped" || status?.state === "error")
      ? tx("Message {name} (it starts when you send)", { name: ep.name })
      : "Message " + (ep?.name ?? "the model");
  const limit = ep ? (ep.managed ? settings.server.ctx : ep.contextTokens) : 0;
  const ctx = contextUsed(pathMsgs, settings.systemPrompt, currentProject);
  const activeStreaming = convStreaming(activeId);

  const composer = (
    <Composer
      ref={composerRef}
      streaming={activeStreaming}
      placeholder={placeholder}
      onSend={(t, f) => send(t, f)}
      onStop={() => stopConv(activeId)}
      droppedFiles={dropped}
      onDroppedConsumed={() => setDropped([])}
      prompts={settings.prompts}
      voiceReady={voiceReady}
      onVoiceSetup={() => setShowSettings("voice")}
      meter={pathMsgs.length > 0 ? <ContextMeter used={ctx.used} limit={limit} exact={ctx.exact} /> : null}
      toolbar={
        <>
          <ToolsMenu enabled={settings.toolsEnabled} servers={settings.mcpServers} statuses={mcp} onToggle={(on) => void saveSettings({ ...settings, toolsEnabled: on })} onManage={() => setShowSettings("tools")} />
          {(settings.showAdvanced || compare) && <CompareMenu endpoints={settings.endpoints} value={compare} onChange={setCompare} />}
        </>
      }
    />
  );

  const renderThread = (conv: Conversation) => {
    const rendered = new Set<string>();
    return pathMsgs.map((m, i) => {
      if (rendered.has(m.id)) return null;
      const opts = options(conv, m);
      const idx = opts.findIndex((o) => o.id === m.id || (!!o.compareGroup && o.compareGroup === m.compareGroup));
      const branch = opts.length > 1 ? { index: idx, total: opts.length, go: (d: number) => switchTo(conv, opts[idx + d].id) } : null;
      const isLast = i === pathMsgs.length - 1;
      if (m.role === "assistant" && m.compareGroup) {
        const sibs = compareSiblings(conv, m);
        if (sibs.length > 1) {
          sibs.forEach((s) => rendered.add(s.id));
          return (
            <div key={m.compareGroup} className="compare-wrap">
              {branch && <div className="compare-branch"><BranchSwitch b={branch} /></div>}
              <div className="compare-row">
                {sibs.map((s) => (
                  <div key={s.id} className={"compare-col" + (s.id === m.id ? " chosen" : "")}>
                    <div className="compare-head">
                      <span className="mono">{s.model}</span>
                      <span className="grow" />
                      {s.id === m.id ? (
                        <span className="badge">{tx("Continuing with this")}</span>
                      ) : (
                        <button className="link small" disabled={activeStreaming} onClick={() => switchTo(conv, s.id)}>{tx("Continue with this")}</button>
                      )}
                    </div>
                    <MessageView msg={s} compact streaming={streamingIds.has(s.id)} statusLine={statusLines[s.id]} isLast={false} onToolDecision={decideTool} speaking={speakingId === s.id} onSpeak={() => void speak(s)} onOpenSource={openSource} />
                  </div>
                ))}
              </div>
            </div>
          );
        }
      }
      return (
        <MessageView
          key={m.id}
          msg={m}
          streaming={streamingIds.has(m.id)}
          statusLine={statusLines[m.id]}
          isLast={isLast}
          branch={branch}
          onRegenerate={m.role === "assistant" && !activeStreaming ? () => void regenerate(conv, m) : undefined}
          onEdit={m.role === "user" && !activeStreaming ? (text) => void editMessage(conv, m, text) : undefined}
          onToolDecision={decideTool}
          speaking={speakingId === m.id}
          onSpeak={() => void speak(m)}
          onOpenSource={openSource}
        />
      );
    });
  };

  const quickConv = quick?.convId ? convs[quick.convId] ?? null : null;

  return (
    <div
      className={"app" + (panel ? " with-panel" : "")}
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes("Files")) {
          e.preventDefault();
          setDragging(true);
        }
      }}
      onDragLeave={(e) => {
        if (e.currentTarget === e.target || !e.relatedTarget) setDragging(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDragging(false);
        const files = Array.from(e.dataTransfer.files);
        if (files.length) setDropped(files);
      }}
    >
      <Sidebar
        items={list}
        activeId={activeId}
        query={query}
        onQuery={setQuery}
        onSelect={openConv}
        onNew={newChat}
        onRename={rename}
        onDelete={remove}
        onMove={moveToProject}
        onSettings={() => setShowSettings("general")}
        onPilot={() => setPilot(true)}
        onModels={() => setLibrary(true)}
        onTests={settings.showAdvanced ? () => setTests(true) : undefined}
        onCoding={codingAgents.length > 0 || settings.showAdvanced || (settings.coding?.folders ?? []).length > 0 ? () => setCoding(true) : undefined}
        collapsed={collapsed}
        onToggle={() => setCollapsed(!collapsed)}
        projects={projects}
        activeProject={activeProject}
        onProject={(id) => { setActiveProject(id); if (active && (active.projectId ?? null) !== id) newChat(); }}
        onNewProject={() => setProjectModal({ project: null })}
        searchRef={searchRef}
      />
      <main className="main">
        <header className={"topbar drag" + (collapsed ? " wide-pad" : "")}>
          <div className="row gap0 no-drag">
            <ModelPicker endpoints={settings.endpoints} endpointId={settings.activeEndpoint} model={settings.activeModel} onChange={(e, m) => void saveSettings({ ...settings, activeEndpoint: e, activeModel: m })} refreshKey={refreshKey} status={settings.endpoints.some((e) => e.managed) ? status : null} />
            {currentProject && (
              <button className="project-chip" onClick={() => setProjectModal({ project: currentProject })} title={tx("Edit project")}>
                <FolderIcon /> {currentProject.name}
              </button>
            )}
            {compare && <span className="badge" title={tx("Each message goes to both models")}>{tx("Comparing with {endpoints}", { endpoints: targetLabel(settings.endpoints, compare) })}</span>}
            <ChatSettings
              settings={settings}
              endpoint={ep}
              model={settings.activeModel}
              value={active ? active.params : draftParams}
              onChange={setChatParams}
              onSaveDefault={(key, p) => void saveSettings({ ...settings, modelParams: { ...(settings.modelParams ?? {}), [key]: p } })}
            />
          </div>
          <div className="topbar-right">
            <MemoryPill refreshKey={refreshKey} />
            <button className="search-btn no-drag" title={tx("Search and commands (⌘K)")} onClick={() => setPalette(true)}>
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></svg>
              <span>{tx("Search and commands")}</span>
              <kbd>⌘K</kbd>
            </button>
          </div>
        </header>
        <UpdateNotice />
        {banner && (
          <div className={"banner " + banner.kind} onClick={() => setBanner(null)}>
            {banner.text}
          </div>
        )}
        {active && active.messages.length > 0 ? (
          <>
            <div
              className="thread"
              ref={scroller}
              onScroll={(e) => {
                const el = e.currentTarget;
                stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
              }}
            >
              <CodeActionsContext.Provider value={codeActions}>
                <div className={"thread-inner" + (pathMsgs.some((m) => m.compareGroup) ? " wide" : "")}>{renderThread(active)}</div>
              </CodeActionsContext.Provider>
            </div>
            <div className="dock">{composer}</div>
          </>
        ) : (
          <div className="empty">
            <h1>{tx("What should we work on?")}</h1>
            <p className="muted">
              {currentProject ? <>{tx("New chat in")}{" "}<b>{currentProject.name}</b>. </> : null}{tx("Everything runs on this Mac. Nothing leaves it.")}</p>
            <div className="empty-composer">{composer}</div>
            {!currentProject && (
              <div className="starters">
                <button className="starter" onClick={() => setPilot(true)}>
                  <span className="starter-title"><PilotIcon />{" "}{tx("Do it on my Mac")}</span>
                  <span className="starter-text">{tx("Pilot clicks and types in your apps. You approve anything risky.")}</span>
                </button>
                <button className="starter" onClick={() => setProjectModal({ project: null })}>
                  <span className="starter-title"><FolderIcon />{" "}{tx("Chat with a folder")}</span>
                  <span className="starter-text">{tx("Point at notes, docs or code. It is indexed on this Mac.")}</span>
                </button>
                <button
                  className="starter"
                  onClick={() => {
                    if (!settings.mediaEnabled) return setShowSettings("tools");
                    composerRef.current?.setText(tx("Make an image of "));
                    composerRef.current?.focus();
                  }}
                >
                  <span className="starter-title"><ImageIcon />{" "}{tx("Make an image")}</span>
                  <span className="starter-text">{settings.mediaEnabled ? tx("Describe it and the image is made on this Mac.") : tx("Turn on image making in Settings, then just ask.")}</span>
                </button>
              </div>
            )}
            <p className="muted small hints">
              <kbd>⌘K</kbd>{" "}{tx("search and commands ·")}{" "}<kbd>⌘⇧Space</kbd>{" "}{tx("quick ask ·")}{" "}<kbd>/</kbd>{" "}{tx("saved prompts")}</p>
          </div>
        )}
      </main>
      {panel && <PreviewPanel item={panel} onClose={() => setPanel(null)} />}
      {dragging && <div className="drop-overlay">{tx("Drop files or images to attach")}</div>}
      {palette && <CommandPalette commands={commands} onOpenChat={(id) => void openConv(id)} onClose={() => setPalette(false)} />}
      {quick && (
        <QuickAsk
          conv={quickConv}
          streamingIds={streamingIds}
          statusLines={statusLines}
          initialText={quick.text}
          prompts={settings.prompts}
          modelName={ep?.name ?? ""}
          onSend={(t, f) => send(t, f, { quick: true })}
          onStop={() => stopConv(quick.convId)}
          onToolDecision={decideTool}
          onOpenInChat={() => {
            if (quick.convId) {
              setActiveId(quick.convId);
              setActiveProject(null);
            }
            setQuick(null);
          }}
          onClose={() => setQuick(null)}
        />
      )}
      {showSettings && (
        <SettingsModal
          settings={settings}
          statuses={mcp}
          initialTab={showSettings}
          onClose={() => setShowSettings(null)}
          onSaved={(s) => {
            setSettings(s);
            setRefreshKey((k) => k + 1);
          }}
          onImported={() => refreshList()}
        />
      )}
      {projectModal && (
        <ProjectModal
          project={projectModal.project}
          onClose={() => setProjectModal(null)}
          index={projectModal.project ? indexInfo[projectModal.project.id] : undefined}
          embedder={embedder}
          onReindex={(id) => void runIndex(id)}
          onDownloadEmbedder={() => {
            setEmbedder((e) => (e ? { ...e, downloading: true } : e));
            void api.downloadEmbedder().catch((err) => setBanner({ text: errText(err), kind: "error" }));
          }}
          onSaved={(p, foldersChanged) => {
            refreshProjects();
            if (p.folders?.length && foldersChanged) void runIndex(p.id);
            if (!projectModal.project) {
              setActiveProject(p.id);
              newChat();
            }
          }}
          onDeleted={(id) => {
            refreshProjects();
            if (activeProject === id) setActiveProject(null);
            setConvs((prev) => Object.fromEntries(Object.entries(prev).map(([k, c]) => [k, c.projectId === id ? { ...c, projectId: undefined } : c])));
            refreshList();
          }}
        />
      )}
      {library && (
        <LibraryModal
          endpoints={settings.endpoints}
          onClose={() => setLibrary(false)}
          onUse={(endpointId, model) => {
            setLibrary(false);
            if (!settings.setupDone) {
              void api.finishSetup(endpointId, model).then(setSettings);
            } else {
              void saveSettings({ ...settings, activeEndpoint: endpointId, activeModel: model });
            }
            newChat();
          }}
        />
      )}
      {!settings.setupDone && !library && (
        <SetupScreen
          settings={settings}
          onLibrary={() => setLibrary(true)}
          onDone={(s, openPilot) => {
            setSettings(s);
            if (openPilot) setPilot(true);
          }}
        />
      )}
      {pilot && <PilotModal settings={settings} onSave={(p) => saveSettings({ ...settings, pilot: p })} onClose={() => setPilot(false)} />}
      {coding && <CodingModal settings={settings} onClose={() => setCoding(false)} onOpenSettings={() => { setCoding(false); setShowSettings("coding"); }} />}
      {tests && <TestsModal settings={settings} onSaveSuites={(testSuites) => void saveSettings({ ...settings, testSuites })} onClose={() => setTests(false)} />}
      {fit && <FitDialog fit={fit.fit} onCancel={() => fit.resolve(false)} onContinue={() => fit.resolve(true)} />}
    </div>
  );
}
