import { useEffect, useRef, useState } from "react";
import type { Endpoint } from "../types";
import { api, errText } from "../api";

import { tx } from "../i18n";
export interface Target {
  endpointId: string;
  model: string;
}

interface Props {
  endpoints: Endpoint[];
  value: Target | null;
  onChange: (t: Target | null) => void;
}

export function targetLabel(endpoints: Endpoint[], t: Target) {
  const ep = endpoints.find((e) => e.id === t.endpointId);
  return t.model || ep?.name || t.endpointId;
}

export default function CompareMenu({ endpoints, value, onChange }: Props) {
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
      api
        .listModels(ep.id)
        .then((list) => setModels((m) => ({ ...m, [ep.id]: list })))
        .catch((e) => setModels((m) => ({ ...m, [ep.id]: "error:" + errText(e) })));
    }
  }, [open, endpoints]);

  return (
    <div className="tools-menu" ref={box}>
      <button className={"tools-btn" + (value ? " on" : "")} title={tx("Ask a second model at the same time")} onClick={() => setOpen(!open)}>
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
          <rect x="3" y="4" width="7.5" height="16" rx="1.5" />
          <rect x="13.5" y="4" width="7.5" height="16" rx="1.5" />
        </svg>
        {value && <span className="cmp-label">{tx("vs {endpoints}", { endpoints: targetLabel(endpoints, value) })}</span>}
      </button>
      {open && (
        <div className="popover up wide">
          <div className="picker-head">{tx("Compare with a second model")}</div>
          <p className="muted small" style={{ margin: "0 8px 6px" }}>{tx("Each message goes to both models. Pick the answer you want to continue with.")}</p>
          {value && (
            <button className="picker-item" onClick={() => { onChange(null); setOpen(false); }}>{tx("Turn compare off")}</button>
          )}
          {endpoints.map((e) => {
            const m = models[e.id];
            return (
              <div key={e.id} className="picker-group">
                <div className="picker-head">{e.name}</div>
                <button className="picker-item" onClick={() => { onChange({ endpointId: e.id, model: "" }); setOpen(false); }}>
                  {e.model ? tx("Default ({model})", { model: e.model }) : tx("Server default")}
                </button>
                {typeof m === "string" && m.startsWith("error:") && <div className="picker-note err">{m.slice(6)}</div>}
                {Array.isArray(m) &&
                  m.map((id) => (
                    <button key={id} className={"picker-item mono" + (value?.endpointId === e.id && value.model === id ? " active" : "")} onClick={() => { onChange({ endpointId: e.id, model: id }); setOpen(false); }}>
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
