import { useEffect, useState } from "react";
import type { APIStatus, Prompt, Settings, StorageStatus } from "../types";
import { api, errText } from "../api";

// ---------- Prompts ----------

export function PromptSettings({ prompts, onChange }: { prompts: Prompt[]; onChange: (p: Prompt[]) => void }) {
  const set = (i: number, patch: Partial<Prompt>) => onChange(prompts.map((p, j) => (j === i ? { ...p, ...patch } : p)));
  return (
    <>
      <p className="muted small">Type <span className="mono">/</span> at the start of a message to insert one of these.</p>
      {prompts.map((p, i) => (
        <div className="ep-card" key={p.id}>
          <div className="row">
            <span className="mono muted">/</span>
            <input className="mono" style={{ width: 160 }} value={p.name} placeholder="command" onChange={(e) => set(i, { name: e.target.value })} />
            <input className="grow" value={p.title} placeholder="Title" onChange={(e) => set(i, { title: e.target.value })} />
            <button className="link danger" onClick={() => onChange(prompts.filter((_, j) => j !== i))}>Remove</button>
          </div>
          <textarea rows={3} value={p.body} placeholder="Prompt text" onChange={(e) => set(i, { body: e.target.value })} />
        </div>
      ))}
      <div className="row gap0">
        <button className="secondary" onClick={() => onChange([...prompts, { id: "", name: "new-prompt", title: "New prompt", body: "" }])}>Add prompt</button>
      </div>
    </>
  );
}

// ---------- Integrations ----------

function Copy({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button className="link small" onClick={async () => { await navigator.clipboard.writeText(text); setDone(true); setTimeout(() => setDone(false), 1500); }}>
      {done ? "Copied" : label}
    </button>
  );
}

function Snippet({ title, code }: { title: string; code: string }) {
  return (
    <div className="snippet">
      <div className="row"><span className="small grow">{title}</span><Copy text={code} /></div>
      <pre>{code}</pre>
    </div>
  );
}

export function IntegrationSettings({ s, setS, onTokenRegenerated }: { s: Settings; setS: (s: Settings) => void; onTokenRegenerated: (s: Settings) => void }) {
  const [status, setStatus] = useState<APIStatus | null>(null);
  const [show, setShow] = useState(false);
  useEffect(() => {
    api.apiStatus().then(setStatus).catch(() => {});
  }, [s.api.enabled, s.api.port]);
  const a = s.api;
  const set = (patch: Partial<typeof a>) => setS({ ...s, api: { ...a, ...patch } });
  const base = `http://127.0.0.1:${a.port}`;
  const masked = show ? a.token : a.token.slice(0, 8) + "•".repeat(16);
  return (
    <>
      <p className="muted small">
        Let other apps on this Mac use your local models: scripts, coding tools, your own apps, or a macOS Shortcut. The server only listens on this
        Mac (127.0.0.1) and every request needs the token below. It starts the ds4 model on demand.
      </p>
      <label className="check">
        <input type="checkbox" checked={a.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
        Turn on the local API
      </label>
      <div className="row">
        <label className="grow">
          Port
          <input type="number" value={a.port} onChange={(e) => set({ port: Number(e.target.value) })} />
        </label>
        <label style={{ flex: 3 }}>
          Token
          <div className="row">
            <input className="mono grow" readOnly value={masked} />
            <button className="link small" onClick={() => setShow(!show)}>{show ? "Hide" : "Show"}</button>
            <Copy text={a.token} />
            <button className="link small" onClick={async () => onTokenRegenerated(await api.regenerateAPIToken())}>New token</button>
          </div>
        </label>
      </div>
      <label className="check">
        <input type="checkbox" checked={a.mcpEnabled} onChange={(e) => set({ mcpEnabled: e.target.checked })} />
        Also serve an MCP server at <span className="mono">/mcp</span> (tools: ask_local_model, list_local_models)
      </label>
      <label className="check">
        <input type="checkbox" checked={a.allowTools} onChange={(e) => set({ allowTools: e.target.checked })} />
        Let API callers use MCP tools that don't need approval (send <span className="mono">"owlbright_tools": true</span>)
      </label>
      {a.mcpEnabled && (
        <>
          <label className="check">
            <input type="checkbox" checked={!!a.allowPilot} onChange={(e) => set({ allowPilot: e.target.checked })} />
            Let other apps use Pilot through the MCP server (see the screen, start tasks, do single actions)
          </label>
          {a.allowPilot && (
            <p className="small err-text">
              Any app with the token can then read what's on your screen and ask Pilot to act. Risky steps still wait for your OK on screen, and the never-touch apps
              and password fields stay off limits.
            </p>
          )}
        </>
      )}
      {status && (
        <p className={"small " + (status.error ? "err-text" : "muted")}>
          {status.error ? status.error : status.running ? `Running at ${status.url}` : a.enabled ? "Click Apply to start it." : "Off"}
        </p>
      )}
      {a.enabled && (
        <>
          <Snippet title="OpenAI-compatible base URL (model: default, ds4, or ds4/<model>)" code={`${base}/v1`} />
          <Snippet title="Test from Terminal" code={`curl ${base}/app/ask -H "Authorization: Bearer ${a.token}" -d 'Say hello in five words'`} />
          {a.mcpEnabled && (
            <Snippet
              title="Add to Claude Code as an MCP server"
              code={`claude mcp add --transport http owlbright ${base}/mcp \\\n  --header "Authorization: Bearer ${a.token}"`}
            />
          )}
          <div className="snippet">
            <div className="small"><b>Ask from anywhere with a macOS Shortcut</b></div>
            <ol className="small steps">
              <li>Open the Shortcuts app and create a new shortcut named “Ask ds4”.</li>
              <li>Add <b>Ask for Input</b> (text).</li>
              <li>Add <b>Get Contents of URL</b>: URL <span className="mono">{base}/app/ask</span>, Method POST, Header <span className="mono">Authorization</span> = <span className="mono">Bearer {"<token>"}</span>, Request Body: File, set to <b>Provided Input</b>.</li>
              <li>Add <b>Show Result</b>.</li>
              <li>In the shortcut's details, turn on “Use as Quick Action” or add a keyboard shortcut.</li>
            </ol>
            <div className="small muted">To open the quick-ask panel in this app instead, use “Run Shell Script” with:</div>
            <Snippet title="" code={`open -a Owlbright; curl -s -X POST ${base}/app/quick-ask -H "Authorization: Bearer ${a.token}"`} />
          </div>
        </>
      )}
    </>
  );
}

// ---------- Data ----------

export function DataSettings({ onImported }: { onImported: (msg: string) => void }) {
  const [st, setSt] = useState<StorageStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [msg, setMsg] = useState("");
  const [confirm, setConfirm] = useState(false);
  useEffect(() => {
    api.storageStatus().then(setSt).catch(() => {});
  }, []);
  const toggle = async (on: boolean) => {
    setErr("");
    setBusy(true);
    try {
      setSt(await api.setEncryption(on));
      setMsg(on ? "Encryption is on. Your chats, projects and settings are now encrypted." : "Encryption is off. Files are stored as plain JSON again.");
      setConfirm(false);
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const doImport = async () => {
    setErr("");
    try {
      const r = await api.importChats();
      if (r) {
        setMsg(r);
        onImported(r);
      }
    } catch (e) {
      setErr(errText(e));
    }
  };
  return (
    <>
      <div className="ep-card">
        <b>Encrypt chats on disk</b>
        <p className="muted small">
          Encrypts chats, projects and settings (including API keys and MCP tokens) with AES-256. The key is kept in your macOS Keychain.
          If that key is lost, for example on a new Mac without your Keychain, encrypted chats can't be recovered. Server logs are not encrypted.
        </p>
        {st?.error && <p className="small err-text">{st.error}</p>}
        {st && (
          st.encrypted ? (
            <div className="row gap0"><span className="small">Encryption is <b>on</b>.</span><span className="grow" /><button className="secondary" disabled={busy} onClick={() => toggle(false)}>{busy ? "Working…" : "Turn off"}</button></div>
          ) : confirm ? (
            <div className="row gap0"><span className="small grow">Turn on encryption? Keep your Keychain backed up.</span><button className="secondary" onClick={() => setConfirm(false)}>Cancel</button><button className="primary" disabled={busy} onClick={() => toggle(true)}>{busy ? "Encrypting…" : "Turn on"}</button></div>
          ) : (
            <div className="row gap0"><span className="small">Encryption is <b>off</b>.</span><span className="grow" /><button className="secondary" onClick={() => setConfirm(true)}>Turn on…</button></div>
          )
        )}
      </div>
      <div className="ep-card">
        <b>Import chats</b>
        <p className="muted small">
          Choose the .zip from ChatGPT (Settings → Data controls → Export) or Claude (Settings → Privacy → Export data). Importing the same
          export again updates those chats instead of duplicating them.
        </p>
        <div className="row gap0"><button className="secondary" onClick={doImport}>Choose export file…</button></div>
      </div>
      {st && <p className="muted small">Data folder: <span className="mono">{st.dataDir}</span></p>}
      {msg && <p className="small ok-text">{msg}</p>}
      {err && <div className="form-err inline">{err}</div>}
    </>
  );
}
