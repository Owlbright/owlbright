import { useEffect, useRef, useState } from "react";
import type { Endpoint } from "../types";
import { api, errText } from "../api";

interface Props {
  endpoints: Endpoint[];
  endpointId: string;
  model: string;
  onChange: (endpointId: string, model: string) => void;
  refreshKey: number; // bump to reload model lists (e.g. when the server becomes ready)
}

export default function ModelPicker({ endpoints, endpointId, model, onChange, refreshKey }: Props) {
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

  const ep = endpoints.find((e) => e.id === endpointId);
  const label = ep ? (model ? `${ep.name} · ${model}` : ep.name) : "Choose a model";

  return (
    <div className="model-picker no-drag" ref={box}>
      <button className="model-btn" onClick={() => setOpen(!open)}>
        {label}
        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5"><path d="m6 9 6 6 6-6" /></svg>
      </button>
      {open && (
        <div className="popover wide">
          {endpoints.map((e) => {
            const m = models[e.id];
            return (
              <div key={e.id} className="picker-group">
                <div className="picker-head">{e.name}</div>
                <button
                  className={"picker-item" + (e.id === endpointId && !model ? " active" : "")}
                  onClick={() => { onChange(e.id, ""); setOpen(false); }}
                >
                  {e.model ? `Default (${e.model})` : "Server default"}
                </button>
                {m === "loading" && <div className="picker-note">Loading models…</div>}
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
