import { useState } from "react";
import type { MCPServer, MCPServerStatus } from "../types";
import { api, errText, newId } from "../api";

import { tx } from "../i18n";
interface Props {
  servers: MCPServer[];
  statuses: MCPServerStatus[];
  saved: MCPServer[]; // what the backend currently runs, to tell unsaved edits apart
  onChange: (list: MCPServer[]) => void;
}

const linesToArgs = (t: string) => t.split("\n").map((l) => l.trim()).filter(Boolean);
const argsToLines = (a: string[] | null) => (a ?? []).join("\n");
function kvToText(m: Record<string, string> | null, sep: string) {
  return Object.entries(m ?? {}).map(([k, v]) => `${k}${sep}${v}`).join("\n");
}
function textToKv(t: string, sep: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of t.split("\n")) {
    const i = line.indexOf(sep);
    if (i > 0) out[line.slice(0, i).trim()] = line.slice(i + sep.length).trim();
  }
  return out;
}

function blank(): MCPServer {
  return {
    id: "mcp-" + newId(),
    name: "",
    enabled: true,
    transport: "stdio",
    command: "",
    args: [],
    env: {},
    cwd: "",
    url: "",
    headers: {},
    autoApprove: false,
    allowedTools: [],
    disabledTools: [],
  };
}

export default function MCPSettings({ servers, statuses, saved, onChange }: Props) {
  const [editing, setEditing] = useState<string | null>(null);
  const [draft, setDraft] = useState<MCPServer | null>(null);
  const [drafts, setDrafts] = useState({ args: "", env: "", headers: "" });
  const [showImport, setShowImport] = useState(false);
  const [importText, setImportText] = useState("");
  const [err, setErr] = useState("");
  const [log, setLog] = useState<{ id: string; text: string } | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [uvBusy, setUvBusy] = useState(false);
  const installUV = async () => {
    setUvBusy(true);
    setErr("");
    try {
      await api.installUV();
    } catch (e) {
      setErr(errText(e));
    } finally {
      setUvBusy(false);
    }
  };

  const byId = new Map(statuses.map((s) => [s.id, s]));
  const savedIds = new Map(saved.map((s) => [s.id, JSON.stringify(s)]));
  const update = (id: string, patch: Partial<MCPServer>) => onChange(servers.map((s) => (s.id === id ? { ...s, ...patch } : s)));

  const startEdit = (s: MCPServer) => {
    setErr("");
    setEditing(s.id);
    setDraft({ ...s });
    setDrafts({ args: argsToLines(s.args), env: kvToText(s.env, "="), headers: kvToText(s.headers, ": ") });
  };

  const commitEdit = () => {
    if (!draft) return;
    const d: MCPServer = {
      ...draft,
      name: draft.name.trim(),
      command: draft.command.trim(),
      url: draft.url.trim(),
      args: linesToArgs(drafts.args),
      env: textToKv(drafts.env, "="),
      headers: textToKv(drafts.headers, ":"),
    };
    if (!d.name) return setErr(tx("Give the server a name."));
    if (d.transport === "stdio" && !d.command) return setErr(tx("Enter the command that starts the server, such as npx or uvx."));
    if (d.transport === "http" && !/^https?:\/\//.test(d.url)) return setErr(tx("Enter the server URL, starting with https:// or http://."));
    const exists = servers.some((s) => s.id === d.id);
    onChange(exists ? servers.map((s) => (s.id === d.id ? d : s)) : [...servers, d]);
    setEditing(null);
    setDraft(null);
    setErr("");
  };

  const doImport = async () => {
    setErr("");
    try {
      const list = await api.parseMCPConfig(importText);
      onChange([...servers, ...list]);
      setImportText("");
      setShowImport(false);
    } catch (e) {
      setErr(errText(e));
    }
  };

  const toggleTool = (s: MCPServer, tool: string, on: boolean) => {
    const dis = new Set(s.disabledTools ?? []);
    if (on) dis.delete(tool);
    else dis.add(tool);
    update(s.id, { disabledTools: [...dis] });
  };

  const forgetAllowed = (s: MCPServer, tool: string) =>
    update(s.id, { allowedTools: (s.allowedTools ?? []).filter((t) => t !== tool) });

  if (draft) {
    const isNew = !servers.some((s) => s.id === draft.id);
    return (
      <div className="mcp-edit">
        <h3>{isNew ? tx("Add MCP server") : tx("Edit {name}", { name: draft.name })}</h3>
        <label>{tx("Name")}<input value={draft.name} placeholder={tx("e.g. github")} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
        </label>
        <div className="seg-toggle">
          <button className={draft.transport === "stdio" ? "active" : ""} onClick={() => setDraft({ ...draft, transport: "stdio" })}>{tx("Local (command)")}</button>
          <button className={draft.transport === "http" ? "active" : ""} onClick={() => setDraft({ ...draft, transport: "http" })}>{tx("Remote (URL)")}</button>
        </div>
        {draft.transport === "stdio" ? (
          <>
            <label>{tx("Command")}<input className="mono" value={draft.command} placeholder={tx("npx")} onChange={(e) => setDraft({ ...draft, command: e.target.value })} />
            </label>
            <label>{tx("Arguments")}{" "}<span className="muted small">{tx("(one per line)")}</span>
              <textarea className="mono" rows={3} value={drafts.args} placeholder={tx("-y\n@modelcontextprotocol/server-filesystem\n/Users/you/Documents")} onChange={(e) => setDrafts({ ...drafts, args: e.target.value })} />
            </label>
            <label>{tx("Environment variables")}{" "}<span className="muted small">{tx("(KEY=value, one per line)")}</span>
              <textarea className="mono" rows={2} value={drafts.env} placeholder={tx("GITHUB_TOKEN=ghp_…")} onChange={(e) => setDrafts({ ...drafts, env: e.target.value })} />
            </label>
            <label>{tx("Working folder")}{" "}<span className="muted small">{tx("(optional)")}</span>
              <input className="mono" value={draft.cwd} placeholder={tx("~/Projects/something")} onChange={(e) => setDraft({ ...draft, cwd: e.target.value })} />
            </label>
          </>
        ) : (
          <>
            <label>{tx("URL")}<input className="mono" value={draft.url} placeholder={tx("https://example.com/mcp")} onChange={(e) => setDraft({ ...draft, url: e.target.value })} />
            </label>
            <label>{tx("Headers")}{" "}<span className="muted small">{tx("(Name: value, one per line)")}</span>
              <textarea className="mono" rows={2} value={drafts.headers} placeholder={tx("Authorization: Bearer …")} onChange={(e) => setDrafts({ ...drafts, headers: e.target.value })} />
            </label>
            <p className="muted small">{tx("Servers that need an OAuth sign-in aren't supported yet. If the service gives you an API key or token, add it as a header.")}</p>
          </>
        )}
        <label className="check">
          <input type="checkbox" checked={draft.autoApprove} onChange={(e) => setDraft({ ...draft, autoApprove: e.target.checked })} />{tx("Run this server's tools without asking first")}</label>
        {err && <div className="form-err inline">{err}</div>}
        <div className="row gap0 end">
          <button className="secondary" onClick={() => { setDraft(null); setEditing(null); setErr(""); }}>{tx("Cancel")}</button>
          <button className="primary" onClick={commitEdit}>{isNew ? tx("Add") : tx("Done")}</button>
        </div>
      </div>
    );
  }

  return (
    <>
      <p className="muted small">{tx("MCP servers give the model tools, such as reading files, searching GitHub or querying a database. The model asks before using a tool unless you allow it. Changes take effect when you click Save.")}</p>
      {servers.map((s) => {
        const st = byId.get(s.id);
        const unsaved = savedIds.get(s.id) !== JSON.stringify(s);
        const state = unsaved ? "unsaved" : s.enabled ? st?.state ?? "connecting" : "off";
        const tools = st?.tools ?? [];
        return (
          <div className="ep-card" key={s.id}>
            <div className="row">
              <input type="checkbox" title={tx("Enabled")} checked={s.enabled} onChange={(e) => update(s.id, { enabled: e.target.checked })} />
              <span className={`dot ${state}`} />
              <b className="grow">{s.name}{s.id.startsWith("builtin-") && <span className="badge" style={{ marginLeft: 8 }}>{tx("Built-in")}</span>}</b>
              <span className="muted small mono">{s.transport === "http" ? tx("URL") : s.command}</span>
            </div>
            <div className={"small " + (state === "error" ? "err-text" : "muted")}>
              {state === "unsaved"
                ? tx("Not saved yet. Click Save to connect.")
                : state === "off"
                  ? tx("Turned off")
                  : state === "connected"
                    ? `${st?.message}${st?.protocol ? ` · MCP ${st.protocol}` : ""}`
                    : st?.message || tx("Connecting…")}
            </div>
            <div className="row gap0 wrap">
              <button className="link" onClick={() => startEdit(s)}>{tx("Edit")}</button>
              {state === "connected" && tools.length > 0 && (
                <button className="link" onClick={() => setExpanded(expanded === s.id ? null : s.id)}>
                  {expanded === s.id ? tx("Hide tools") : tx("Tools ({length})", { length: tools.length })}
                </button>
              )}
              {state === "error" && (st?.message ?? "").startsWith("uv isn't installed") && (
                <button className="small-btn primary" disabled={uvBusy} onClick={installUV}>{uvBusy ? tx("Installing uv…") : tx("Install uv")}</button>
              )}
              {!unsaved && s.enabled && <button className="link" onClick={() => api.reconnectMCP(s.id).catch((e) => setErr(errText(e)))}>{tx("Reconnect")}</button>}
              {s.transport === "stdio" && (
                <button className="link" onClick={async () => setLog(log?.id === s.id ? null : { id: s.id, text: (await api.mcpLog(s.id)) || tx("(no output yet)") })}>
                  {log?.id === s.id ? tx("Hide log") : tx("Log")}
                </button>
              )}
              <label className="check inline">
                <input type="checkbox" checked={s.autoApprove} onChange={(e) => update(s.id, { autoApprove: e.target.checked })} />{tx("Don't ask before running")}</label>
              <span className="grow" />
              <button className="link danger" onClick={() => onChange(servers.filter((x) => x.id !== s.id))}>{tx("Remove")}</button>
            </div>
            {expanded === s.id && (
              <div className="tool-list">
                {tools.map((t) => {
                  const allowed = (s.allowedTools ?? []).includes(t.name);
                  return (
                    <label key={t.name} className="tool-item">
                      <input type="checkbox" checked={!(s.disabledTools ?? []).includes(t.name)} onChange={(e) => toggleTool(s, t.name, e.target.checked)} />
                      <span className="grow">
                        <span className="mono">{t.name}</span>
                        {t.description && <span className="muted small"> {t.description.split("\n")[0].slice(0, 120)}</span>}
                      </span>
                      {allowed && !s.autoApprove && (
                        <button className="link small" title={tx("Ask again before running")} onClick={(e) => { e.preventDefault(); forgetAllowed(s, t.name); }}>{tx("Always allowed ×")}</button>
                      )}
                    </label>
                  );
                })}
              </div>
            )}
            {log?.id === s.id && <pre className="log">{log.text}</pre>}
          </div>
        );
      })}
      {err && !editing && <div className="form-err inline">{err}</div>}
      {showImport ? (
        <div className="ep-card">
          <label>{tx("Paste MCP config JSON")}{" "}<span className="muted small">{tx("(the \"mcpServers\" format used by Claude Desktop, Cursor and others)")}</span>
            <textarea
              className="mono"
              rows={8}
              value={importText}
              placeholder={tx("{\n  \"mcpServers\": {\n    \"filesystem\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@modelcontextprotocol/server-filesystem\", \"/Users/you/Documents\"]\n    }\n  }\n}")}
              onChange={(e) => setImportText(e.target.value)}
            />
          </label>
          <div className="row gap0 end">
            <button className="secondary" onClick={() => setShowImport(false)}>{tx("Cancel")}</button>
            <button className="primary" onClick={doImport} disabled={!importText.trim()}>{tx("Import")}</button>
          </div>
        </div>
      ) : (
        <div className="row gap0">
          <button className="secondary" onClick={() => startEdit(blank())}>{tx("Add server")}</button>
          <button className="secondary" onClick={() => { setErr(""); setShowImport(true); }}>{tx("Import JSON")}</button>
        </div>
      )}
    </>
  );
}
