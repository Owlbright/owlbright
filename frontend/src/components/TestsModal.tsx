import { useEffect, useMemo, useState } from "react";
import type { Endpoint, Settings, TestRun, TestRunSummary, TestSuite, TestTarget } from "../types";
import { api, errText, newId, onEvent } from "../api";
import Markdown from "./Markdown";
import { timeAgo } from "../lib/format";

import { tx } from "../i18n";
interface Props {
  settings: Settings;
  onSaveSuites: (suites: TestSuite[]) => void;
  onClose: () => void;
}

// Model testing: run a set of prompts against several models and compare.
export default function TestsModal({ settings, onSaveSuites, onClose }: Props) {
  const [suites, setSuites] = useState<TestSuite[]>(settings.testSuites);
  const [suiteId, setSuiteId] = useState(settings.testSuites[0]?.id ?? "");
  const [models, setModels] = useState<Record<string, string[]>>({});
  const [picked, setPicked] = useState<TestTarget[]>([]);
  const [unload, setUnload] = useState(true);
  const [thinking, setThinking] = useState("");
  const [run, setRun] = useState<TestRun | null>(null);
  const [history, setHistory] = useState<TestRunSummary[]>([]);
  const [err, setErr] = useState("");
  const [view, setView] = useState<"setup" | "results">("setup");

  useEffect(() => {
    settings.endpoints.forEach((ep) =>
      api
        .listModels(ep.id)
        .then((list) => setModels((m) => ({ ...m, [ep.id]: list })))
        .catch(() => setModels((m) => ({ ...m, [ep.id]: [] }))),
    );
    api.listTestRuns().then(setHistory).catch(() => {});
    return onEvent<TestRun>("tests:progress", (r) => {
      setRun((cur) => (cur && cur.id === r.id ? r : cur));
      if (r.status !== "running") api.listTestRuns().then(setHistory).catch(() => {});
    });
  }, [settings.endpoints]);

  const suite = suites.find((s) => s.id === suiteId);
  const updateSuite = (patch: Partial<TestSuite>) => setSuites((all) => all.map((s) => (s.id === suiteId ? { ...s, ...patch } : s)));
  const dirty = JSON.stringify(suites) !== JSON.stringify(settings.testSuites);

  const isPicked = (ep: Endpoint, m: string) => picked.some((p) => p.endpointId === ep.id && p.model === m);
  const toggle = (ep: Endpoint, m: string) =>
    setPicked((p) => (isPicked(ep, m) ? p.filter((x) => !(x.endpointId === ep.id && x.model === m)) : [...p, { endpointId: ep.id, model: m, label: ep.kind === "ds4" ? ep.name : m || ep.name }]));

  const start = async () => {
    setErr("");
    if (dirty) onSaveSuites(suites);
    try {
      const id = await api.runTests(suiteId, picked, unload, thinking);
      setRun({ id, suiteName: suite?.name ?? "", prompts: suite?.prompts ?? [], targets: picked, results: [], status: "running", unload, createdAt: Date.now() });
      setView("results");
    } catch (e) {
      setErr(errText(e));
    }
  };

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal wide tests" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{tx("Model testing")}</h2>
          <button className="icon-btn" onClick={onClose} aria-label={tx("Close")}>
            ✕
          </button>
        </div>
        <div className="tabs">
          <button className={view === "setup" ? "on" : ""} onClick={() => setView("setup")}>{tx("Set up")}</button>
          <button className={view === "results" ? "on" : ""} onClick={() => setView("results")}>{tx("Results")}</button>
        </div>
        <div className="modal-body">
          {err && <div className="error small">{err}</div>}
          {view === "setup" && (
            <div className="tests-setup">
              <section>
                <div className="pop-title">{tx("Prompts")}</div>
                <div className="row">
                  <select value={suiteId} onChange={(e) => setSuiteId(e.target.value)}>
                    {suites.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name}
                      </option>
                    ))}
                  </select>
                  <button
                    className="small-btn"
                    onClick={() => {
                      const s = { id: "suite-" + newId(), name: tx("New set"), prompts: [""] };
                      setSuites((all) => [...all, s]);
                      setSuiteId(s.id);
                    }}
                  >{tx("New set")}</button>
                  {suites.length > 1 && (
                    <button className="small-btn" onClick={() => { const rest = suites.filter((s) => s.id !== suiteId); setSuites(rest); setSuiteId(rest[0].id); }}>{tx("Delete set")}</button>
                  )}
                </div>
                {suite && (
                  <>
                    <input value={suite.name} onChange={(e) => updateSuite({ name: e.target.value })} placeholder={tx("Name")} />
                    {suite.prompts.map((p, i) => (
                      <div className="row prompt-row" key={i}>
                        <textarea rows={2} value={p} placeholder={tx("A prompt you use often")} onChange={(e) => updateSuite({ prompts: suite.prompts.map((x, j) => (j === i ? e.target.value : x)) })} />
                        <button className="icon-btn" title={tx("Remove")} onClick={() => updateSuite({ prompts: suite.prompts.filter((_, j) => j !== i) })}>
                          ✕
                        </button>
                      </div>
                    ))}
                    <button className="link small" onClick={() => updateSuite({ prompts: [...suite.prompts, ""] })}>{tx("+ Add prompt")}</button>
                  </>
                )}
              </section>
              <section>
                <div className="pop-title">{tx("Models")}</div>
                {settings.endpoints.map((ep) => (
                  <div key={ep.id} className="tm-ep">
                    <div className="muted small">{ep.name}</div>
                    {ep.kind === "ds4" ? (
                      <label className="check">
                        <input type="checkbox" checked={isPicked(ep, "")} onChange={() => toggle(ep, "")} /> {ep.name}
                      </label>
                    ) : models[ep.id] === undefined ? (
                      <div className="muted small">{tx("Loading…")}</div>
                    ) : models[ep.id].length === 0 ? (
                      <div className="muted small">{tx("Not running, or no models. It will be started for the test if allowed.")}</div>
                    ) : (
                      models[ep.id].map((m) => (
                        <label key={m} className="check">
                          <input type="checkbox" checked={isPicked(ep, m)} onChange={() => toggle(ep, m)} /> <span className="mono small">{m}</span>
                        </label>
                      ))
                    )}
                  </div>
                ))}
                <div className="pop-title">{tx("Options")}</div>
                <label className="check">
                  <input type="checkbox" checked={unload} onChange={(e) => setUnload(e.target.checked)} />{" "}{tx("Unload each model after its turn, to free memory")}</label>
                <label className="field">{tx("Thinking")}<select value={thinking} onChange={(e) => setThinking(e.target.value)}>
                    <option value="">{tx("Model default")}</option>
                    <option value="on">{tx("On")}</option>
                    <option value="off">{tx("Off")}</option>
                  </select>
                </label>
                <p className="muted small">{tx("Models run one after another, so only one is in memory at a time.")}</p>
              </section>
            </div>
          )}
          {view === "results" && (
            <>
              {run ? <Results run={run} onRate={async (t, p, r) => setRun(await api.rateTestResult(run.id, t, p, r))} /> : <div className="muted">{tx("Run a test, or open one from the list below.")}</div>}
              {history.length > 0 && (
                <div className="tm-history">
                  <div className="pop-title">{tx("Earlier runs")}</div>
                  {history.map((h) => (
                    <div key={h.id} className="row hist-row">
                      <button className="link grow left" onClick={async () => setRun(await api.getTestRun(h.id))}>{tx("{suiteName} · {models} models · {prompts} prompts", { suiteName: h.suiteName, models: h.models, prompts: h.prompts })}</button>
                      <span className="muted small">{h.status === "running" ? tx("running") : timeAgo(h.createdAt)}</span>
                      <button className="icon-btn" title={tx("Delete")} onClick={async () => { await api.deleteTestRun(h.id); setHistory((x) => x.filter((y) => y.id !== h.id)); if (run?.id === h.id) setRun(null); }}>
                        ✕
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </>
          )}
        </div>
        <div className="modal-foot">
          {view === "setup" && dirty && (
            <button className="secondary" onClick={() => onSaveSuites(suites)}>{tx("Save prompts")}</button>
          )}
          <span className="grow" />
          {run?.status === "running" ? (
            <button className="secondary" onClick={() => void api.stopTests(run.id)}>{tx("Stop test")}</button>
          ) : (
            view === "setup" && (
              <button className="primary" disabled={!picked.length || !suite?.prompts.some((p) => p.trim())} onClick={() => void start()}>{tx("Run")}{" "}{picked.length ? picked.length > 1 ? tx("on {n} models", { n: picked.length }) : tx("on 1 model") : ""}
              </button>
            )
          )}
        </div>
      </div>
    </div>
  );
}

function Results({ run, onRate }: { run: TestRun; onRate: (target: number, prompt: number, rating: number) => void }) {
  const [open, setOpen] = useState<string | null>(null);
  const summary = useMemo(
    () =>
      run.targets.map((_, ti) => {
        const rs = run.results.filter((r) => r.target === ti && r.stats);
        const avg = (f: (x: NonNullable<(typeof rs)[0]["stats"]>) => number) => (rs.length ? rs.reduce((s, r) => s + f(r.stats!), 0) / rs.length : 0);
        return {
          tps: avg((s) => s.tokensPerSec),
          ttft: avg((s) => s.ttftMs),
          score: run.results.filter((r) => r.target === ti).reduce((s, r) => s + r.rating, 0),
          errors: run.results.filter((r) => r.target === ti && r.error).length,
        };
      }),
    [run],
  );
  const result = (t: number, p: number) => run.results.find((r) => r.target === t && r.prompt === p);
  return (
    <div className="tm-results">
      <div className="row">
        <b className="grow">{run.suiteName}</b>
        <span className="muted small">{run.status === "running" ? run.current || tx("Running…") : run.status === "stopped" ? tx("Stopped") : tx("Finished")}</span>
      </div>
      <div className="tm-grid" style={{ gridTemplateColumns: `minmax(160px, 1fr) repeat(${run.targets.length}, minmax(220px, 1.4fr))` }}>
        <div className="tm-h" />
        {run.targets.map((t, ti) => (
          <div className="tm-h" key={ti}>
            <div className="mem-name">{t.label}</div>
            <div className="muted small">
              {summary[ti].tps ? tx("{v0} tok/s · {v1}s first token", { v0: summary[ti].tps.toFixed(1), v1: (summary[ti].ttft / 1000).toFixed(1) }) : "—"}
              {summary[ti].score !== 0 && tx(" · score {v0}{score}", { v0: summary[ti].score > 0 ? "+" : "", score: summary[ti].score })}
              {summary[ti].errors > 0 && tx(" · {errors} failed", { errors: summary[ti].errors })}
            </div>
          </div>
        ))}
        {run.prompts.map((p, pi) => (
          <div className="tm-row" key={pi} style={{ display: "contents" }}>
            <div className="tm-prompt">{p}</div>
            {run.targets.map((_, ti) => {
              const r = result(ti, pi);
              const key = `${ti}-${pi}`;
              return (
                <div className={"tm-cell" + (open === key ? " open" : "")} key={ti}>
                  {!r ? (
                    <span className="muted small">{run.status === "running" ? tx("waiting…") : "—"}</span>
                  ) : r.error ? (
                    <span className="error small">{r.error}</span>
                  ) : (
                    <>
                      <div className="tm-answer" onClick={() => setOpen(open === key ? null : key)}>
                        <Markdown text={r.answer} />
                      </div>
                      <div className="row gap0 tm-meta">
                        {r.stats && (
                          <span className="muted small grow">{tx("{v1} tok/s · {v3}s", { v1: r.stats.tokensPerSec.toFixed(0), v3: (r.stats.ttftMs / 1000).toFixed(1) })}</span>
                        )}
                        <button className={"icon-btn thumb" + (r.rating === 1 ? " on" : "")} title={tx("Good answer")} onClick={() => onRate(ti, pi, r.rating === 1 ? 0 : 1)}>
                          👍
                        </button>
                        <button className={"icon-btn thumb" + (r.rating === -1 ? " on" : "")} title={tx("Bad answer")} onClick={() => onRate(ti, pi, r.rating === -1 ? 0 : -1)}>
                          👎
                        </button>
                      </div>
                    </>
                  )}
                </div>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
}
