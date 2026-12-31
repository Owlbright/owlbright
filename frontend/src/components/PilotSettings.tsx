import { useEffect, useState } from "react";
import { cloudCompany, isCLI, isCloud, type LiveConfig, type LiveState, type PilotConfig, type PilotMode, type Settings } from "../types";
import { api, onEvent } from "../api";
import PilotPrivacySettings from "./PilotPrivacySettings";

import { tx } from "../i18n";
interface Props {
  settings: Settings;
  cfg: PilotConfig;
  // commit saves right away (Pilot panel) or stages the change (Settings).
  onChange: (cfg: PilotConfig, commit: boolean) => void;
}

// Pilot's options, shared by the Pilot panel and Settings > Pilot & privacy.
export default function PilotSettings({ settings, cfg, onChange }: Props) {
  const [models, setModels] = useState<string[]>([]);
  const [newApp, setNewApp] = useState("");
  const epId = cfg.endpointId || settings.activeEndpoint;
  useEffect(() => {
    api.listModels(epId).then(setModels).catch(() => setModels([]));
  }, [epId]);
  const set = (patch: Partial<PilotConfig>, commit = true) => onChange({ ...cfg, ...patch }, commit);
  const never = cfg.neverApps ?? [];
  const addApp = () => {
    const n = newApp.trim();
    if (n && !never.some((x) => x.toLowerCase() === n.toLowerCase())) set({ neverApps: [...never, n] });
    setNewApp("");
  };

  return (
    <div className="pilot-settings">
      <label className="check">
        <input type="checkbox" checked={cfg.enabled} onChange={(e) => set({ enabled: e.target.checked })} />{" "}{tx("Turn on Pilot")}</label>

      <label>{tx("Mode")}<select value={cfg.mode ?? ""} onChange={(e) => set({ mode: e.target.value as PilotMode })}>
          <option value="">{tx("Drive: uses the mouse and keyboard like you would")}</option>
          <option value="background">{tx("Background: never moves the pointer, keeps going while you work")}</option>
          <option value="dryrun">{tx("Dry run: shows what it would do, changes nothing")}</option>
          <option value="guide">{tx("Guide: points at things, you do the clicking")}</option>
        </select>
        <span className="muted small">{tx("You can also switch from the button in Pilot's bar, or say “background mode”.")}</span>
      </label>

      <div className="field-label">{tx("Model")}</div>
      <div className="row">
        <label className="grow">{tx("Engine")}<select value={cfg.endpointId} onChange={(e) => set({ endpointId: e.target.value, model: "" })}>
            <option value="">{tx("Same as the chat")}</option>
            {settings.endpoints.map((ep) => (
              <option key={ep.id} value={ep.id}>
                {ep.name}
              </option>
            ))}
          </select>
        </label>
        {cfg.endpointId && (
          <label className="grow">{tx("Model")}<input list="pilot-models" value={cfg.model} onChange={(e) => set({ model: e.target.value }, false)} onBlur={() => set({})} placeholder={tx("Pick the best one for me")} />
            <datalist id="pilot-models">
              {models.map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
          </label>
        )}
      </div>
      {(() => {
        const ep = settings.endpoints.find((e) => e.id === epId);
        return ep && isCloud(ep) ? (
          <p className="muted small">{tx("{name} runs in the cloud: what Pilot sees on your screen, including screenshots, is sent to {ep} and{v5}", { name: ep.name, ep: cloudCompany(ep), v5: " " })}{isCLI(ep) ? tx("counts toward your own plan.") : tx("billed to your API account.")}
          </p>
        ) : null;
      })()}
      <p className="muted small">{tx("Pilot needs a model that can see images. With LM Studio and no model chosen, it picks your best vision model. DeepSeek V4 Flash (ds4) is text only, so set Screenshots to Never with it.")}</p>
      <label>{tx("Quick steps model")}<select
          value={cfg.fastModel === "" || cfg.fastModel === "off" ? "off" : cfg.fastModel === "auto" ? "auto" : "custom"}
          onChange={(e) => set({ fastModel: e.target.value === "custom" ? models.find((m) => m !== cfg.model) ?? "" : e.target.value })}
        >
          <option value="auto">{tx("Automatic (recommended)")}</option>
          <option value="off">{tx("Off: always use the main model")}</option>
          <option value="custom">{tx("Choose…")}</option>
        </select>
        <span className="muted small">{tx("A small model handles routine steps fast; the main model takes over after a mistake.")}</span>
      </label>
      {cfg.fastModel !== "" && cfg.fastModel !== "off" && cfg.fastModel !== "auto" && (
        <label>{tx("Quick steps model name")}<input list="pilot-models" value={cfg.fastModel} onChange={(e) => set({ fastModel: e.target.value }, false)} onBlur={() => set({})} />
        </label>
      )}

      <div className="field-label">{tx("Voice and feedback")}</div>
      <label className="check">
        <input type="checkbox" checked={cfg.handsFree} onChange={(e) => set({ handsFree: e.target.checked })} />{" "}{tx("Listen as soon as the bar opens (⌥Space)")}</label>
      <label className="check">
        <input type="checkbox" checked={!!cfg.readAloud} onChange={(e) => set({ readAloud: e.target.checked })} />{" "}{tx("Read the result aloud (always on for spoken tasks)")}</label>
      <label className="check">
        <input type="checkbox" checked={cfg.showMarker} onChange={(e) => set({ showMarker: e.target.checked })} />{" "}{tx("Show where Pilot is about to click")}</label>

      <div>
        <div className="field-label">{tx("Remembered preferences")}</div>
        <div className="chips">
          {(cfg.preferences ?? []).map((p) => (
            <span className="chip" key={p}>
              {p}
              <button aria-label={tx("Forget {p}", { p })} onClick={() => set({ preferences: (cfg.preferences ?? []).filter((x) => x !== p) })}>
                ×
              </button>
            </span>
          ))}
          {(cfg.preferences ?? []).length === 0 && <span className="muted small">{tx("Nothing yet.")}</span>}
        </div>
        <span className="muted small">{tx("When you tell Pilot something lasting, like “always use Apple Mail for email”, it remembers it here and follows it in every task.")}</span>
      </div>

      <div className="field-label">{tx("Safety")}</div>
      <label>{tx("Ask before")}<select value={cfg.askBefore} onChange={(e) => set({ askBefore: e.target.value as PilotConfig["askBefore"] })}>
          <option value="risky">{tx("Risky steps: send, delete, buy, post…")}</option>
          <option value="every">{tx("Every step")}</option>
        </select>
      </label>
      <p className="muted small">{tx("Pilot never types passwords. In Mail, messaging apps and banking or payment pages it asks before every click and keystroke. Press Esc or say “stop” at any time.")}</p>
      <div>
        <div className="field-label">{tx("Apps Pilot never touches")}</div>
        <div className="chips">
          {never.map((n) => (
            <span className="chip" key={n}>
              {n}
              <button aria-label={tx("Remove {n}", { n })} onClick={() => set({ neverApps: never.filter((x) => x !== n) })}>
                ×
              </button>
            </span>
          ))}
          {never.length === 0 && <span className="muted small">{tx("None. Pilot can use any app.")}</span>}
        </div>
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            addApp();
          }}
        >
          <input className="grow" value={newApp} onChange={(e) => setNewApp(e.target.value)} placeholder={tx("App name, e.g. Banking")} />
          <button className="secondary" type="submit" disabled={!newApp.trim()}>{tx("Add")}</button>
        </form>
        <span className="muted small">{tx("Pilot won't click or type in these apps, even when you ask. Password managers are listed by default.")}</span>
      </div>

      <LiveSettings live={cfg.live} onChange={(live, commit) => set({ live }, commit)} />
      <PilotPrivacySettings settings={settings} cfg={cfg} set={set} />

      <div className="field-label">{tx("Speed and limits")}</div>
      <label className="check">
        <input type="checkbox" checked={!!cfg.stream} onChange={(e) => set({ stream: e.target.checked })} />{" "}{tx("Act while the model is still writing (faster)")}</label>
      <div className="row">
        <label className="grow">{tx("Screenshots")}<select value={cfg.screenshots} onChange={(e) => set({ screenshots: e.target.value as PilotConfig["screenshots"] })}>
            <option value="auto">{tx("When needed (recommended)")}</option>
            <option value="always">{tx("Every step (slower)")}</option>
            <option value="never">{tx("Never (element list only)")}</option>
          </select>
        </label>
        <label style={{ width: 150 }}>{tx("Check in after")}<input type="number" min={20} max={500} value={cfg.maxSteps} onChange={(e) => set({ maxSteps: Number(e.target.value) || 200 }, false)} onBlur={() => set({})} />
        </label>
      </div>
      <span className="muted small">{tx("Pilot asks before going past this many steps, and hands back control when it seems stuck.")}</span>
      <label className="check">
        <input type="checkbox" checked={cfg.thinking === "on"} onChange={(e) => set({ thinking: e.target.checked ? "on" : "off" })} />{" "}{tx("Let the model think before each step (slower)")}</label>
    </div>
  );
}

const liveDefaults: LiveConfig = { provider: "", model: "", idleMinutes: 0 };

// Live mode: off by default. It streams the voice and the whole screen to
// Google or OpenAI, so the warning stays visible next to the switch.
function LiveSettings({ live, onChange }: { live?: LiveConfig; onChange: (live: LiveConfig, commit: boolean) => void }) {
  const cfg = { ...liveDefaults, ...live };
  const provider = cfg.provider === "openai" ? "openai" : "gemini";
  const company = provider === "openai" ? "OpenAI" : "Google";
  const [state, setState] = useState<LiveState | null>(null);
  const [key, setKey] = useState("");
  const [msg, setMsg] = useState("");
  const refresh = () => api.liveStatus().then(setState).catch(() => setState(null));
  useEffect(() => {
    refresh();
    return onEvent<LiveState>("live:state", setState);
  }, [provider]);
  const set = (patch: Partial<LiveConfig>, commit = true) => onChange({ ...cfg, ...patch }, commit);
  const saveKey = async () => {
    try {
      await api.setLiveKey(provider, key.trim());
      setKey("");
      setMsg(key.trim() ? tx("Saved in the Keychain.") : tx("Removed."));
      refresh();
    } catch (e) {
      setMsg(String(e));
    }
  };
  const toggle = async () => {
    setMsg("");
    try {
      if (state?.on) await api.liveStop();
      else await api.liveStart();
    } catch (e) {
      setMsg(String(e));
    }
    refresh();
  };

  return (
    <>
      <div className="field-label">{tx("Live mode")}</div>
      <p className="muted small">{tx("Talk while Pilot watches the screen and works, without waiting for each task to finish. Live mode streams your voice and the whole screen to {company} while it's on. It costs more than normal requests. Turn it on and off with the wave button in the Pilot bar; Esc or saying “stop” turns it off.", { company })}</p>
      <div className="row">
        <label className="grow">{tx("Service")}<select value={provider} onChange={(e) => set({ provider: e.target.value as LiveConfig["provider"], model: "" })}>
            <option value="gemini">{tx("Google Gemini Live")}</option>
            <option value="openai">{tx("OpenAI Realtime")}</option>
          </select>
        </label>
        <label className="grow">{tx("Model")}<input value={cfg.model} onChange={(e) => set({ model: e.target.value }, false)} onBlur={() => set({})} placeholder={provider === "openai" ? tx("gpt-realtime-2.1") : tx("gemini-live-1")} />
        </label>
        <label style={{ width: 150 }}>{tx("Off after (minutes idle)")}<input type="number" min={1} max={120} value={cfg.idleMinutes || 10} onChange={(e) => set({ idleMinutes: Number(e.target.value) || 10 }, false)} onBlur={() => set({})} />
        </label>
      </div>
      <form
        className="row"
        onSubmit={(e) => {
          e.preventDefault();
          saveKey();
        }}
      >
        <input
          className="grow"
          type="password"
          autoComplete="off"
          value={key}
          onChange={(e) => setKey(e.target.value)}
          placeholder={state?.keySource === "saved" ? tx("Key saved. Paste a new one to replace it.") : state?.keySource === "endpoint" ? tx("Using the key of your {company} model", { company }) : tx("{company} API key", { company })}
        />
        <button className="secondary" type="submit" disabled={!key.trim() && state?.keySource !== "saved"}>
          {key.trim() || state?.keySource !== "saved" ? tx("Save key") : tx("Remove key")}
        </button>
      </form>
      <div className="row">
        <button className="secondary" onClick={toggle} disabled={!state?.keySource && !state?.on}>
          {state?.on ? tx("Turn Live mode off") : tx("Turn Live mode on")}
        </button>
        {msg && <span className="muted small">{msg}</span>}
        {!msg && state?.error && <span className="muted small">{state.error}</span>}
      </div>
    </>
  );
}
