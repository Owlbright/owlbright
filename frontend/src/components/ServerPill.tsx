import { useEffect, useRef, useState } from "react";
import type { ServerStatus } from "../types";
import { api, errText } from "../api";

const LABEL: Record<string, string> = {
  stopped: "Stopped",
  starting: "Loading model",
  ready: "Ready",
  external: "Ready",
  error: "Error",
};

export default function ServerPill({ status }: { status: ServerStatus | null }) {
  const [open, setOpen] = useState(false);
  const [log, setLog] = useState("");
  const [showLog, setShowLog] = useState(false);
  const [err, setErr] = useState("");
  const [elapsed, setElapsed] = useState(0);
  const box = useRef<HTMLDivElement>(null);
  const logRef = useRef<HTMLPreElement>(null);

  useEffect(() => {
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, []);

  useEffect(() => {
    if (status?.state !== "starting") return;
    const t = setInterval(() => setElapsed(Math.floor(Date.now() / 1000 - status.since)), 1000);
    return () => clearInterval(t);
  }, [status]);

  useEffect(() => {
    if (!open || !showLog) return;
    const load = () =>
      api.serverLog().then((l) => {
        setLog(l);
        requestAnimationFrame(() => logRef.current && (logRef.current.scrollTop = logRef.current.scrollHeight));
      });
    load();
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
  }, [open, showLog]);

  if (!status) return null;
  const st = status.state;
  const act = async (fn: () => Promise<void>) => {
    setErr("");
    try {
      await fn();
    } catch (e) {
      setErr(errText(e));
    }
  };

  return (
    <div className="server-pill-wrap no-drag" ref={box}>
      <button className={`server-pill ${st}`} onClick={() => setOpen(!open)}>
        <span className="dot" />
        ds4 · {LABEL[st]}
        {st === "starting" && elapsed > 0 && <span className="muted"> {fmt(elapsed)}</span>}
      </button>
      {open && (
        <div className="popover">
          <div className="popover-msg">{status.message || LABEL[st]}</div>
          {status.port > 0 && <div className="muted small mono">http://127.0.0.1:{status.port}/v1{status.pid ? ` · pid ${status.pid}` : ""}</div>}
          <div className="row gap">
            {(st === "stopped" || st === "error") && (
              <button className="primary" onClick={() => act(api.startServer)}>Start server</button>
            )}
            {(st === "starting" || st === "ready") && (
              <button className="secondary" onClick={() => act(api.stopServer)}>Stop server</button>
            )}
            <button className="secondary" onClick={() => setShowLog(!showLog)}>{showLog ? "Hide log" : "Show log"}</button>
          </div>
          {err && <div className="form-err">{err}</div>}
          {showLog && <pre className="log" ref={logRef}>{log || "(no log yet)"}</pre>}
        </div>
      )}
    </div>
  );
}

function fmt(s: number) {
  const m = Math.floor(s / 60);
  return m ? `${m}m ${s % 60}s` : `${s}s`;
}
