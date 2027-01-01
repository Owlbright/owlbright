import { useEffect, useState } from "react";
import QRCode from "qrcode";
import type { PhoneStatus, Project, Schedule, ScheduleInfo, Settings, VoiceStatus } from "../types";
import { api, errText, newId, onEvent } from "../api";
import { fmtBytes, timeAgo, timeUntil } from "../lib/format";

import { tx } from "../i18n";
type SP = { s: Settings; setS: (s: Settings) => void };

// ---------- Voice ----------

export function VoiceSettings({ s, setS }: SP) {
  const [vs, setVs] = useState<VoiceStatus | null>(null);
  const [voices, setVoices] = useState<string[]>([]);
  const [err, setErr] = useState("");
  useEffect(() => {
    api.voiceStatus().then(setVs).catch(() => {});
    api.voices().then(setVoices).catch(() => {});
    return onEvent<VoiceStatus>("voice:status", setVs);
  }, []);
  const v = s.voice;
  const setV = (patch: Partial<Settings["voice"]>) => setS({ ...s, voice: { ...v, ...patch } });
  const modelChanged = vs && vs.model !== v.whisperModel;
  return (
    <>
      <div className="field-label">{tx("Speech to text")}</div>
      <p className="muted small">{tx("The microphone button in the message box turns your voice into text with whisper.cpp, running on this Mac. Nothing is sent anywhere.")}</p>
      {vs && (
        <div className="ep-card">
          <div className="row">
            <span className="grow">
              {vs.busy ? (
                <span className="pulse">{vs.busy}</span>
              ) : vs.ready && !modelChanged ? (
                <span className="ok-text">{tx("Ready ({model} model)", { model: vs.model })}</span>
              ) : (
                <span>
                  {!vs.whisperPath ? tx("whisper.cpp isn't installed. ") : ""}
                  {!vs.modelReady || modelChanged ? tx("The {whisperModel} speech model isn't downloaded.", { whisperModel: v.whisperModel }) : ""}
                </span>
              )}
            </span>
            {!vs.busy && (!vs.ready || modelChanged) && (
              <button
                className="primary small-btn"
                onClick={async () => {
                  setErr("");
                  try {
                    await api.saveSettings(s);
                    await api.setupVoice();
                  } catch (e) {
                    setErr(errText(e));
                  }
                }}
              >{tx("Set up")}</button>
            )}
          </div>
          {vs.busy && vs.total > 0 && (
            <span className="mem-bar wide">
              <i style={{ width: `${Math.round((vs.done / vs.total) * 100)}%` }} />
            </span>
          )}
          {vs.busy && vs.total > 100 && <span className="muted small">{tx("{done} of {total}", { done: fmtBytes(vs.done), total: fmtBytes(vs.total) })}</span>}
          {(vs.error || err) && <div className="error small">{vs.error || err}</div>}
          {!vs.whisperPath && !vs.brewPath && <div className="muted small">{tx("Set up uses Homebrew (brew.sh) to install whisper.cpp. Install Homebrew first.")}</div>}
        </div>
      )}
      <div className="row">
        <label className="grow">{tx("Speech model")}<select value={v.whisperModel} onChange={(e) => setV({ whisperModel: e.target.value })}>
            <option value="tiny">{tx("tiny: fastest, rough (75 MB)")}</option>
            <option value="base">{tx("base: good balance, many languages (142 MB)")}</option>
            <option value="base.en">{tx("base.en: English only (142 MB)")}</option>
            <option value="small">{tx("small: more accurate (466 MB)")}</option>
            <option value="small.en">{tx("small.en: English only (466 MB)")}</option>
            <option value="large-v3-turbo-q5_0">{tx("large-v3-turbo: best (547 MB)")}</option>
          </select>
        </label>
        <label style={{ width: 180 }}>{tx("Language")}<select value={v.language} onChange={(e) => setV({ language: e.target.value })}>
            <option value="auto">{tx("Detect")}</option>
            <option value="en">{tx("English")}</option>
            <option value="fr">{tx("French")}</option>
            <option value="ar">{tx("Arabic")}</option>
            <option value="es">{tx("Spanish")}</option>
          </select>
        </label>
      </div>
      {vs?.recommended && (
        <p className="muted small">{tx("Recommended for this Mac:")}{" "}{vs.recommended === "large-v3-turbo-q5_0" ? tx("large-v3-turbo") : vs.recommended}
          {vs.recommended !== v.whisperModel && (
            <>
              {" "}
              <button className="link" onClick={() => setV({ whisperModel: vs.recommended! })}>{tx("Use it")}</button>
            </>
          )}
        </p>
      )}
      <p className="muted small">{tx("The microphone also needs permission: macOS asks the first time. If it was refused, allow Owlbright in System Settings → Privacy & Security → Microphone. macOS Dictation (press Fn twice) works in the message box too.")}</p>

      <div className="field-label">{tx("Read aloud")}</div>
      <div className="row">
        <label className="grow">{tx("Voice")}<select value={v.sayVoice} onChange={(e) => setV({ sayVoice: e.target.value })}>
            <option value="">{tx("System voice")}</option>
            {voices.some((x) => x.startsWith("Kokoro ")) && (
              <optgroup label={tx("Natural voices (Kokoro, on this Mac)")}>
                {voices
                  .filter((x) => x.startsWith("Kokoro "))
                  .map((x) => (
                    <option key={x} value={x}>
                      {x.slice(7)}
                    </option>
                  ))}
              </optgroup>
            )}
            <optgroup label={tx("macOS voices")}>
              {voices
                .filter((x) => !x.startsWith("Kokoro "))
                .map((x) => (
                  <option key={x} value={x}>
                    {x}
                  </option>
                ))}
            </optgroup>
          </select>
        </label>
        <label style={{ width: 180 }}>{tx("Speed (words/min)")}<input type="number" min={0} max={500} step={10} placeholder={tx("Default")} value={v.sayRate || ""} onChange={(e) => setV({ sayRate: Number(e.target.value) || 0 })} />
        </label>
        <button
          className="secondary"
          style={{ alignSelf: "flex-end" }}
          onClick={async () => {
            await api.saveSettings(s);
            await api.speak("This is how answers will sound when read aloud.");
          }}
        >{tx("Try it")}</button>
      </div>
    </>
  );
}

// ---------- Phone ----------

export function PhoneSettings({ s, setS, onApply }: SP & { onApply: () => Promise<void> }) {
  const [ps, setPs] = useState<PhoneStatus | null>(null);
  const [qr, setQr] = useState("");
  const [now, setNow] = useState(Date.now());
  const load = () => api.phoneStatus().then(setPs).catch(() => {});
  useEffect(() => {
    void load();
    const t = setInterval(() => {
      setNow(Date.now());
      void load();
    }, 2000);
    return () => clearInterval(t);
  }, []);
  const url = ps?.nameUrl || ps?.url || "";
  const paired = ps?.devices ?? s.phone.devices;
  const secs = ps?.pairEnds ? Math.max(0, Math.round((ps.pairEnds - now) / 1000)) : 0;
  // While a code is showing, the QR code carries it too (in the part of the
  // address after #, which the browser never sends), so scanning pairs.
  const qrText = url && ps?.pairCode && secs > 0 ? url + "/#pair=" + ps.pairCode : url;
  useEffect(() => {
    if (qrText) QRCode.toDataURL(qrText, { margin: 1, width: 180 }).then(setQr).catch(() => setQr(""));
  }, [qrText]);
  return (
    <>
      <p className="muted small">{tx("Use the models on this Mac from your iPhone, at home or away, through Tailscale. The app only listens on your private Tailscale address; nothing is opened to the internet. Install Tailscale on the Mac and the phone and sign in to the same account.")}</p>
      <label className="check">
        <input type="checkbox" checked={s.phone.enabled} onChange={(e) => setS({ ...s, phone: { ...s.phone, enabled: e.target.checked } })} />{" "}{tx("Allow phone access")}</label>
      <label className="check">
        <input type="checkbox" checked={!!s.phone.allowPilot} onChange={(e) => setS({ ...s, phone: { ...s.phone, allowPilot: e.target.checked } })} />{" "}{tx("Let paired phones give Pilot tasks and answer its questions")}</label>
      <label className="check">
        <input type="checkbox" checked={!!s.phone.https} onChange={(e) => setS({ ...s, phone: { ...s.phone, https: e.target.checked } })} />{" "}{tx("Use HTTPS (for notifications and the microphone)")}</label>
      <p className="muted small">{tx("Uses a certificate from Tailscale. Turn on MagicDNS and HTTPS Certificates in the Tailscale admin console first (DNS page). Tailscale certificates are public: your Mac's Tailscale name (like my-mac.tail1234.ts.net) appears in public certificate logs. Nothing else is shared, and the page still only answers inside your Tailscale network.")}</p>
      <label style={{ width: 160 }}>{tx("Port")}<input type="number" value={s.phone.port} onChange={(e) => setS({ ...s, phone: { ...s.phone, port: Number(e.target.value) } })} />
      </label>
      {(s.phone.enabled !== !!ps?.running || (ps?.running && ps.url && !ps.url.endsWith(":" + s.phone.port)) || (ps?.running && !!s.phone.https !== (!!ps.https || !!ps.httpsError))) && (
        <button className="primary small-btn" onClick={() => void onApply().then(load)}>{tx("Apply")}</button>
      )}
      {ps?.error && <div className="error small">{ps.error}</div>}
      {ps?.httpsError && <div className="error small">{ps.httpsError}</div>}
      {ps?.running && (
        <div className="ep-card phone-card">
          <div className="row">
            {qr && <img src={qr} alt={tx("QR code for the phone address")} width={140} height={140} />}
            <div className="grow">
              <div className="field-label">{tx("On your phone, open")}</div>
              <div className="mono">{url}</div>
              {ps.nameUrl && <div className="muted small mono">{tx("or {url}", { url: ps.url })}</div>}
              <p className="muted small">{ps.pairCode && secs > 0
                ? tx("Scan the code with the phone's camera: it opens Owlbright and pairs the phone. Then use Share → Add to Home Screen to get an app icon.")
                : tx("Scan the code with the iPhone camera. Then use Share → Add to Home Screen to get an app icon.")}</p>
              {ps.https
                ? <p className="muted small">{tx("On the phone, tap ⚙︎ to turn on notifications. On iPhone, open Owlbright from the Home Screen icon first.")}</p>
                : <p className="muted small">{tx("Notifications and the microphone on the phone need HTTPS.")}</p>}
              {ps.pairCode && secs > 0 ? (
                <div className="pair-code">
                  <span className="mono">{ps.pairCode}</span>
                  <span className="muted small">{tx("Type this code on the phone. Valid for {v1}:{v3}.", { v1: Math.floor(secs / 60), v3: String(secs % 60).padStart(2, "0") })}</span>
                </div>
              ) : (
                <button className="primary small-btn" onClick={() => api.startPairing().then(setPs)}>{tx("Pair a phone")}</button>
              )}
            </div>
          </div>
        </div>
      )}
      <div className="field-label">{tx("Paired phones")}</div>
      {paired.length === 0 && <div className="muted small">{tx("None yet.")}</div>}
      {paired.map((d) => (
        <div className="row hist-row" key={d.id}>
          <span className="grow">{d.name}</span>
          <span className="muted small">{tx("last used {lastSeen}", { lastSeen: timeAgo(d.lastSeen) })}</span>
          <button
            className="small-btn"
            onClick={async () => {
              const saved = await api.removeDevice(d.id);
              setS({ ...s, phone: { ...s.phone, devices: saved.phone.devices } });
              void load();
            }}
          >{tx("Sign out")}</button>
        </div>
      ))}
    </>
  );
}

// ---------- Schedules ----------

const DAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

export function ScheduleSettings({ s, setS }: SP) {
  const [info, setInfo] = useState<ScheduleInfo[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [err, setErr] = useState("");
  const load = () => api.scheduleInfo().then(setInfo).catch(() => {});
  useEffect(() => {
    void load();
    api.listProjects().then(setProjects).catch(() => {});
    return onEvent("schedules:changed", () => void load());
  }, []);
  const setSc = (id: string, patch: Partial<Schedule>) => setS({ ...s, schedules: s.schedules.map((x) => (x.id === id ? { ...x, ...patch } : x)) });
  return (
    <>
      <p className="muted small">{tx("Run a prompt every day, every few hours, or for each new file in a folder. Each run is saved as a chat. Schedules only run while Owlbright is open.")}</p>
      {s.schedules.map((sc) => {
        const i = info.find((x) => x.id === sc.id);
        return (
          <div className="ep-card" key={sc.id}>
            <div className="row">
              <label className="check grow">
                <input type="checkbox" checked={sc.enabled} onChange={(e) => setSc(sc.id, { enabled: e.target.checked })} />
                <input className="grow" value={sc.name} onChange={(e) => setSc(sc.id, { name: e.target.value })} placeholder={tx("Name")} />
              </label>
              <button
                className="small-btn"
                disabled={i?.running}
                onClick={async () => {
                  setErr("");
                  try {
                    await api.saveSettings(s);
                    await api.runScheduleNow(sc.id);
                    void load();
                  } catch (e) {
                    setErr(errText(e));
                  }
                }}
              >
                {i?.running ? tx("Running…") : tx("Run now")}
              </button>
              <button className="link danger" onClick={() => setS({ ...s, schedules: s.schedules.filter((x) => x.id !== sc.id) })}>{tx("Remove")}</button>
            </div>
            <div className="segmented" role="radiogroup" aria-label={tx("What runs")}>
              <button role="radio" aria-checked={sc.action !== "pilot"} className={sc.action !== "pilot" ? "on" : ""} onClick={() => setSc(sc.id, { action: "" })}>{tx("Ask the model")}</button>
              <button role="radio" aria-checked={sc.action === "pilot"} className={sc.action === "pilot" ? "on" : ""} onClick={() => setSc(sc.id, { action: "pilot" })}>{tx("Pilot task")}</button>
            </div>
            <textarea rows={3} value={sc.prompt} placeholder={sc.action === "pilot" ? tx("What should Pilot do on this Mac? e.g. Export today's notes as PDF to the Desktop") : tx("What should the model do?")} onChange={(e) => setSc(sc.id, { prompt: e.target.value })} />
            {sc.action === "pilot" && <p className="muted small">{tx("Pilot uses the screen, so it still asks before risky steps. If you're away, the task waits for you at the first question. Results go to Pilot's history.")}</p>}
            <div className="row">
              <label>{tx("When")}<select value={sc.kind} onChange={(e) => setSc(sc.id, { kind: e.target.value as Schedule["kind"] })}>
                  <option value="daily">{tx("Every day at")}</option>
                  <option value="interval">{tx("Every few minutes or hours")}</option>
                  <option value="folder">{tx("When a file appears in a folder")}</option>
                </select>
              </label>
              {sc.kind === "daily" && (
                <label style={{ width: 120 }}>{tx("Time")}<input type="time" value={sc.time} onChange={(e) => setSc(sc.id, { time: e.target.value })} />
                </label>
              )}
              {sc.kind === "interval" && (
                <label style={{ width: 160 }}>{tx("Every (minutes)")}<input type="number" min={5} step={5} value={sc.intervalMinutes} onChange={(e) => setSc(sc.id, { intervalMinutes: Number(e.target.value) })} />
                </label>
              )}
              {sc.kind === "folder" && (
                <label className="grow">{tx("Folder")}<div className="row">
                    <input className="grow mono" value={sc.folder} placeholder={tx("~/Downloads/inbox")} onChange={(e) => setSc(sc.id, { folder: e.target.value })} />
                    <button className="small-btn" onClick={async () => { const f = await api.chooseFolder(); if (f) setSc(sc.id, { folder: f }); }}>{tx("Choose…")}</button>
                  </div>
                </label>
              )}
            </div>
            {sc.kind === "daily" && (
              <div className="seg days">
                {DAYS.map((d, n) => (
                  <button key={d} className={sc.days.length === 0 || sc.days.includes(n) ? "on" : ""} onClick={() => {
                    const all = sc.days.length === 0 ? [0, 1, 2, 3, 4, 5, 6] : sc.days;
                    const next = all.includes(n) ? all.filter((x) => x !== n) : [...all, n].sort();
                    setSc(sc.id, { days: next.length === 7 ? [] : next });
                  }}>
                    {d}
                  </button>
                ))}
              </div>
            )}
            <div className="row">
              <label className="grow">{tx("Model")}<select value={sc.endpointId} onChange={(e) => setSc(sc.id, { endpointId: e.target.value })}>
                  {s.endpoints.map((e) => (
                    <option key={e.id} value={e.id}>
                      {e.name}
                    </option>
                  ))}
                </select>
              </label>
              <label className="grow">{tx("Model name")}<input className="mono" value={sc.model} placeholder={tx("Endpoint default")} onChange={(e) => setSc(sc.id, { model: e.target.value })} />
              </label>
              <label className="grow">{tx("Project")}<select value={sc.projectId ?? ""} onChange={(e) => setSc(sc.id, { projectId: e.target.value || undefined })}>
                  <option value="">{tx("None")}</option>
                  {projects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            <div className="row">
              <label className="check grow">
                <input type="checkbox" checked={sc.notify} onChange={(e) => setSc(sc.id, { notify: e.target.checked })} />{" "}{tx("Show a notification when it's done")}</label>
              {i && (
                <span className="muted small">
                  {i.lastRun ? tx("Last run {lastRun}{v1}", { lastRun: timeAgo(i.lastRun), v1: i.lastStatus && i.lastStatus !== "ok" ? `: ${i.lastStatus}` : "" }) : tx("Not run yet")}
                  {i.nextRun && sc.enabled ? tx(" · next {nextRun}", { nextRun: timeUntil(i.nextRun) }) : ""}
                </span>
              )}
            </div>
          </div>
        );
      })}
      {err && <div className="error small">{err}</div>}
      <button
        className="secondary"
        onClick={() =>
          setS({
            ...s,
            schedules: [
              ...s.schedules,
              { id: "sch-" + newId(), name: tx("Morning brief"), enabled: true, prompt: "", endpointId: s.activeEndpoint, model: "", kind: "daily", time: "08:00", days: [], intervalMinutes: 60, folder: "", notify: true },
            ],
          })
        }
      >{tx("Add schedule")}</button>
    </>
  );
}
