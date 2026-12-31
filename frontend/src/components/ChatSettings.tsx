import { useEffect, useRef, useState } from "react";
import type { Endpoint, Params, Settings } from "../types";

import { tx } from "../i18n";
interface Props {
  settings: Settings;
  endpoint: Endpoint | undefined;
  model: string;
  value: Params | undefined; // this chat's own settings
  onChange: (p: Params | undefined) => void;
  onSaveDefault: (key: string, p: Params) => void;
}

function effective(settings: Settings, ep: Endpoint | undefined, model: string, chat?: Params): Params {
  const out: Params = { temperature: settings.temperature || undefined };
  const merge = (q?: Params) => {
    if (!q) return;
    if (q.temperature) out.temperature = q.temperature;
    if (q.maxTokens) out.maxTokens = q.maxTokens;
    if (q.thinking) out.thinking = q.thinking;
  };
  if (ep) {
    merge(settings.modelParams?.[ep.id]);
    if (model) merge(settings.modelParams?.[ep.id + "/" + model]);
  }
  merge(chat);
  return out;
}

// Per-chat generation settings: temperature, answer length, thinking.
export default function ChatSettings({ settings, endpoint, model, value, onChange, onSaveDefault }: Props) {
  const [open, setOpen] = useState(false);
  const [saved, setSaved] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener("mousedown", close);
    return () => window.removeEventListener("mousedown", close);
  }, [open]);

  const eff = effective(settings, endpoint, model, value);
  const set = (patch: Params) => {
    const next = { ...(value ?? {}), ...patch };
    (Object.keys(next) as (keyof Params)[]).forEach((k) => {
      if (next[k] === undefined || next[k] === "" || next[k] === 0) delete next[k];
    });
    onChange(Object.keys(next).length ? next : undefined);
    setSaved(false);
  };
  const key = endpoint ? (model ? `${endpoint.id}/${model}` : endpoint.id) : "";
  const custom = !!value && Object.keys(value).length > 0;
  const thinkingSupported = endpoint?.kind !== "openai";

  return (
    <div className="chat-settings no-drag" ref={box}>
      <button className={"icon-btn" + (custom ? " on" : "")} title={tx("Settings for this chat")} onClick={() => setOpen(!open)}>
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
          <path d="M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12M20 18h0" />
          <circle cx="16" cy="6" r="2" />
          <circle cx="10" cy="12" r="2" />
          <circle cx="18" cy="18" r="2" />
        </svg>
      </button>
      {open && (
        <div className="popover cs-pop">
          <div className="pop-title">{tx("This chat")}</div>
          <label className="field">
            <span className="row">
              <span className="grow">{tx("Temperature")}</span>
              <span className="mono">{eff.temperature ? eff.temperature.toFixed(2) : tx("default")}</span>
            </span>
            <input type="range" min={0} max={1.5} step={0.05} value={eff.temperature ?? 0} onChange={(e) => set({ temperature: Number(e.target.value) || undefined })} />
            <span className="muted small">{tx("Lower is steadier, higher is more varied. 0 uses the model's default.")}</span>
          </label>
          <label className="field">{tx("Longest answer (tokens)")}<input type="number" min={0} step={256} placeholder={tx("No limit")} value={eff.maxTokens ?? ""} onChange={(e) => set({ maxTokens: Number(e.target.value) || undefined })} />
          </label>
          {thinkingSupported && (
            <div className="field">{tx("Thinking")}<div className="seg">
                {(["", "on", "off"] as const).map((t) => (
                  <button key={t || "auto"} className={(eff.thinking ?? "") === t ? "on" : ""} onClick={() => set({ thinking: t })}>
                    {t === "" ? tx("Model default") : t === "on" ? tx("On") : tx("Off")}
                  </button>
                ))}
              </div>
              <span className="muted small">{tx("Off answers faster; good for simple questions.")}</span>
            </div>
          )}
          <div className="row gap0">
            {custom && (
              <button className="link small" onClick={() => onChange(undefined)}>{tx("Reset")}</button>
            )}
            <span className="grow" />
            {key && (
              <button
                className="small-btn"
                onClick={() => {
                  onSaveDefault(key, eff);
                  setSaved(true);
                }}
                title={tx("Use these settings for every new chat with {v0}", { v0: model || endpoint?.name })}
              >
                {saved ? tx("Saved as default") : tx("Make default for this model")}
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
