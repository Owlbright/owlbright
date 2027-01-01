import { useCallback, useEffect, useRef, useState } from "react";
import { api, onEvent } from "../api";
import { tx } from "../i18n";
import type { CodingAsk, CodingEntry, CodingSession, Settings } from "../types";

// Coding agents: run your own Claude Code or Codex in a project folder, see
// what it does and answer its questions here or on your phone.

const agentName = (a: string) => (a === "codex" ? "Codex" : "Claude Code");
export const shortPath = (p: string) => p.replace(/^\/Users\/[^/]+/, "~");

function statusText(s: CodingSession["status"]) {
  return {
    starting: tx("Starting…"),
    working: tx("Working…"),
    waiting: tx("Needs your OK"),
    idle: tx("Waiting for your next message"),
    stopped: tx("Ended"),
    error: tx("Stopped with an error"),
  }[s];
}

function errText(e: unknown) {
  return e instanceof Error ? e.message : String(e);
}

export default function CodingModal({ settings, onClose, onOpenSettings }: { settings: Settings; onClose: () => void; onOpenSettings: () => void }) {
  const [agents, setAgents] = useState<string[] | null>(null);
  const [sessions, setSessions] = useState<CodingSession[]>([]);
  const [open, setOpen] = useState<string>(""); // "" = new task
  const [cur, setCur] = useState<CodingSession | null>(null);
  const [err, setErr] = useState("");

  const refresh = useCallback(async () => {
    const list = await api.codingSessions().catch(() => []);
    setSessions(list);
  }, []);

  useEffect(() => {
    api.codingAgents().then(setAgents).catch(() => setAgents([]));
    refresh().then(() => {});
  }, [refresh]);

  // Open the session waiting for an answer, else the newest, once.
  const picked = useRef(false);
  useEffect(() => {
    if (picked.current || sessions.length === 0) return;
    picked.current = true;
    const w = sessions.find((s) => s.status === "waiting") ?? sessions.find((s) => s.status === "working");
    if (w) setOpen(w.id);
  }, [sessions]);

  useEffect(() => {
    if (!open) {
      setCur(null);
      return;
    }
    api.codingSession(open).then(setCur).catch(() => setOpen(""));
  }, [open]);

  useEffect(
    () =>
      onEvent<string>("coding:update", (id) => {
        refresh();
        if (id === open) api.codingSession(id).then(setCur).catch(() => setOpen(""));
      }),
    [open, refresh],
  );

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal wide coding" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{tx("Coding agents")}</h2>
          <span className="grow" />
          <button className="link small" onClick={onOpenSettings}>{tx("Settings")}</button>
          <button className="icon-btn" onClick={onClose} aria-label={tx("Close")}>✕</button>
        </div>
        <div className="coding-body">
          <div className="coding-list">
            <button className={"coding-item new" + (open === "" ? " on" : "")} onClick={() => setOpen("")}>+ {tx("New task")}</button>
            {sessions.map((s) => (
              <button key={s.id} className={"coding-item" + (open === s.id ? " on" : "")} onClick={() => setOpen(s.id)}>
                <span className="coding-item-title">{s.title}</span>
                <span className={"coding-item-meta st-" + s.status}>
                  {s.status === "waiting" && <span className="dot" />}
                  {agentName(s.agent)} · {statusText(s.status)}
                </span>
              </button>
            ))}
          </div>
          <div className="coding-main">
            {err && <div className="form-err">{err}</div>}
            {open === "" || !cur ? (
              <NewTask
                agents={agents}
                folders={settings.coding?.folders ?? []}
                onOpenSettings={onOpenSettings}
                onStarted={(s) => {
                  setErr("");
                  refresh();
                  setOpen(s.id);
                }}
                onError={setErr}
              />
            ) : (
              <SessionView s={cur} onError={setErr} onRemoved={() => { setOpen(""); refresh(); }} />
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

function NewTask({ agents, folders, onStarted, onError, onOpenSettings }: {
  agents: string[] | null;
  folders: string[];
  onStarted: (s: CodingSession) => void;
  onError: (e: string) => void;
  onOpenSettings: () => void;
}) {
  const [agent, setAgent] = useState("");
  const [folder, setFolder] = useState("");
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (agents && agents.length && !agents.includes(agent)) setAgent(agents[0]);
  }, [agents, agent]);
  useEffect(() => {
    if (!folders.includes(folder)) setFolder(folders[0] ?? "");
  }, [folders, folder]);

  if (agents && agents.length === 0) {
    return (
      <div className="coding-empty">
        <h3>{tx("No coding agent on this Mac yet")}</h3>
        <p className="muted">{tx("Owlbright runs Claude Code or Codex for you, with your own sign-in, and asks you before commands and edits, here or on your phone.")}</p>
        <button className="primary" onClick={onOpenSettings}>{tx("Set up a coding agent")}</button>
      </div>
    );
  }
  const addFolder = async () => {
    try {
      const p = await api.addCodingFolder();
      if (p) setFolder(p);
    } catch (e) {
      onError(errText(e));
    }
  };
  const start = async () => {
    setBusy(true);
    try {
      onStarted(await api.startCoding(agent, folder, prompt));
      setPrompt("");
    } catch (e) {
      onError(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="coding-new">
      <div className="row">
        <label className="grow">{tx("Agent")}
          <select value={agent} onChange={(e) => setAgent(e.target.value)}>
            {(agents ?? []).map((a) => <option key={a} value={a}>{agentName(a)}</option>)}
          </select>
        </label>
        <label style={{ flex: 2 }}>{tx("Project folder")}
          <div className="row">
            <select className="grow" value={folder} onChange={(e) => setFolder(e.target.value)} disabled={folders.length === 0}>
              {folders.length === 0 && <option value="">{tx("Add a folder first")}</option>}
              {folders.map((f) => <option key={f} value={f}>{shortPath(f)}</option>)}
            </select>
            <button className="secondary" onClick={addFolder}>{tx("Add…")}</button>
          </div>
        </label>
      </div>
      <label>{tx("What should it do?")}
        <textarea
          rows={5}
          value={prompt}
          placeholder={tx("e.g. Fix the failing tests in the date parser")}
          onChange={(e) => setPrompt(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && prompt.trim() && folder) start();
          }}
        />
      </label>
      <div className="row">
        <span className="muted small grow">{tx("It runs in the folder with your own sign-in and settings. It asks before commands and edits, here and on your phone (Settings → Coding).")}</span>
        <button className="primary" disabled={busy || !prompt.trim() || !folder || !agent} onClick={start}>{busy ? tx("Starting…") : tx("Start")}</button>
      </div>
    </div>
  );
}

function SessionView({ s, onError, onRemoved }: { s: CodingSession; onError: (e: string) => void; onRemoved: () => void }) {
  const [text, setText] = useState("");
  const logRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = logRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [s.log.length, s.ask?.id]);
  const live = s.status !== "stopped" && s.status !== "error";
  const run = async (fn: () => Promise<void>) => {
    try {
      onError("");
      await fn();
    } catch (e) {
      onError(errText(e));
    }
  };
  const send = () => {
    const t = text.trim();
    if (!t) return;
    run(async () => {
      await api.codingSend(s.id, t);
      setText("");
    });
  };
  return (
    <div className="coding-session">
      <div className="row coding-head">
        <div className="grow">
          <div className="coding-title">{s.title}</div>
          <div className="muted small">{agentName(s.agent)} · <span className="mono">{shortPath(s.folder)}</span> · <span className={"st-" + s.status}>{statusText(s.status)}</span></div>
        </div>
        {(s.status === "working" || s.status === "waiting") && <button className="secondary" onClick={() => run(() => api.codingStop(s.id))}>{tx("Stop")}</button>}
        {live && <button className="secondary" onClick={() => run(() => api.codingEnd(s.id))} title={tx("Quit the agent. Its own history keeps the conversation.")}>{tx("End")}</button>}
        {!live && <button className="secondary" onClick={() => run(async () => { await api.codingRemove(s.id); onRemoved(); })}>{tx("Remove")}</button>}
      </div>
      <div className="coding-log" ref={logRef}>
        {s.log.map((e, i) => <LogLine key={i} e={e} />)}
        {s.status === "working" && <div className="coding-working muted small">{tx("Working…")}</div>}
      </div>
      {s.ask && <AskCard s={s} ask={s.ask} run={run} />}
      {live && (
        <div className="row coding-send">
          <textarea
            className="grow"
            rows={2}
            value={text}
            placeholder={s.ask ? tx("Or type an answer or a different instruction") : s.status === "idle" ? tx("Ask for something else") : tx("Add an instruction")}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey) {
                e.preventDefault();
                send();
              }
            }}
          />
          <button className="primary" disabled={!text.trim()} onClick={send}>{tx("Send")}</button>
        </div>
      )}
      {!live && <p className="muted small">{s.agent === "codex" ? tx("This session has ended. Codex keeps it: run codex resume in the folder to continue in Terminal.") : tx("This session has ended. Claude Code keeps it: run claude --resume in the folder to continue in Terminal.")}</p>}
    </div>
  );
}

function LogLine({ e }: { e: CodingEntry }) {
  switch (e.kind) {
    case "user":
      return <div className="coding-user">{e.text}</div>;
    case "text":
      return <div className="coding-text">{e.text}</div>;
    case "tool":
      return <div className="coding-tool mono">{e.text}</div>;
    case "ask":
      return <div className="coding-asked small">{tx("Asked")}: {e.text}</div>;
    case "answer":
      return <div className="coding-answer small">{e.text}</div>;
    case "error":
      return <div className="coding-error small">{e.text}</div>;
    case "done":
      return (
        <div className="coding-done">
          <span>{tx("Finished")}</span>
          {e.text && <div className="coding-text">{e.text}</div>}
        </div>
      );
  }
}

function AskCard({ s, ask, run }: { s: CodingSession; ask: CodingAsk; run: (fn: () => Promise<void>) => void }) {
  const [answer, setAnswer] = useState("");
  const decide = (d: string, t = "") => run(() => api.codingAnswer(s.id, ask.id, d, t));
  const label = { command: tx("Run a command"), edit: tx("Change files"), tool: tx("Use a tool"), question: tx("Question"), permission: tx("More access") }[ask.kind];
  return (
    <div className="coding-ask">
      {label !== ask.title && <div className="muted small">{label}</div>}
      <div className="coding-ask-title">{ask.title}</div>
      {ask.detail && <pre className="coding-ask-detail">{ask.detail}</pre>}
      {ask.kind === "question" ? (
        <>
          {(ask.options ?? []).length > 0 && (
            <div className="row wrap">
              {(ask.options ?? []).map((o) => <button key={o} className="secondary" onClick={() => decide("answer", o)}>{o}</button>)}
            </div>
          )}
          <div className="row">
            <input className="grow" value={answer} placeholder={tx("Your answer")} onChange={(e) => setAnswer(e.target.value)} onKeyDown={(e) => e.key === "Enter" && answer.trim() && decide("answer", answer.trim())} />
            <button className="primary" disabled={!answer.trim()} onClick={() => decide("answer", answer.trim())}>{tx("Send")}</button>
          </div>
        </>
      ) : (
        <div className="row wrap">
          <button className="primary" onClick={() => decide("allow")}>{tx("Allow")}</button>
          {ask.session && <button className="secondary" onClick={() => decide("allow_session")}>{tx("Allow for this session")}</button>}
          <button className="secondary" onClick={() => decide("deny")}>{tx("Decline")}</button>
          <button className="secondary" onClick={() => decide("stop")}>{tx("Stop")}</button>
        </div>
      )}
    </div>
  );
}
