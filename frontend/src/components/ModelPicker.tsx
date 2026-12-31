import { useEffect, useRef, useState } from "react";
import type { Endpoint, ServerStatus } from "../types";
import { api, errText } from "../api";

import { tx } from "../i18n";
interface Props {
  endpoints: Endpoint[];
  endpointId: string;
  model: string;
  onChange: (endpointId: string, model: string) => void;
  refreshKey: number; // bump to reload model lists (e.g. when the server becomes ready)
  status?: ServerStatus | null; // the ds4 server, shown in its own group
}

const SERVER_LABEL: Record<string, string> = { stopped: tx("Stopped"), starting: tx("Loading model"), ready: tx("Ready"), external: tx("Ready"), error: tx("Error") };

export default function ModelPicker({ endpoints, endpointId, model, onChange, refreshKey, status }: Props) {
  const [showLog, setShowLog] = useState(false);
  const [log, setLog] = useState("");
  const [serverErr, setServerErr] = useState("");
  const [open, setOpen] = useState(false);
  const [models, setModels] = useState<Record<string, string[] | string>>({});
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, []);

  useEffect(() => {
    if (!open) return;
    for (const ep of endpoints) {
      setModels((m) => ({ ...m, [ep.id]: m[ep.id] ?? "loading" }));
      api
        .listModels(ep.id)
        .then((list) => setModels((m) => ({ ...m, [ep.id]: list })))
        .catch((e) => setModels((m) => ({ ...m, [ep.id]: "error:" + errText(e) })));
    }
  }, [open, endpoints, refreshKey]);

  useEffect(() => {
    if (!open || !showLog) return;
    const load = () => api.serverLog().then(setLog).catch(() => {});
    load();
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
  }, [open, showLog]);

  const ep = endpoints.find((e) => e.id === endpointId);
  const label = ep ? (model ? `${ep.name} · ${model}` : ep.name) : tx("Choose a model");
  const st = status?.state;
  // Only the chosen engine's state matters on the button: say so when ds4 isn't ready.
  const busy = ep?.managed && st && st !== "ready" && st !== "external" ? SERVER_LABEL[st] : "";
  const server = async (fn: () => Promise<void>) => {
    setServerErr("");
    try {
      await fn();
    } catch (e) {
      setServerErr(errText(e));
    }
  };

  return (
    <div className="model-picker no-drag" ref={box}>
      <button className="model-btn" onClick={() => setOpen(!open)}>
        {busy && <span className={`server-dot ${st}`} />}
        {label}
        {busy && <span className="muted"> · {busy}</span>}
        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5"><path d="m6 9 6 6 6-6" /></svg>
      </button>
      {open && (
        <div className="popover wide">
          {endpoints.map((e) => {
            const m = models[e.id];
            return (
              <div key={e.id} className="picker-group">
                <div className="picker-head">{e.name}</div>
                {e.managed && status && (
                  <div className="picker-server">
                    <span className={`server-dot ${st}`} />
                    <span className="grow small">{status.message || SERVER_LABEL[st ?? "stopped"]}</span>
                    {(st === "stopped" || st === "error") && (
                      <button className="link small" onClick={() => server(api.startServer)}>{tx("Start")}</button>
                    )}
                    {(st === "starting" || st === "ready") && (
                      <button className="link small" onClick={() => server(api.stopServer)}>{tx("Stop")}</button>
                    )}
                    <button className="link small" onClick={() => setShowLog(!showLog)}>{showLog ? tx("Hide log") : tx("Log")}</button>
                  </div>
                )}
                {e.managed && serverErr && <div className="picker-note err">{serverErr}</div>}
                {e.managed && showLog && <pre className="log">{log || "(no log yet)"}</pre>}
                <button
                  className={"picker-item" + (e.id === endpointId && !model ? " active" : "")}
                  onClick={() => { onChange(e.id, ""); setOpen(false); }}
                >
                  {e.model ? tx("Default ({model})", { model: e.model }) : tx("Server default")}
                </button>
                {m === "loading" && <div className="picker-note">{tx("Loading models…")}</div>}
                {typeof m === "string" && m.startsWith("error:") && <div className="picker-note err">{m.slice(6)}</div>}
                {Array.isArray(m) &&
                  m.map((id) => (
                    <button
                      key={id}
                      className={"picker-item mono" + (e.id === endpointId && model === id ? " active" : "")}
                      onClick={() => { onChange(e.id, id); setOpen(false); }}
                    >
                      {id}
                    </button>
                  ))}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
