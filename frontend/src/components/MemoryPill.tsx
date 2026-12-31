import { useEffect, useRef, useState } from "react";
import type { FitCheck, LoadedModel, MemoryStatus } from "../types";
import { api, errText } from "../api";
import { fmtBytes } from "../lib/format";

import { tx } from "../i18n";
const SOURCE: Record<string, string> = { ds4: tx("ds4"), lmstudio: tx("LM Studio"), ollama: tx("Ollama") };

function ModelRow({ m, onUnload }: { m: LoadedModel; onUnload: (m: LoadedModel) => Promise<void> }) {
  const [busy, setBusy] = useState(false);
  return (
    <div className="mem-model">
      <div className="grow">
        <div className="mem-name">{m.name}</div>
        <div className="muted small">
          {SOURCE[m.source]} · {fmtBytes(m.bytes)}
          {m.note ? ` · ${m.note}` : ""}
        </div>
      </div>
      {m.canUnload && (
        <button
          className="small-btn"
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            try {
              await onUnload(m);
            } finally {
              setBusy(false);
            }
          }}
        >
          {busy ? tx("Unloading…") : tx("Unload")}
        </button>
      )}
    </div>
  );
}

// Memory pill in the top bar: RAM in use and the models holding it.
export default function MemoryPill({ refreshKey }: { refreshKey: number }) {
  const [mem, setMem] = useState<MemoryStatus | null>(null);
  const [open, setOpen] = useState(false);
  const [err, setErr] = useState("");
  const box = useRef<HTMLDivElement>(null);

  const load = () => api.memory().then(setMem).catch(() => {});
  useEffect(() => {
    void load();
    const t = setInterval(load, open ? 3000 : 15000);
    return () => clearInterval(t);
  }, [open, refreshKey]);
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener("mousedown", close);
    return () => window.removeEventListener("mousedown", close);
  }, [open]);

  if (!mem || !mem.totalBytes) return null;
  const pct = mem.usedBytes / mem.totalBytes;
  const level = mem.pressure === "critical" || pct > 0.92 ? "high" : mem.pressure === "warning" || pct > 0.8 ? "mid" : "low";
  const unload = async (m: LoadedModel) => {
    setErr("");
    try {
      await api.unloadModel(m.source, m.endpointId, m.id);
      await load();
    } catch (e) {
      setErr(errText(e));
    }
  };
  return (
    <div className="mem-wrap no-drag" ref={box}>
      <button className={"mem-pill " + level} onClick={() => setOpen(!open)} title={tx("Memory in use")}>
        <span className="mem-bar">
          <i style={{ width: `${Math.round(pct * 100)}%` }} />
        </span>{tx("{v1}/{v3} GB", { v1: Math.round(mem.usedBytes / 2 ** 30), v3: Math.round(mem.totalBytes / 2 ** 30) })}</button>
      {open && (
        <div className="popover mem-pop">
          <div className="pop-title">{tx("Memory")}</div>
          <div className="mem-big">
            <span className="mem-bar wide">
              <i className={level} style={{ width: `${Math.round(pct * 100)}%` }} />
            </span>
            <div className="muted small">{tx("{usedBytes} used · {availableBytes} free of {totalBytes}", { usedBytes: fmtBytes(mem.usedBytes), availableBytes: fmtBytes(mem.availableBytes), totalBytes: fmtBytes(mem.totalBytes) })}{mem.pressure !== "unknown" && mem.pressure !== "normal" ? tx(" · memory pressure {pressure}", { pressure: mem.pressure }) : ""}
            </div>
          </div>
          <div className="pop-title">{tx("Loaded models")}</div>
          {mem.models.length === 0 && <div className="muted small pad-s">{tx("No models are loaded right now.")}</div>}
          {mem.models.map((m) => (
            <ModelRow key={m.source + m.id} m={m} onUnload={unload} />
          ))}
          {err && <div className="error small">{err}</div>}
        </div>
      )}
    </div>
  );
}

// FitDialog warns before loading a model that probably won't fit.
export function FitDialog({ fit, onCancel, onContinue }: { fit: FitCheck; onCancel: () => void; onContinue: () => void }) {
  const [others, setOthers] = useState(fit.others);
  const [err, setErr] = useState("");
  const freed = fit.others.filter((o) => !others.includes(o)).reduce((s, m) => s + m.bytes, 0);
  const enough = fit.availableBytes + freed >= fit.needBytes;
  return (
    <div className="modal-backdrop" onMouseDown={onCancel}>
      <div className="modal narrow" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{tx("This model may not fit in memory")}</h2>
        </div>
        <div className="modal-body">
          <p>{tx("{message} Loading it anyway can make your Mac slow while it swaps to disk.", { message: fit.message })}</p>
          {others.length > 0 && (
            <>
              <p className="muted small">{tx("Unload another model to make room:")}</p>
              {others.map((m) => (
                <ModelRow
                  key={m.source + m.id}
                  m={m}
                  onUnload={async (x) => {
                    setErr("");
                    try {
                      await api.unloadModel(x.source, x.endpointId, x.id);
                      setOthers((o) => o.filter((y) => y !== x));
                    } catch (e) {
                      setErr(errText(e));
                    }
                  }}
                />
              ))}
            </>
          )}
          {err && <div className="error small">{err}</div>}
        </div>
        <div className="modal-foot">
          <button className="secondary" onClick={onCancel}>{tx("Cancel")}</button>
          <button className="primary" onClick={onContinue}>
            {enough ? tx("Send") : tx("Send anyway")}
          </button>
        </div>
      </div>
    </div>
  );
}
