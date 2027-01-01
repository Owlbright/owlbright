import { useEffect, useState } from "react";
import { api, errText } from "../api";
import { tx } from "../i18n";
import type { CLIStatus, Settings } from "../types";
import { Copy, Snippet } from "./ExtraSettings";
import { shortPath } from "./CodingModal";

// Settings → Coding: coding agents Owlbright runs for you, and your local
// models in coding tools.
export default function CodingSettings({ s, setS }: { s: Settings; setS: (s: Settings) => void }) {
  const [err, setErr] = useState("");
  const coding = s.coding ?? {};
  const folders = coding.folders ?? [];
  const add = async () => {
    setErr("");
    try {
      const p = await api.addCodingFolder();
      if (p && !folders.includes(p)) setS({ ...s, coding: { ...coding, folders: [...folders, p] } });
    } catch (e) {
      setErr(errText(e));
    }
  };
  const remove = async (p: string) => {
    setErr("");
    try {
      await api.removeCodingFolder(p);
      setS({ ...s, coding: { ...coding, folders: folders.filter((f) => f !== p) } });
    } catch (e) {
      setErr(errText(e));
    }
  };
  return (
    <>
      <h3>{tx("Coding agents")}</h3>
      <p className="muted small">{tx("Owlbright can run Claude Code or Codex in a project folder for you, with your own sign-in and settings. You see what it does and answer its questions in the Coding panel or on your phone, with a notification when you're away from the Mac.")}</p>
      <AgentStatus kind="claude-code" />
      <AgentStatus kind="codex" />

      <label>{tx("Project folders")}</label>
      <div className="coding-folders">
        {folders.length === 0 && <span className="muted small">{tx("No folders yet. Agents only work in folders you add here.")}</span>}
        {folders.map((f) => (
          <div className="row" key={f}>
            <span className="mono grow small">{shortPath(f)}</span>
            <button className="link small" onClick={() => remove(f)}>{tx("Remove")}</button>
          </div>
        ))}
        <div><button className="secondary" onClick={add}>{tx("Add a folder…")}</button></div>
      </div>
      {err && <p className="small err-text">{err}</p>}
      <label className="check">
        <input type="checkbox" checked={!!coding.autoEdits} onChange={(e) => setS({ ...s, coding: { ...coding, autoEdits: e.target.checked } })} />
        {tx("Let agents change files inside the project without asking (commands still ask)")}
      </label>
      <label className="check">
        <input type="checkbox" checked={!!s.phone.allowCoding} onChange={(e) => setS({ ...s, phone: { ...s.phone, allowCoding: e.target.checked } })} />
        {tx("Let paired phones start agents in these folders and answer their questions")}
      </label>
      {s.phone.allowCoding && !s.phone.enabled && <p className="muted small">{tx("Turn on phone access in Settings → Phone first.")}</p>}
      {s.phone.allowCoding && <p className="small err-text">{tx("A paired phone can then approve commands on this Mac. Only pair phones you trust.")}</p>}

      <h3>{tx("Use your local models in coding tools")}</h3>
      <ToolConnection s={s} setS={setS} />
    </>
  );
}

function AgentStatus({ kind }: { kind: string }) {
  const [st, setSt] = useState<CLIStatus | null>(null);
  useEffect(() => {
    api.cliModelStatus(kind).then(setSt).catch(() => {});
  }, [kind]);
  const name = kind === "codex" ? "Codex" : "Claude Code";
  return (
    <div className="privacy-note">
      <strong>{name}: {st ? st.detail : tx("checking...")}</strong>
      {st && !st.installed && (
        <span className="muted small">{tx("Install it in Terminal:")}{" "}<code className="mono">{st.install}</code>{tx(", then sign in:")}{" "}<code className="mono">{st.signIn}</code></span>
      )}
      {st && st.installed && st.checked && !st.signedIn && (
        <span className="muted small">{tx("Sign in from Terminal:")}{" "}<code className="mono">{st.signIn}</code></span>
      )}
    </div>
  );
}

function ToolConnection({ s, setS }: { s: Settings; setS: (s: Settings) => void }) {
  const [models, setModels] = useState<string[]>([]);
  const [model, setModel] = useState("");
  const [show, setShow] = useState(false);
  useEffect(() => {
    if (!s.api.enabled) return;
    api.codingToolModels().then((m) => {
      setModels(m);
      setModel((cur) => cur || m.find((x) => x.includes("/")) || m[0] || "default");
    }).catch(() => {});
  }, [s.api.enabled]);
  const base = `http://127.0.0.1:${s.api.port}/v1`;
  if (!s.api.enabled) {
    return (
      <>
        <p className="muted small">{tx("Coding tools that accept an OpenAI-compatible provider can use the models on this Mac through Owlbright's local API. It only listens on this Mac and needs a key.")}</p>
        <label className="check">
          <input type="checkbox" checked={false} onChange={() => setS({ ...s, api: { ...s.api, enabled: true } })} />
          {tx("Turn on the local API (click Apply after)")}
        </label>
      </>
    );
  }
  const key = show ? s.api.token : s.api.token.slice(0, 8) + "•".repeat(16);
  const json = JSON.stringify({ baseURL: base, apiKey: s.api.token, model }, null, 2);
  return (
    <>
      <p className="muted small">{tx("In your coding tool, add an OpenAI-compatible provider with these values. Pick a model that supports tool calling. Owlbright loads LM Studio models with at least 32K of context for coding tools.")}</p>
      <Snippet title={tx("Base URL")} code={base} />
      <label>{tx("API key")}
        <div className="row">
          <input className="mono grow" readOnly value={key} />
          <button className="link small" onClick={() => setShow(!show)}>{show ? tx("Hide") : tx("Show")}</button>
          <Copy text={s.api.token} />
        </div>
      </label>
      <label>{tx("Model")}
        <select value={model} onChange={(e) => setModel(e.target.value)}>
          {models.map((m) => <option key={m} value={m}>{m}</option>)}
        </select>
      </label>
      <Snippet title={tx("All three at once")} code={json} />
      <p className="muted small">{tx("Step-by-step setup for popular coding tools is in the docs at owlbright.io/docs.")}</p>
    </>
  );
}
