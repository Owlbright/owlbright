import CodingSettings from "./CodingSettings";
import { useEffect, useState } from "react";
import { cloudCompany, isCLI, isCloud, type Endpoint, type MCPServerStatus, type Settings, type Theme } from "../types";
import CLIModelStatus from "./CLIModelSettings";
import { applyTheme, restoreTheme } from "../theme";
import { api, errText, newId } from "../api";
import MCPSettings from "./MCPSettings";
import SearchSettings from "./SearchSettings";
import MediaSettings from "./MediaSettings";
import { DataSettings, IntegrationSettings, PromptSettings } from "./ExtraSettings";
import { PhoneSettings, ScheduleSettings, VoiceSettings } from "./MoreSettings";
import PilotSettings from "./PilotSettings";
import { UpdateSettings } from "./UpdateNotice";

import { LANGUAGES, tx } from "../i18n";
export type Tab = "general" | "endpoints" | "pilot" | "tools" | "prompts" | "voice" | "schedules" | "phone" | "coding" | "integrations" | "server" | "data";
const MAIN_TABS: Tab[] = ["general", "endpoints", "pilot", "tools", "voice", "phone", "coding", "data"];
export const ADVANCED_TABS: Tab[] = ["prompts", "schedules", "integrations", "server"];

interface Props {
  settings: Settings;
  statuses: MCPServerStatus[];
  initialTab?: Tab;
  onClose: () => void;
  onSaved: (s: Settings) => void;
  onImported: (msg: string) => void;
}

const TAB_LABEL: Record<Tab, string> = {
  general: tx("General"),
  endpoints: tx("Models"),
  pilot: tx("Pilot & privacy"),
  tools: tx("Tools"),
  prompts: tx("Prompts"),
  voice: tx("Voice"),
  schedules: tx("Schedules"),
  phone: tx("Phone"),
  coding: tx("Coding"),
  integrations: tx("Other apps"),
  server: tx("ds4 server"),
  data: tx("Data"),
};

export const SHORTCUTS: [string, string][] = [
  ["⌘N", tx("New chat")],
  ["⌘K", tx("Search chats and commands")],
  ["⌘⇧Space", tx("Quick ask")],
  ["⌘,", tx("Settings")],
  ["⌘B", tx("Show or hide the sidebar")],
  ["⌘⇧C", tx("Copy the last answer")],
  ["⌘E", tx("Export this chat as Markdown")],
  ["Esc", tx("Stop the reply")],
  ["/", tx("Insert a saved prompt (at the start of a message)")],
];

export default function SettingsModal({ settings, statuses, initialTab, onClose, onSaved, onImported }: Props) {
  const [s, setS] = useState<Settings>(structuredClone(settings));
  const [tab, setTab] = useState<Tab>(initialTab ?? "general");
  const [err, setErr] = useState("");
  const [dataDir, setDataDir] = useState("");
  const [edition, setEdition] = useState({ video: true, duckDuckGo: true });
  useEffect(() => {
    api.edition().then(setEdition).catch(() => {});
  }, []);
  const [finding, setFinding] = useState(false);
  const [findMsg, setFindMsg] = useState("");

  useEffect(() => () => restoreTheme(), []);
  useEffect(() => {
    api.dataDir().then(setDataDir).catch(() => {});
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, [onClose]);

  const setEp = (i: number, patch: Partial<Endpoint>) =>
    setS({ ...s, endpoints: s.endpoints.map((e, j) => (j === i ? { ...e, ...patch } : e)) });

  const save = async (close = true) => {
    setErr("");
    for (const e of s.endpoints) {
      // Claude Code and Codex entries run a command line tool and have no URL.
      if (!e.name.trim() || (!isCLI(e) && !/^https?:\/\//.test(e.baseUrl.trim()))) {
        setErr(tx("Each endpoint needs a name and a base URL starting with http:// or https:// (check \"{v0}\").", { v0: e.name || "unnamed" }));
        setTab("endpoints");
        return;
      }
    }
    try {
      const saved = await api.saveSettings(s);
      onSaved(saved);
      if ((saved.language ?? "") !== (settings.language ?? "")) {
        // Text tables are read once at start, so a new language reloads the window.
        window.location.reload();
        return;
      }
      if (close) onClose();
      else setS(structuredClone(saved));
    } catch (e) {
      setErr(errText(e));
    }
  };

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{tx("Settings")}</h2>
          <button className="icon-btn" onClick={onClose}>×</button>
        </div>
        <div className="tabs">
          {MAIN_TABS.map((t) => (
            <button key={t} className={tab === t ? "active" : ""} onClick={() => setTab(t)}>
              {TAB_LABEL[t]}
            </button>
          ))}
          {(s.showAdvanced || ADVANCED_TABS.includes(tab)) && (
            <>
              <span className="tabs-sep" aria-hidden />
              {ADVANCED_TABS.map((t) => (
                <button key={t} className={tab === t ? "active" : ""} onClick={() => setTab(t)}>
                  {TAB_LABEL[t]}
                </button>
              ))}
            </>
          )}
        </div>
        <div className="modal-body">
          {tab === "general" && (
            <>
              <div>
                <div className="field-label">{tx("Appearance")}</div>
                <div className="segmented" role="radiogroup" aria-label={tx("Appearance")}>
                  {([["dark", tx("Dark")], ["light", tx("Light")], ["auto", tx("Match macOS")]] as [Theme, string][]).map(([v, label]) => (
                    <button
                      key={v}
                      role="radio"
                      aria-checked={(s.theme ?? "dark") === v}
                      className={(s.theme ?? "dark") === v ? "on" : ""}
                      onClick={() => { setS({ ...s, theme: v }); applyTheme(v); }}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </div>
              <div>
                <div className="field-label">{tx("Language")}</div>
                <select value={s.language ?? ""} onChange={(e) => setS({ ...s, language: e.target.value })} aria-label={tx("Language")}>
                  <option value="">{tx("Match macOS")}</option>
                  {LANGUAGES.map((l) => (
                    <option key={l.code} value={l.code}>
                      {l.name}
                    </option>
                  ))}
                </select>
              </div>
              <label className="check">
                <input type="checkbox" checked={!!s.openAtLogin} onChange={(e) => setS({ ...s, openAtLogin: e.target.checked })} />{" "}{tx("Open Owlbright when I log in, so ⌥Space works right away")}</label>
              <UpdateSettings off={!!s.noUpdateCheck} onChange={(off) => setS({ ...s, noUpdateCheck: off })} />
              <label className="check">
                <input type="checkbox" checked={!!s.showAdvanced} onChange={(e) => setS({ ...s, showAdvanced: e.target.checked })} />{" "}{tx("Show advanced features")}<span className="muted small">{tx("\u00a0(model tests, schedules, saved prompts, other apps, ds4 server)")}</span>
              </label>
              <label>{tx("System prompt")}<textarea
                  rows={6}
                  value={s.systemPrompt}
                  placeholder={tx("Optional instructions sent at the start of every chat")}
                  onChange={(e) => setS({ ...s, systemPrompt: e.target.value })}
                />
              </label>
              <label>{tx("Temperature")}<div className="row">
                  <input
                    type="range"
                    min={0}
                    max={2}
                    step={0.05}
                    value={s.temperature}
                    onChange={(e) => setS({ ...s, temperature: Number(e.target.value) })}
                  />
                  <span className="mono">{s.temperature === 0 ? tx("server default") : s.temperature.toFixed(2)}</span>
                </div>
              </label>
              <label className="check">
                <input type="checkbox" checked={s.autoTitle} onChange={(e) => setS({ ...s, autoTitle: e.target.checked })} />{" "}{tx("Let the model name new chats after its first answer")}</label>
              {dataDir && <p className="muted small">{tx("Chats and settings are saved in")}{" "}<span className="mono">{dataDir}</span></p>}
              <div>
                <div className="field-label">{tx("Keyboard shortcuts")}</div>
                <table className="shortcuts">
                  <tbody>
                    {SHORTCUTS.map(([k, v]) => (
                      <tr key={k}><td><kbd>{k}</kbd></td><td>{v}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}

          {tab === "endpoints" && (
            <>
              <p className="muted small">{tx("The apps that run models on this Mac (LM Studio, Ollama, ds4), any server with an OpenAI-style API such as llama.cpp or vLLM, Claude and OpenAI in the cloud with your own API key, or your own Claude or ChatGPT plan through the Claude Code or Codex command line tool.")}</p>
              {s.endpoints.map((e, i) => (
                <div className="ep-card" key={e.id}>
                  <div className="row">
                    <input className="grow" value={e.name} placeholder={tx("Name")} onChange={(ev) => setEp(i, { name: ev.target.value })} />
                    {e.managed ? (
                      <span className="badge">{tx("Started by the app")}</span>
                    ) : (
                      <button className="link danger" onClick={() => setS({ ...s, endpoints: s.endpoints.filter((_, j) => j !== i) })}>{tx("Remove")}</button>
                    )}
                  </div>
                  {!isCLI(e) && (
                  <label>{tx("Base URL")}<input
                      className="mono"
                      value={e.baseUrl}
                      disabled={e.managed}
                      onChange={(ev) => setEp(i, { baseUrl: ev.target.value })}
                    />
                    {e.managed && <span className="muted small">{tx("Follows the port on the ds4 server tab.")}</span>}
                  </label>
                  )}
                  <div className="row">
                    {!isCLI(e) && (
                    <label className="grow">{tx("API key")}<input
                        type="password"
                        value={e.apiKey}
                        placeholder={e.kind === "anthropic" ? tx("Your Anthropic API key") : isCloud(e) ? tx("Your OpenAI API key") : tx("Not needed for local servers")}
                        onChange={(ev) => setEp(i, { apiKey: ev.target.value })}
                      />
                    </label>
                    )}
                    <label className="grow">{tx("Default model")}<input
                        className="mono"
                        value={e.model}
                        placeholder={e.kind === "claude-code" ? tx("haiku, sonnet, opus or a full model name") : e.kind === "codex" ? tx("Codex's default") : isCloud(e) ? tx("Pick one from the model menu") : tx("Let the server choose")}
                        onChange={(ev) => setEp(i, { model: ev.target.value })}
                      />
                    </label>
                    {!isCLI(e) && (
                    <label style={{ width: 150 }}>{tx("Context window")}<input type="number" step={1024} disabled={e.managed} value={e.managed ? s.server.ctx : e.contextTokens} onChange={(ev) => setEp(i, { contextTokens: Number(ev.target.value) })} />
                    </label>
                    )}
                  </div>
                  {!e.managed && (
                    <div className="row">
                      <label style={{ width: 200 }}>{tx("Server type")}<select value={e.kind} onChange={(ev) => setEp(i, { kind: ev.target.value as Endpoint["kind"] })}>
                          <option value="lmstudio">{tx("LM Studio")}</option>
                          <option value="ollama">{tx("Ollama")}</option>
                          <option value="anthropic">{tx("Claude (Anthropic)")}</option>
                          <option value="openai">{tx("OpenAI, or other OpenAI-style server")}</option>
                          <option value="claude-code">{tx("Claude plan (Claude Code)")}</option>
                          <option value="codex">{tx("ChatGPT plan (Codex)")}</option>
                        </select>
                      </label>
                      {(e.kind === "lmstudio" || e.kind === "ollama") && (
                        <label className="check grow" style={{ alignSelf: "flex-end" }}>
                          <input type="checkbox" checked={e.autoStart} onChange={(ev) => setEp(i, { autoStart: ev.target.checked })} />{" "}{e.kind === "lmstudio" ? tx("Start LM Studio's server automatically when needed") : tx("Start Ollama automatically when needed")}</label>
                      )}
                    </div>
                  )}
                  {isCLI(e) && <CLIModelStatus ep={e} />}
                  {isCloud(e) && !isCLI(e) && (
                    <p className="muted small">{tx("Runs in the cloud. What you send, including Pilot's screenshots when Pilot uses it, goes to {e} and is billed to your API account. The key is kept in your Mac's Keychain, not in Owlbright's settings file.", { e: cloudCompany(e) })}</p>
                  )}
                </div>
              ))}
              <button
                className="secondary"
                onClick={() =>
                  setS({
                    ...s,
                    endpoints: [...s.endpoints, { id: newId().replace(/[^\w-]/g, ""), name: tx("New endpoint"), baseUrl: "http://127.0.0.1:8080/v1", apiKey: "", model: "", managed: false, contextTokens: 32768, kind: "openai", autoStart: false }],
                  })
                }
              >{tx("Add endpoint")}</button>
              <button
                className="secondary"
                disabled={s.endpoints.some((e) => e.kind === "anthropic")}
                onClick={() =>
                  setS({
                    ...s,
                    endpoints: [...s.endpoints, { id: "claude-" + newId().replace(/[^\w-]/g, "").slice(-6), name: tx("Claude"), baseUrl: "https://api.anthropic.com", apiKey: "", model: "claude-opus-5-6", managed: false, contextTokens: 200000, kind: "anthropic", autoStart: false }],
                  })
                }
              >{tx("Add Claude")}</button>
              <button
                className="secondary"
                disabled={s.endpoints.some((e) => isCloud(e) && e.kind === "openai")}
                onClick={() =>
                  setS({
                    ...s,
                    endpoints: [...s.endpoints, { id: "openai-" + newId().replace(/[^\w-]/g, "").slice(-6), name: tx("OpenAI"), baseUrl: "https://api.openai.com/v1", apiKey: "", model: "", managed: false, contextTokens: 200000, kind: "openai", autoStart: false }],
                  })
                }
              >{tx("Add OpenAI")}</button>
              <button
                className="secondary"
                disabled={s.endpoints.some((e) => e.kind === "claude-code")}
                onClick={() =>
                  setS({
                    ...s,
                    endpoints: [...s.endpoints, { id: "claude-code-" + newId().replace(/[^\w-]/g, "").slice(-6), name: tx("Claude plan"), baseUrl: "", apiKey: "", model: "sonnet", managed: false, contextTokens: 200000, kind: "claude-code", autoStart: false }],
                  })
                }
              >{tx("Use your Claude plan (Claude Code)")}</button>
              <button
                className="secondary"
                disabled={s.endpoints.some((e) => e.kind === "codex")}
                onClick={() =>
                  setS({
                    ...s,
                    endpoints: [...s.endpoints, { id: "codex-" + newId().replace(/[^\w-]/g, "").slice(-6), name: tx("ChatGPT plan"), baseUrl: "", apiKey: "", model: "", managed: false, contextTokens: 200000, kind: "codex", autoStart: false }],
                  })
                }
              >{tx("Use your ChatGPT plan (Codex)")}</button>
            </>
          )}

          {tab === "pilot" && (
            <>
              <div className="privacy-note">
                <strong>{tx("What stays on this Mac")}</strong>
                <span className="muted small">{tx("Chats, settings and Pilot history are saved encrypted in")}{" "}{dataDir || tx("the app's data folder")}{tx(". With a model on this Mac, nothing you type or see on screen leaves it. Pilot warns you when its model runs on another computer.")}</span>
              </div>
              <PilotSettings settings={settings} cfg={s.pilot} onChange={(pilot) => setS({ ...s, pilot })} />
            </>
          )}

          {tab === "tools" && (
            <SearchSettings
              braveKey={s.search?.braveKey ?? ""}
              ddg={edition.duckDuckGo}
              onChange={(braveKey) => setS({ ...s, search: { ...s.search, braveKey } })}
            />
          )}
          {tab === "tools" && <MediaSettings on={s.mediaEnabled} video={edition.video} onChange={(on) => setS({ ...s, mediaEnabled: on })} />}
          {tab === "tools" && (
            <MCPSettings
              servers={s.mcpServers}
              saved={settings.mcpServers}
              statuses={statuses}
              onChange={(list) => setS({ ...s, mcpServers: list })}
            />
          )}

          {tab === "prompts" && <PromptSettings prompts={s.prompts} onChange={(prompts) => setS({ ...s, prompts })} />}

          {tab === "voice" && <VoiceSettings s={s} setS={setS} />}

          {tab === "schedules" && <ScheduleSettings s={s} setS={setS} />}

          {tab === "phone" && <PhoneSettings s={s} setS={setS} onApply={() => save(false)} />}

          {tab === "coding" && <CodingSettings s={s} setS={setS} />}

          {tab === "integrations" && (
            <IntegrationSettings
              s={s}
              setS={setS}
              onTokenRegenerated={(saved) => {
                onSaved(saved);
                setS({ ...s, api: { ...s.api, token: saved.api.token } });
              }}
            />
          )}

          {tab === "data" && <DataSettings onImported={onImported} />}

          {tab === "server" && (
            <>
              <label>{tx("ds4 folder")}<div className="row">
                  <input className="mono grow" value={s.server.ds4Dir} onChange={(e) => setS({ ...s, server: { ...s.server, ds4Dir: e.target.value } })} />
                  <button
                    type="button"
                    disabled={finding}
                    onClick={async () => {
                      setFinding(true);
                      setFindMsg("");
                      try {
                        const dir = await api.findDs4Folder();
                        setS((cur) => ({ ...cur, server: { ...cur.server, ds4Dir: dir } }));
                        setFindMsg(dir === s.server.ds4Dir ? tx("That's already the right folder.") : tx("Found it in {dir}. Click Save to keep it.", { dir }));
                      } catch (e) {
                        setFindMsg(errText(e));
                      } finally {
                        setFinding(false);
                      }
                    }}
                  >
                    {finding ? tx("Looking…") : tx("Find")}
                  </button>
                </div>
                <span className="muted small">{findMsg || tx("The folder that contains the ds4-server program. If it's wrong, the app looks for it when the server starts.")}</span>
              </label>
              <div className="row">
                <label className="grow">{tx("Port")}<input type="number" value={s.server.port} onChange={(e) => setS({ ...s, server: { ...s.server, port: Number(e.target.value) } })} />
                </label>
                <label className="grow">{tx("Context size (tokens)")}<input type="number" step={1024} value={s.server.ctx} onChange={(e) => setS({ ...s, server: { ...s.server, ctx: Number(e.target.value) } })} />
                </label>
              </div>
              <label>{tx("Extra arguments")}<input className="mono" value={s.server.extraArgs} placeholder={tx("e.g. --host 0.0.0.0")} onChange={(e) => setS({ ...s, server: { ...s.server, extraArgs: e.target.value } })} />
              </label>
              <label className="check">
                <input type="checkbox" checked={s.server.autoStart} onChange={(e) => setS({ ...s, server: { ...s.server, autoStart: e.target.checked } })} />{tx("Start ds4 when Owlbright opens")}<span className="muted small">{tx("\u00a0(follows how you left it: starting ds4 turns this on, stopping it turns it off)")}</span>
              </label>
              <label>{tx("Unload the model after it's unused for")}<div className="row">
                  <input type="number" min={0} style={{ width: 100 }} value={s.server.idleMinutes} onChange={(e) => setS({ ...s, server: { ...s.server, idleMinutes: Math.max(0, Number(e.target.value)) } })} />
                  <span className="muted small">{tx("minutes (0 = never). Frees about 85 GB of memory; it reloads on your next message.")}</span>
                </div>
              </label>
              <p className="muted small">{tx("Changes to the port, context or arguments apply the next time the server starts. The app stops the server when you quit, unless it was already running before the app opened.")}</p>
            </>
          )}
        </div>
        {err && <div className="form-err">{err}</div>}
        <div className="modal-foot">
          <button className="secondary" onClick={onClose}>{tx("Cancel")}</button>
          <button className="secondary" onClick={() => save(false)}>{tx("Apply")}</button>
          <button className="primary" onClick={() => save(true)}>{tx("Save")}</button>
        </div>
      </div>
    </div>
  );
}
