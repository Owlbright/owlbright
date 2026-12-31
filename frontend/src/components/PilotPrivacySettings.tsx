import { useEffect, useState } from "react";
import { isCloud, type DownloadJob, type PilotConfig, type PilotSmallModel, type Settings } from "../types";
import { api, errText, onEvent } from "../api";

interface Props {
  settings: Settings;
  cfg: PilotConfig;
  set: (patch: Partial<PilotConfig>, commit?: boolean) => void;
}

// Privacy, the click finder model and approval timing, under Pilot's
// settings.
export default function PilotPrivacySettings({ settings, cfg, set }: Props) {
  const [newApp, setNewApp] = useState("");
  const [groundModels, setGroundModels] = useState<string[]>([]);
  const hidden = cfg.hiddenApps ?? [];
  const groundEp = cfg.groundEndpointId || cfg.endpointId || settings.activeEndpoint;
  useEffect(() => {
    api.listModels(groundEp).then(setGroundModels).catch(() => setGroundModels([]));
  }, [groundEp]);
  const addHidden = () => {
    const n = newApp.trim();
    if (n && !hidden.some((x) => x.toLowerCase() === n.toLowerCase())) set({ hiddenApps: [...hidden, n] });
    setNewApp("");
  };
  const ep = settings.endpoints.find((e) => e.id === groundEp);
  const [small, setSmall] = useState<PilotSmallModel | null>(null);
  const [job, setJob] = useState<DownloadJob | null>(null);
  const [smallErr, setSmallErr] = useState("");
  useEffect(() => {
    api.pilotSmallModelStatus().then(setSmall).catch(() => {});
  }, []);
  useEffect(() => {
    if (!job || job.status !== "downloading") return;
    return onEvent<DownloadJob>("library:job", (j) => {
      if (j.id !== job.id) return;
      setJob(j);
      if (j.status === "done" && small) {
        // The backend saved it too; keep this window's copy in step so Save doesn't undo it.
        set({ groundEndpointId: small.engine, groundModel: small.model });
        api.pilotSmallModelStatus().then(setSmall).catch(() => {});
      }
    });
  }, [job, small, set]);
  const getSmall = async () => {
    setSmallErr("");
    try {
      const id = await api.installPilotSmallModel();
      setJob({ id, target: "lmstudio", name: small?.name ?? "", done: 0, total: 0, status: "downloading" });
    } catch (e) {
      setSmallErr(errText(e));
    }
  };
  const smallInUse = !!small && cfg.groundEndpointId === small.engine && cfg.groundModel === small.model;

  return (
    <>
      <div className="field-label">Privacy</div>
      <div>
        <div className="field-label">Apps Pilot never sees</div>
        <div className="chips">
          {hidden.map((n) => (
            <span className="chip" key={n}>
              {n}
              <button aria-label={`Remove ${n}`} onClick={() => set({ hiddenApps: hidden.filter((x) => x !== n) })}>
                ×
              </button>
            </span>
          ))}
          {hidden.length === 0 && <span className="muted small">None.</span>}
        </div>
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            addHidden();
          }}
        >
          <input className="grow" value={newApp} onChange={(e) => setNewApp(e.target.value)} placeholder="App name, e.g. Messages" />
          <button className="secondary" type="submit" disabled={!newApp.trim()}>
            Add
          </button>
        </form>
        <span className="muted small">These apps are left out of screenshots and text recognition, and Pilot never reads or uses them.</span>
      </div>
      <label>
        Private mode: only this app
        <input value={cfg.privateApp ?? ""} onChange={(e) => set({ privateApp: e.target.value }, false)} onBlur={() => set({})} placeholder="Off. Type an app name, e.g. Safari" />
        <span className="muted small">When set, Pilot sees only this app's windows (the rest of the screen is blacked out) and won't act anywhere else.</span>
      </label>

      <div className="field-label">Approvals</div>
      <label>
        If I don't answer an approval
        <select value={String(cfg.approvalTimeoutSec ?? 0)} onChange={(e) => set({ approvalTimeoutSec: Number(e.target.value) })}>
          <option value="0">Wait for my answer</option>
          <option value="15">Skip the step after 15 seconds</option>
          <option value="30">Skip the step after 30 seconds</option>
          <option value="60">Skip the step after 1 minute</option>
        </select>
        <span className="muted small">A step that isn't answered in time is skipped, never allowed.</span>
      </label>

      <div className="field-label">Click finder</div>
      {small && (
        <div className="row" style={{ alignItems: "center", gap: 12 }}>
          {smallInUse ? (
            <span className="small">Using {small.name} on this Mac.</span>
          ) : job && job.status === "downloading" ? (
            <span className="small">
              Getting {small.name}
              {job.total > 0 ? `: ${Math.round((job.done / job.total) * 100)}%` : job.message ? `: ${job.message}` : "…"}
            </span>
          ) : (
            <>
              <button type="button" className="secondary" onClick={getSmall} disabled={!!small.problem}>
                {small.installed ? `Use ${small.name}` : `Get ${small.name} (about ${small.sizeGB} GB)`}
              </button>
              <span className="muted small">{small.problem || "A small vision model from Alibaba's Qwen team (Apache 2.0) that runs on this Mac. It finds things on screen and handles routine steps fast."}</span>
            </>
          )}
        </div>
      )}
      {(smallErr || job?.status === "error") && <span className="error small">{smallErr || job?.message}</span>}
      <div className="row">
        <label className="grow">
          Engine
          <select value={cfg.groundEndpointId ?? ""} onChange={(e) => set({ groundEndpointId: e.target.value })}>
            <option value="">Same as Pilot</option>
            {settings.endpoints.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name}
              </option>
            ))}
          </select>
        </label>
        <label className="grow">
          Model
          <input list="pilot-ground-models" value={cfg.groundModel ?? ""} onChange={(e) => set({ groundModel: e.target.value }, false)} onBlur={() => set({})} placeholder="Off" />
          <datalist id="pilot-ground-models">
            {groundModels.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </label>
      </div>
      <span className="muted small">
        A small vision model that finds what Pilot describes on the screen (“the red Record button”) when it isn't in the element list. Other good small models: Holo 3.1 0.8B or 4B
        (H Company, Apache 2.0). Load one in LM Studio or Ollama, then type its name here.
        {ep && isCloud(ep) ? ` ${ep.name} runs in the cloud, so screenshots go there.` : ""}
      </span>

      <div className="field-label">Voice accuracy</div>
      <label className="check">
        <input type="checkbox" checked={!cfg.noWhisperPass} onChange={(e) => set({ noWhisperPass: !e.target.checked })} /> Check spoken tasks again with whisper (needs voice input set up in
        Settings → Voice)
      </label>
      <span className="muted small">After you stop talking, whisper reads the recording again for fewer mistakes. If it takes more than 2 seconds, the live text is used.</span>
    </>
  );
}
