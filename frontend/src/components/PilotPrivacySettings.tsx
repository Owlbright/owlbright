import { useCallback, useEffect, useState } from "react";
import { isCloud, type PilotConfig, type Settings } from "../types";
import { api } from "../api";
import SmallModelCard from "./SmallModelCard";

import { tx } from "../i18n";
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
  const [smallModel, setSmallModel] = useState<{ engine: string; model: string } | null>(null);
  useEffect(() => {
    api.pilotSmallModelStatus().then(setSmallModel).catch(() => {});
  }, []);
  const smallInUse = !!smallModel && cfg.groundEndpointId === smallModel.engine && cfg.groundModel === smallModel.model;
  // The backend saved the choice too; keep this window's copy in step so Save doesn't undo it.
  const smallDone = useCallback((m: { engine: string; model: string }) => set({ groundEndpointId: m.engine, groundModel: m.model }), [set]);

  return (
    <>
      <div className="field-label">{tx("Privacy")}</div>
      <div>
        <div className="field-label">{tx("Apps Pilot never sees")}</div>
        <div className="chips">
          {hidden.map((n) => (
            <span className="chip" key={n}>
              {n}
              <button aria-label={tx("Remove {n}", { n })} onClick={() => set({ hiddenApps: hidden.filter((x) => x !== n) })}>
                ×
              </button>
            </span>
          ))}
          {hidden.length === 0 && <span className="muted small">{tx("None.")}</span>}
        </div>
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            addHidden();
          }}
        >
          <input className="grow" value={newApp} onChange={(e) => setNewApp(e.target.value)} placeholder={tx("App name, e.g. Messages")} />
          <button className="secondary" type="submit" disabled={!newApp.trim()}>{tx("Add")}</button>
        </form>
        <span className="muted small">{tx("These apps are left out of screenshots and text recognition, and Pilot never reads or uses them.")}</span>
      </div>
      <label>{tx("Private mode: only this app")}<input value={cfg.privateApp ?? ""} onChange={(e) => set({ privateApp: e.target.value }, false)} onBlur={() => set({})} placeholder={tx("Off. Type an app name, e.g. Safari")} />
        <span className="muted small">{tx("When set, Pilot sees only this app's windows (the rest of the screen is blacked out) and won't act anywhere else.")}</span>
      </label>

      <div className="field-label">{tx("Approvals")}</div>
      <label>{tx("If I don't answer an approval")}<select value={String(cfg.approvalTimeoutSec ?? 0)} onChange={(e) => set({ approvalTimeoutSec: Number(e.target.value) })}>
          <option value="0">{tx("Wait for my answer")}</option>
          <option value="15">{tx("Skip the step after 15 seconds")}</option>
          <option value="30">{tx("Skip the step after 30 seconds")}</option>
          <option value="60">{tx("Skip the step after 1 minute")}</option>
        </select>
        <span className="muted small">{tx("A step that isn't answered in time is skipped, never allowed.")}</span>
      </label>

      <div className="field-label">{tx("Click finder")}</div>
      <SmallModelCard forPilot inUse={smallInUse} onDone={smallDone} />
      <div className="row">
        <label className="grow">{tx("Engine")}<select value={cfg.groundEndpointId ?? ""} onChange={(e) => set({ groundEndpointId: e.target.value })}>
            <option value="">{tx("Same as Pilot")}</option>
            {settings.endpoints.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name}
              </option>
            ))}
          </select>
        </label>
        <label className="grow">{tx("Model")}<input list="pilot-ground-models" value={cfg.groundModel ?? ""} onChange={(e) => set({ groundModel: e.target.value }, false)} onBlur={() => set({})} placeholder={tx("Off")} />
          <datalist id="pilot-ground-models">
            {groundModels.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
        </label>
      </div>
      <span className="muted small">{tx("A small vision model that finds what Pilot describes on the screen (“the red Record button”) when it isn't in the element list. Other good small models: Holo 3.1 0.8B or 4B (H Company, Apache 2.0). Load one in LM Studio or Ollama, then type its name here.")}{ep && isCloud(ep) ? tx(" {name} runs in the cloud, so screenshots go there.", { name: ep.name }) : ""}
      </span>

      <div className="field-label">{tx("Voice accuracy")}</div>
      <label className="check">
        <input type="checkbox" checked={!cfg.noWhisperPass} onChange={(e) => set({ noWhisperPass: !e.target.checked })} />{" "}{tx("Check spoken tasks again with whisper (needs voice input set up in Settings → Voice)")}</label>
      <span className="muted small">{tx("After you stop talking, whisper reads the recording again for fewer mistakes. If it takes more than 2 seconds, the live text is used.")}</span>
    </>
  );
}
