import { useEffect, useRef, useState } from "react";
import type { PilotConfig, PilotEvalRun, PilotEvalTask, PilotEvent, PilotRecipe, PilotRun, PilotState, Settings } from "../types";
import { api, errText, newId, onEvent } from "../api";
import PilotSettings from "./PilotSettings";
import { RunExtras, Workflows } from "./PilotWorkflows";

interface Props {
  settings: Settings;
  onSave: (pilot: PilotConfig) => Promise<void>;
  onClose: () => void;
}

const empty: PilotState = {
  enabled: false, ready: false, building: false, accessibility: false, screen: false, running: false,
  task: "", waiting: "", prompt: "", listening: false, error: "", log: [],
};

// Starting points that work well with a local model.
const builtIn: PilotRecipe[] = [
  { id: "b-notes", name: "Shopping list", task: "Make a note in Notes with a shopping list for tacos" },
  { id: "b-reminder", name: "Reminder", task: "Remind me to call the dentist tomorrow at 10" },
  { id: "b-mail", name: "Email draft", task: "Draft an email to my team saying the meeting moved to 3pm. Don't send it." },
  { id: "b-dark", name: "Dark Mode", task: "Turn on Dark Mode in System Settings" },
  { id: "b-folder", name: "Tidy Desktop", task: "Make a folder on the Desktop called Screenshots and move the screenshots into it" },
  { id: "b-web", name: "Look it up", task: "In Safari, find the weather in San Francisco this weekend and tell me" },
];

type View = "run" | "history" | "workflows" | "settings" | "tests";

// Pilot: a local vision model uses the apps on this Mac.
export default function PilotModal({ settings, onSave, onClose }: Props) {
  const [st, setSt] = useState<PilotState>(empty);
  const [cfg, setCfg] = useState<PilotConfig>(settings.pilot);
  const [view, setView] = useState<View>(settings.pilot.enabled ? "run" : "settings");
  const [task, setTask] = useState("");
  const [reply, setReply] = useState("");
  const [say, setSay] = useState("");
  const [err, setErr] = useState("");
  const logEnd = useRef<HTMLDivElement>(null);

  useEffect(() => {
    api.pilotStatus().then(setSt).catch(() => {});
    const off = onEvent<PilotState>("pilot:state", setSt);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", esc);
    return () => {
      off();
      window.removeEventListener("keydown", esc);
    };
  }, [onClose]);

  useEffect(() => setCfg(settings.pilot), [settings.pilot]);
  useEffect(() => {
    // Braces matter: newer WebKit and Chrome return a promise from scrollIntoView,
    // and React would treat it as the cleanup function and crash.
    logEnd.current?.scrollIntoView({ block: "end" });
  }, [st.log.length]);

  const save = async (next: PilotConfig, commit = true) => {
    setCfg(next);
    if (!commit) return;
    setErr("");
    try {
      await onSave(next);
    } catch (e) {
      setErr(errText(e));
    }
  };

  const run = async (text: string, showMe = false) => {
    setErr("");
    try {
      await (showMe ? api.pilotShowMe(text) : api.pilotRun(text));
      setTask("");
      setView("run");
    } catch (e) {
      setErr(errText(e));
    }
  };

  const perms = async () => {
    setErr("");
    try {
      setSt(await api.pilotPermissions());
    } catch (e) {
      setErr(errText(e));
    }
  };

  const recipes = cfg.recipes ?? [];
  const saveRecipe = (text: string) => {
    const t = text.trim();
    if (!t || recipes.some((r) => r.task === t)) return;
    const name = t.split(/\s+/).slice(0, 5).join(" ");
    void save({ ...cfg, recipes: [...recipes, { id: "r-" + newId(), name, task: t }] });
  };

  const permsOK = st.accessibility && (st.screen || cfg.screenshots === "never");
  const ready = cfg.enabled && st.ready && st.accessibility;
  const canRun = ready && !st.running;
  const axPane = st.axPane || "Accessibility";

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal wide pilot" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>Pilot</h2>
          <span className={`pilot-pill ${st.running ? "busy" : ready && permsOK ? "ok" : "off"}`}>{st.running ? "Working" : ready && permsOK ? "Ready" : cfg.enabled ? "Needs setup" : "Off"}</span>
          <span className="grow" />
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            ✕
          </button>
        </div>
        <div className="tabs">
          {(
            [
              ["run", "Run"],
              ["history", "History"],
              ["workflows", "Workflows"],
              ["settings", "Settings"],
              ...(settings.showAdvanced ? [["tests", "Test set"]] : []),
            ] as [View, string][]
          ).map(([v, label]) => (
            <button key={v} className={view === v ? "active" : ""} onClick={() => setView(v)}>
              {label}
            </button>
          ))}
        </div>
        <div className="modal-body">
          {err && <div className="error small">{err}</div>}
          {st.error && !st.running && view === "run" && <div className="error small">{st.error}</div>}

          {view === "run" && cfg.enabled && (!st.ready || !permsOK) && (
            <div className="pilot-setup">
              <strong>Finish setting up Pilot</strong>
              <Check ok={st.ready} busy={st.building} label={st.building ? "Starting Owlbright Pilot…" : "Owlbright Pilot running"} />
              <Check ok={st.accessibility} label={`Control this Mac (${axPane})`} />
              <Check ok={st.screen} optional={cfg.screenshots === "never"} label="See the screen (Screen & System Audio Recording)" />
              {st.ready && (
                <>
                  <p className="muted small">
                    In System Settings, open Privacy &amp; Security and switch on <strong>Owlbright Pilot</strong> under {axPane} and under Screen &amp; System Audio
                    Recording. You only do this once.
                  </p>
                  <div className="row gap0">
                    <button className="primary" onClick={() => void perms()}>
                      Open System Settings
                    </button>
                    <button className="secondary" onClick={() => void api.pilotRecheck().then(setSt)}>
                      Check again
                    </button>
                  </div>
                </>
              )}
            </div>
          )}

          {view === "run" && (
            <>
              {!cfg.enabled && (
                <div className="pilot-setup">
                  <strong>Pilot is off</strong>
                  <p className="muted small">Pilot lets a model on this Mac use your apps: it reads the screen, then clicks and types for you.</p>
                  <button className="primary" onClick={() => void save({ ...cfg, enabled: true })}>
                    Turn on Pilot
                  </button>
                </div>
              )}
              {st.running ? (
                <div className="pilot-running">
                  <div className="row">
                    <span className="badge">Working</span>
                    <span className="grow ellipsis">{st.task}</span>
                    <button className="primary danger" onClick={() => void api.pilotStop()}>
                      Stop
                    </button>
                  </div>
                  {st.waiting === "approve" && (
                    <div className="pilot-ask">
                      <strong>{st.prompt}</strong>
                      <div className="row gap0 wrap">
                        <button className="primary" onClick={() => void api.pilotAnswer("allow")}>
                          Allow
                        </button>
                        {st.askApp && (
                          <button className="small-btn" onClick={() => void api.pilotAnswer("allow_app")}>
                            Allow in {st.askApp}
                          </button>
                        )}
                        <button className="small-btn" onClick={() => void api.pilotAnswer("allow_all")}>
                          Allow all for this task
                        </button>
                        <button className="small-btn" onClick={() => void api.pilotAnswer("skip")}>
                          Skip
                        </button>
                        <button className="small-btn danger" onClick={() => void api.pilotAnswer("stop")}>
                          Stop
                        </button>
                      </div>
                    </div>
                  )}
                  {st.waiting === "" && (
                    <form
                      className="row gap0"
                      onSubmit={(e) => {
                        e.preventDefault();
                        if (say.trim()) void api.pilotSay(say.trim()).then(() => setSay(""));
                      }}
                    >
                      <input className="grow" value={say} onChange={(e) => setSay(e.target.value)} placeholder="Change the plan: e.g. use Safari instead" />
                      <button className="small-btn" type="submit" disabled={!say.trim()}>
                        Tell Pilot
                      </button>
                    </form>
                  )}
                  {st.waiting === "question" && (
                    <form
                      className="pilot-ask"
                      onSubmit={(e) => {
                        e.preventDefault();
                        if (reply.trim()) void api.pilotAnswer(reply.trim()).then(() => setReply(""));
                      }}
                    >
                      <strong>{st.prompt}</strong>
                      <div className="row gap0">
                        <input autoFocus value={reply} onChange={(e) => setReply(e.target.value)} placeholder="Your answer" />
                        <button className="primary" type="submit">
                          Send
                        </button>
                      </div>
                    </form>
                  )}
                </div>
              ) : (
                <form
                  className="pilot-task"
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (task.trim()) void run(task.trim());
                  }}
                >
                  <textarea
                    rows={3}
                    value={task}
                    disabled={!canRun}
                    aria-label="What should Pilot do?"
                    onChange={(e) => setTask(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && !e.shiftKey) {
                        e.preventDefault();
                        if (task.trim() && canRun) void run(task.trim());
                      }
                    }}
                    placeholder={canRun ? "What should Pilot do? e.g. Make a note with a shopping list for tacos" : "Finish setting up Pilot first"}
                  />
                  <div className="row">
                    <span className="muted small grow">
                      Anywhere on your Mac, press <kbd>⌥Space</kbd> and say it. Esc stops Pilot.
                    </span>
                    {task.trim() && !recipes.some((r) => r.task === task.trim()) && (
                      <button type="button" className="link" onClick={() => saveRecipe(task)}>
                        Save as recipe
                      </button>
                    )}
                    <button type="button" className="secondary" disabled={!canRun || !task.trim()} onClick={() => void run(task.trim(), true)} title="Pilot points at each step and you do the clicking">
                      Show me how
                    </button>
                    <button className="primary" type="submit" disabled={!canRun || !task.trim()}>
                      Do it
                    </button>
                  </div>
                </form>
              )}

              {st.log.length > 0 ? (
                <div className="pilot-log">
                  {st.log.map((ev, i) => (
                    <LogLine key={i} ev={ev} />
                  ))}
                  <div ref={logEnd} />
                </div>
              ) : (
                <div>
                  <div className="field-label">Try one</div>
                  <div className="recipes">
                    {[...recipes, ...builtIn].map((r) => (
                      <div key={r.id} className="recipe">
                        <button className="recipe-main" disabled={!canRun} onClick={() => setTask(r.task)} title="Put it in the box to edit first">
                          <span className="recipe-name">{r.name}</span>
                          <span className="recipe-task">{r.task}</span>
                        </button>
                        <div className="recipe-actions">
                          <button className="small-btn" disabled={!canRun} onClick={() => void run(r.task)}>
                            Run
                          </button>
                          {!r.id.startsWith("b-") && (
                            <button className="link danger" onClick={() => void save({ ...cfg, recipes: recipes.filter((x) => x.id !== r.id) })}>
                              Remove
                            </button>
                          )}
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </>
          )}

          {view === "history" && <History canRun={canRun} onRun={(t) => void run(t)} onEdit={(t) => { setTask(t); setView("run"); }} />}

          {view === "workflows" && <Workflows canRun={canRun} />}

          {view === "settings" && <PilotSettings settings={settings} cfg={cfg} onChange={(next, commit) => void save(next, commit)} />}

          {view === "tests" && <TestSet canRun={canRun} />}
        </div>
      </div>
    </div>
  );
}

function History({ canRun, onRun, onEdit }: { canRun: boolean; onRun: (task: string) => void; onEdit: (task: string) => void }) {
  const [runs, setRuns] = useState<PilotRun[] | null>(null);
  const [open, setOpen] = useState("");
  useEffect(() => {
    api.pilotHistory().then(setRuns).catch(() => setRuns([]));
    return onEvent<PilotRun[]>("pilot:history", setRuns);
  }, []);
  if (!runs) return <div className="muted small">Loading…</div>;
  if (runs.length === 0) return <div className="empty-note">Tasks you give Pilot show up here, with each step and how long it took.</div>;
  return (
    <div className="history">
      <div className="row">
        <span className="muted small grow">Saved on this Mac, encrypted like your chats. The last 100 tasks are kept.</span>
        <button className="link danger" onClick={() => void api.clearPilotHistory().then(() => setRuns([]))}>
          Clear history
        </button>
      </div>
      {runs.map((r) => (
        <div key={r.id} className={`history-row ${r.outcome}`}>
          <button className="history-head" onClick={() => setOpen(open === r.id ? "" : r.id)} aria-expanded={open === r.id}>
            <span className={`outcome ${r.outcome}`}>{r.outcome === "done" ? "Done" : r.outcome === "stopped" ? "Stopped" : "Failed"}</span>
            <span className="grow ellipsis">{r.task}</span>
            <span className="muted small">{fmtMs(r.ms)}</span>
            <span className="muted small">{fmtWhen(r.started)}</span>
          </button>
          {open === r.id && (
            <div className="history-body">
              {r.result && <p>{r.result}</p>}
              <ol>
                {r.steps.map((s, i) => (
                  <li key={i}>
                    <span className="grow">{s.text}</span>
                    {s.ms ? <span className="muted small">{fmtMs(s.ms)}</span> : null}
                  </li>
                ))}
              </ol>
              <div className="row">
                <span className="muted small grow">
                  {r.model && <>Model: {r.model}. </>}
                  {r.asked > 0 && <>Asked you {r.asked === 1 ? "once" : `${r.asked} times`}.</>}
                </span>
                <button className="secondary" onClick={() => onEdit(r.task)}>
                  Edit and run
                </button>
                <button className="primary" disabled={!canRun} onClick={() => onRun(r.task)}>
                  Run again
                </button>
              </div>
              <RunExtras run={r} />
            </div>
          )}
        </div>
      ))}
    </div>
  );
}

function TestSet({ canRun }: { canRun: boolean }) {
  const [tasks, setTasks] = useState<PilotEvalTask[]>([]);
  const [runs, setRuns] = useState<PilotEvalRun[]>([]);
  const [live, setLive] = useState<PilotEvalRun | null>(null);
  const [copied, setCopied] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    api.pilotEvalTasks().then(setTasks).catch(() => {});
    api.pilotEvalRuns().then(setRuns).catch(() => {});
    return onEvent<PilotEvalRun>("pilot:eval", (r) => {
      setLive(r);
      if (!r.running) api.pilotEvalRuns().then(setRuns).catch(() => {});
    });
  }, []);
  const start = async () => {
    setErr("");
    try {
      await api.runPilotEval([]);
    } catch (e) {
      setErr(errText(e));
    }
  };
  const shown = live?.running ? live : runs[0];
  // Plain text of the run shown, to paste into a note or a bug report.
  const copyResults = async () => {
    if (!shown) return;
    const lines = [
      `Owlbright Pilot test set, ${fmtWhen(shown.started)}, model ${shown.model || "unknown"}: ${shown.passed}/${shown.results.filter((x) => x.outcome !== "skipped").length || shown.total} passed`,
      ...shown.results.map((r) => [r.outcome === "skipped" ? "Skipped" : r.passed ? "Pass" : "Fail", r.name, fmtMs(r.ms), `${r.steps} steps`, (r.note || "").replace(/\s+/g, " ").slice(0, 200)].join(" | ")),
    ];
    await navigator.clipboard.writeText(lines.join("\n"));
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };
  return (
    <div className="testset">
      <p className="muted small">
        Runs {tasks.length} everyday tasks one after another and checks each result, so you can see what Pilot gets right and how long it takes. It works in a
        folder called Owlbright Test on the Desktop and in notes, reminders and a Mail draft named “Owlbright test”, and removes them afterwards. Nothing is sent.
        Pilot still asks before risky steps, so stay nearby. It takes about 10 to 30 minutes. The first run asks once per app for permission to control it, to set up tasks and check results.
      </p>
      {err && <div className="error small">{err}</div>}
      <div className="row">
        {live?.running ? (
          <>
            <span className="grow">
              Running: {live.results.length} of {live.total} done, {live.passed} passed
            </span>
            <button className="primary danger" onClick={() => void api.stopPilotEval()}>
              Stop
            </button>
          </>
        ) : (
          <>
            <span className="grow" />
            {shown && (
              <button className="secondary" onClick={() => void copyResults()}>
                {copied ? "Copied" : "Copy results"}
              </button>
            )}
            <button className="primary" disabled={!canRun} onClick={() => void start()}>
              Run the test set
            </button>
          </>
        )}
      </div>
      {shown && (
        <>
          <div className="eval-summary">
            <div>
              <strong>
                {shown.passed}/{shown.results.filter((x) => x.outcome !== "skipped").length || shown.total}
              </strong>
              <span className="muted small">passed</span>
            </div>
            <div>
              <strong>{shown.medianMs ? fmtMs(shown.medianMs) : "–"}</strong>
              <span className="muted small">typical time</span>
            </div>
            <div>
              <strong className="ellipsis">{shown.model || "–"}</strong>
              <span className="muted small">model, {fmtWhen(shown.started)}</span>
            </div>
          </div>
          <table className="eval-table">
            <tbody>
              {shown.results.map((r) => (
                <tr key={r.id}>
                  <td className={r.outcome === "skipped" ? "muted" : r.passed ? "pass" : "fail"}>{r.outcome === "skipped" ? "Skipped" : r.passed ? "Pass" : "Fail"}</td>
                  <td>{r.name}</td>
                  <td className="muted small">{fmtMs(r.ms)}</td>
                  <td className="muted small">{r.steps} steps</td>
                  <td className="muted small ellipsis" title={r.note}>
                    {r.note}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
      {runs.length > 1 && (
        <div className="muted small">
          Earlier runs: {runs.slice(1, 6).map((r) => `${r.passed}/${r.total} on ${fmtWhen(r.started)}`).join(" · ")}
        </div>
      )}
    </div>
  );
}

function fmtMs(ms: number) {
  if (!ms) return "";
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  return `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s`;
}

function fmtWhen(t: number) {
  const d = new Date(t);
  const today = new Date().toDateString() === d.toDateString();
  return today ? d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) : d.toLocaleDateString([], { month: "short", day: "numeric" });
}

function Check({ ok, label, busy, optional }: { ok: boolean; label: string; busy?: boolean; optional?: boolean }) {
  return (
    <div className={`pilot-check ${ok ? "ok" : busy ? "busy" : optional ? "opt" : "missing"}`}>
      <span className="dot" />
      {label}
      {!ok && optional && <span className="muted small"> (not needed)</span>}
    </div>
  );
}

function LogLine({ ev }: { ev: PilotEvent }) {
  const icon = { start: "▶", step: "→", status: "·", ask: "?", question: "?", redirect: "↪", done: "✓", error: "!", stopped: "■" }[ev.kind] ?? "·";
  return (
    <div className={`pilot-line ${ev.kind}`}>
      <span className="pilot-icon">{icon}</span>
      {ev.step ? <span className="muted small pilot-step">{ev.step}</span> : null}
      <span className="grow">{ev.text}</span>
      {ev.ms ? (
        <span className="muted small" title={ev.kind === "done" ? "Whole task" : "Time the model took to decide this step"}>
          {(ev.ms / 1000).toFixed(1)}s
        </span>
      ) : null}
    </div>
  );
}
