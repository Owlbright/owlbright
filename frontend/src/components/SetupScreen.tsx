import { useEffect, useState } from "react";
import type { Settings, SetupStatus } from "../types";
import SmallModelCard from "./SmallModelCard";
import { api, errText } from "../api";

import { tx } from "../i18n";
interface Props {
  settings: Settings;
  onDone: (s: Settings, openPilot: boolean) => void;
  onLibrary: () => void;
}

const gb = (b: number) => (b ? `${Math.round(b / 2 ** 30)} GB` : "");

// First run: find the models on this Mac, pick one, and offer Pilot.
export default function SetupScreen({ onDone, onLibrary }: Props) {
  const [st, setSt] = useState<SetupStatus | null>(null);
  const [pick, setPick] = useState(-1);
  const [pilot, setPilot] = useState(true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const check = async () => {
    setErr("");
    setBusy(true);
    try {
      const s = await api.setupStatus();
      setSt(s);
      setPick((p) => (p >= 0 && p < s.models.length ? p : s.recommended));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    void check();
  }, []);

  const chosen = st && pick >= 0 ? st.models[pick] : null;
  const anyVision = !!st?.models.some((m) => m.vision);

  const finish = async (skip = false) => {
    setErr("");
    setBusy(true);
    try {
      let saved = await api.finishSetup(skip || !chosen ? "" : chosen.endpointId, skip || !chosen ? "" : chosen.model);
      const wantPilot = !skip && pilot && anyVision;
      if (wantPilot) {
        const vision = chosen?.vision ? chosen : st?.models.find((m) => m.vision);
        saved = await api.saveSettings({
          ...saved,
          pilot: { ...saved.pilot, enabled: true, ...(vision ? { endpointId: vision.endpointId, model: vision.endpointId === chosen?.endpointId && chosen.vision ? chosen.model : saved.pilot.model } : {}) },
        });
      }
      onDone(saved, wantPilot);
    } catch (e) {
      setErr(errText(e));
      setBusy(false);
    }
  };

  return (
    <div className="setup">
      <div className="setup-card">
        <div className="setup-logo">O</div>
        <h1>{tx("Welcome to Owlbright")}</h1>
        <p className="muted">{tx("Chat with AI models and let them use your apps. Everything runs on this Mac, so what you type stays here.")}</p>

        <section>
          <div className="setup-step">
            <span className="num">1</span>
            <strong className="grow">{tx("Choose a model")}</strong>
            <button className="link" disabled={busy} onClick={() => void check()}>
              {busy && !st ? tx("Looking…") : tx("Check again")}
            </button>
          </div>
          {!st && <p className="muted small">{tx("Looking for LM Studio, Ollama and ds4 on this Mac…")}</p>}
          {st && !anyVision && <SmallModelCard starter onDone={() => void check()} />}
          {st && (
            <>
              <div className="setup-engines">
                {st.engines.map((e) => (
                  <span key={e.id} className={`engine ${e.running ? "on" : e.installed ? "idle" : "off"}`}>
                    <span className="dot" />
                    {e.name}
                    <span className="muted small">{e.running ? tx("running") : e.installed ? tx("installed, not running") : tx("not installed")}</span>
                  </span>
                ))}
              </div>
              {st.models.length > 0 && (
                <div className="setup-models" role="radiogroup" aria-label={tx("Model")}>
                  {st.models.map((m, i) => (
                    <button key={m.endpointId + m.model} role="radio" aria-checked={pick === i} className={`setup-model ${pick === i ? "on" : ""}`} onClick={() => setPick(i)}>
                      <span className="radio" />
                      <span className="grow">
                        <span className="name">
                          {m.name}
                          {i === st.recommended && <span className="rec">{tx("Recommended")}</span>}
                        </span>
                        <span className="muted small">
                          {m.engine}
                          {m.sizeBytes ? ` · ${gb(m.sizeBytes)}` : ""}
                          {m.vision ? tx(" · sees images") : tx(" · text only")}
                        </span>
                        {m.note && <span className="muted small">{tx(m.note)}</span>}
                      </span>
                    </button>
                  ))}
                </div>
              )}
              {st.advice && anyVision && <p className="setup-advice">{st.advice}</p>}
              <div className="row">
                <span className="muted small grow">{tx("This Mac has {ramBytes} of memory. Models up to about {v3} run comfortably.", { ramBytes: gb(st.ramBytes), v3: gb(st.ramBytes * 0.6) })}</span>
                <button className="secondary" onClick={onLibrary}>{tx("Get models")}</button>
              </div>
            </>
          )}
        </section>

        <section>
          <div className="setup-step">
            <span className="num">2</span>
            <strong className="grow">{tx("Pilot")}</strong>
          </div>
          <label className={`check ${anyVision ? "" : "disabled"}`}>
            <input type="checkbox" disabled={!anyVision} checked={pilot && anyVision} onChange={(e) => setPilot(e.target.checked)} />{" "}{tx("Let the model use apps on this Mac")}</label>
          <p className="muted small">
            {anyVision
              ? tx("Press ⌥Space anywhere and say what you want, like “make a note with a shopping list”. Pilot asks before anything risky and never types passwords. Next, macOS asks you to allow it to control the Mac and see the screen.")
              : tx("Pilot needs a model that can see images. Set up the recommended model above, or turn Pilot on later.")}
          </p>
        </section>

        {err && <div className="error small">{err}</div>}
        <div className="row setup-foot">
          <button className="link" disabled={busy} onClick={() => void finish(true)}>{tx("Skip for now")}</button>
          <span className="grow" />
          <button className="primary big" disabled={busy || !st} onClick={() => void finish()}>
            {chosen ? tx("Start using Owlbright") : tx("Continue without a model")}
          </button>
        </div>
      </div>
    </div>
  );
}
