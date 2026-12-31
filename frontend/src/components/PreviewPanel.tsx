import { useEffect, useRef, useState } from "react";
import { isDark } from "../theme";
import type { RunResult } from "../types";
import { api, errText } from "../api";

import { tx } from "../i18n";
export type PanelItem = { kind: "preview" | "run"; lang: string; code: string };

// Side panel that previews HTML, SVG and Mermaid, or runs Python and Go in a
// sandbox after the user confirms.
export default function PreviewPanel({ item, onClose }: { item: PanelItem; onClose: () => void }) {
  const [tab, setTab] = useState<"view" | "code">("view");
  useEffect(() => setTab("view"), [item]);
  const title = item.kind === "run" ? `Run ${item.lang === "go" || item.lang === "golang" ? "Go" : "Python"}` : `Preview ${item.lang.toUpperCase()}`;
  return (
    <aside className="side-panel">
      <div className="side-head">
        <b className="grow">{title}</b>
        <div className="seg small">
          <button className={tab === "view" ? "on" : ""} onClick={() => setTab("view")}>
            {item.kind === "run" ? tx("Output") : tx("Preview")}
          </button>
          <button className={tab === "code" ? "on" : ""} onClick={() => setTab("code")}>{tx("Code")}</button>
        </div>
        <button className="icon-btn" onClick={onClose} aria-label={tx("Close panel")}>
          ✕
        </button>
      </div>
      <div className="side-body">
        {tab === "code" ? (
          <pre className="side-code">{item.code}</pre>
        ) : item.kind === "run" ? (
          <Runner item={item} />
        ) : item.lang === "mermaid" ? (
          <MermaidView code={item.code} />
        ) : (
          <iframe
            className="side-frame"
            title={tx("Preview")}
            sandbox="allow-scripts"
            srcDoc={item.lang === "svg" || item.lang === "xml" ? `<!doctype html><body style="margin:0;display:grid;place-items:center;min-height:100vh">${item.code}</body>` : item.code}
          />
        )}
      </div>
    </aside>
  );
}

function Runner({ item }: { item: PanelItem }) {
  const [res, setRes] = useState<RunResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    setRes(null);
    setErr("");
  }, [item]);
  const run = async () => {
    setBusy(true);
    setErr("");
    try {
      setRes(await api.runCode(item.lang, item.code));
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="runner">
      <div className="run-note">{tx("Runs on your Mac in a sandbox: no internet, no access to your files outside a scratch folder, stopped after 30 seconds. Only run code you're comfortable with.")}</div>
      <button className="primary" disabled={busy} onClick={() => void run()}>
        {busy ? tx("Running…") : res ? tx("Run again") : tx("Run")}
      </button>
      {err && <div className="error small">{err}</div>}
      {res && (
        <div className="run-out">
          <div className="muted small">
            {res.timedOut ? tx("Stopped after 30 seconds") : tx("Exit code {exitCode}", { exitCode: res.exitCode })}{" "}{tx("· {durationMs} ms", { durationMs: res.durationMs })}{res.truncated ? tx(" · output cut") : ""}
          </div>
          {res.stdout && <pre className="out">{res.stdout}</pre>}
          {res.stderr && <pre className="out err">{res.stderr}</pre>}
          {!res.stdout && !res.stderr && <div className="muted small">{tx("No output.")}</div>}
          {res.files.length > 0 && (
            <div className="muted small">{tx("Files written: {v1}{v2}", { v1: res.files.join(", "), v2: " " })}<button className="link small" onClick={() => void api.revealPath(res.folder + "/" + res.files[0])}>{tx("Show in Finder")}</button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

let mermaidLoad: Promise<typeof import("mermaid").default> | null = null;

function MermaidView({ code }: { code: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    let alive = true;
    setErr("");
    if (!mermaidLoad) {
      mermaidLoad = import("mermaid").then((m) => {
        const dark = isDark();
        m.default.initialize({ startOnLoad: false, theme: dark ? "dark" : "neutral", securityLevel: "strict" });
        return m.default;
      });
    }
    mermaidLoad
      .then((m) => m.render("mmd-" + Math.random().toString(36).slice(2), code))
      .then(({ svg }) => {
        if (alive && box.current) box.current.innerHTML = svg;
      })
      .catch((e) => alive && setErr(errText(e)));
    return () => {
      alive = false;
    };
  }, [code]);
  return (
    <>
      {err && <div className="error small">{tx("This diagram has an error: {err}", { err })}</div>}
      <div className="mermaid-box" ref={box} />
    </>
  );
}
