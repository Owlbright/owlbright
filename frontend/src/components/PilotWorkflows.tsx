import { useEffect, useState } from "react";
import type { PilotAction, PilotRun, PilotWorkflow } from "../types";
import { api, errText, onEvent } from "../api";

// Save as workflow and Copy timings, shown under a run in History.
export function RunExtras({ run }: { run: PilotRun }) {
  const [name, setName] = useState("");
  const [saving, setSaving] = useState(false);
  const [note, setNote] = useState("");
  const canSave = run.outcome === "done" && (run.actions?.length ?? 0) > 0;
  const copyTimings = async () => {
    try {
      await navigator.clipboard.writeText(await api.pilotTimings(run.id));
      setNote("Timings copied.");
    } catch (e) {
      setNote(errText(e));
    }
  };
  return (
    <div className="row" style={{ flexWrap: "wrap" }}>
      {canSave && !saving && (
        <button className="secondary" onClick={() => { setSaving(true); setName(run.task.slice(0, 40)); }}>
          Save as workflow
        </button>
      )}
      {saving && (
        <form
          className="row grow"
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api.pilotSaveWorkflow(run.id, name.trim());
              setSaving(false);
              setNote("Saved. Find it under Workflows, or say “run workflow " + name.trim() + "”.");
            } catch (err) {
              setNote(errText(err));
            }
          }}
        >
          <input className="grow" autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder="Workflow name" />
          <button className="primary" type="submit" disabled={!name.trim()}>
            Save
          </button>
          <button className="link" type="button" onClick={() => setSaving(false)}>
            Cancel
          </button>
        </form>
      )}
      {(run.timings?.length ?? 0) > 0 && (
        <button className="link small" onClick={() => void copyTimings()}>
          Copy timings
        </button>
      )}
      {note && <span className="muted small">{note}</span>}
    </div>
  );
}

// Saved workflows: run, edit the typed text (use {name} for a value asked
// each run), or delete.
export function Workflows({ canRun }: { canRun: boolean }) {
  const [list, setList] = useState<PilotWorkflow[] | null>(null);
  const [open, setOpen] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [err, setErr] = useState("");
  useEffect(() => {
    api.pilotWorkflows().then(setList).catch(() => setList([]));
    return onEvent<PilotWorkflow[]>("pilot:workflows", setList);
  }, []);
  if (!list) return <div className="muted small">Loading…</div>;
  if (list.length === 0)
    return (
      <div className="empty-note">
        A workflow repeats a finished task's steps without asking the model. Open a task in History and choose Save as workflow.
      </div>
    );
  const update = async (wf: PilotWorkflow) => {
    try {
      const saved = await api.pilotUpdateWorkflow(wf);
      setList(list.map((w) => (w.id === saved.id ? saved : w)));
      setErr("");
    } catch (e) {
      setErr(errText(e));
    }
  };
  const editText = (wf: PilotWorkflow, i: number, key: string, text: string) => {
    const steps = wf.steps.map((s, j): PilotAction => (j === i ? { ...s, args: { ...s.args, [key]: text } } : s));
    setList(list.map((w) => (w.id === wf.id ? { ...wf, steps } : w)));
  };
  return (
    <div className="history">
      {err && <div className="error small">{err}</div>}
      <span className="muted small">
        Each step finds its button or field again by name. If something has changed, Pilot's model takes over from that step. Put a word in braces, like {"{client}"}, in typed
        text to be asked for it each time.
      </span>
      {list.map((wf) => (
        <div key={wf.id} className="history-row done">
          <button className="history-head" onClick={() => setOpen(open === wf.id ? "" : wf.id)} aria-expanded={open === wf.id}>
            <span className="grow ellipsis">{wf.name}</span>
            <span className="muted small">{wf.steps.length} steps</span>
          </button>
          {open === wf.id && (
            <div className="history-body">
              <p className="muted small">From: {wf.task}</p>
              <ol>
                {wf.steps.map((s, i) => {
                  const textKey = ["text", "body", "title", "subject", "url"].find((k) => typeof s.args?.[k] === "string");
                  return (
                    <li key={i}>
                      <span className="grow">
                        {s.desc}
                        {textKey && (
                          <input
                            className="grow"
                            value={String(s.args[textKey])}
                            onChange={(e) => editText(wf, i, textKey, e.target.value)}
                            onBlur={() => void update(list.find((w) => w.id === wf.id) ?? wf)}
                            aria-label={`Text for step ${i + 1}`}
                          />
                        )}
                      </span>
                      <button
                        className="link small danger"
                        onClick={() => void update({ ...wf, steps: wf.steps.filter((_, j) => j !== i) })}
                        aria-label={`Remove step ${i + 1}`}
                      >
                        Remove
                      </button>
                    </li>
                  );
                })}
              </ol>
              {wf.placeholders.map((p) => (
                <label key={p}>
                  {p}
                  <input value={values[p.toLowerCase()] ?? ""} onChange={(e) => setValues({ ...values, [p.toLowerCase()]: e.target.value })} />
                </label>
              ))}
              <div className="row">
                <span className="grow" />
                <button className="link danger" onClick={() => void api.pilotDeleteWorkflow(wf.id).then(() => setList(list.filter((w) => w.id !== wf.id)))}>
                  Delete
                </button>
                <button
                  className="primary"
                  disabled={!canRun}
                  onClick={() => void api.pilotRunWorkflow(wf.id, values).catch((e) => setErr(errText(e)))}
                >
                  Run
                </button>
              </div>
            </div>
          )}
        </div>
      ))}
    </div>
  );
}
