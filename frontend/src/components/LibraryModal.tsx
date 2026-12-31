import { useEffect, useState } from "react";
import type { DownloadJob, Endpoint, HFFile, HFRepo, InstalledModel, LibraryInfo } from "../types";
import { api, errText, onEvent } from "../api";
import { fmtBytes } from "../lib/format";
import SmallModelCard from "./SmallModelCard";

import { tx } from "../i18n";
const SOURCE: Record<string, string> = { ds4: tx("ds4"), lmstudio: tx("LM Studio"), ollama: tx("Ollama") };

export default function LibraryModal({ endpoints, onClose, onUse }: { endpoints: Endpoint[]; onClose: () => void; onUse: (endpointId: string, model: string) => void }) {
  const [tab, setTab] = useState<"installed" | "download">("installed");
  const [info, setInfo] = useState<LibraryInfo | null>(null);
  const [jobs, setJobs] = useState<DownloadJob[]>([]);
  const [err, setErr] = useState("");
  const [confirm, setConfirm] = useState<InstalledModel | null>(null);

  const load = () => api.library().then(setInfo).catch((e) => setErr(errText(e)));
  useEffect(() => {
    void load();
    api.downloadJobs().then(setJobs).catch(() => {});
    return onEvent<DownloadJob>("library:job", (j) => {
      setJobs((prev) => {
        const i = prev.findIndex((x) => x.id === j.id);
        return i >= 0 ? prev.map((x, k) => (k === i ? j : x)) : [...prev, j];
      });
      if (j.status === "done") void load();
    });
  }, []);

  const total = info?.models.reduce((s, m) => s + m.bytes, 0) ?? 0;
  const lmEp = endpoints.find((e) => e.kind === "lmstudio");
  const olEp = endpoints.find((e) => e.kind === "ollama");

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal wide" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{tx("Model library")}</h2>
          <button className="icon-btn" onClick={onClose} aria-label={tx("Close")}>
            ✕
          </button>
        </div>
        <div className="tabs">
          <button className={tab === "installed" ? "on" : ""} onClick={() => setTab("installed")}>{tx("Installed")}</button>
          <button className={tab === "download" ? "on" : ""} onClick={() => setTab("download")}>{tx("Download")}</button>
        </div>
        <div className="modal-body">
          {info && (
            <div className="disk">
              <span className="mem-bar wide">
                <i style={{ width: `${info.diskTotal ? Math.round(((info.diskTotal - info.diskFree) / info.diskTotal) * 100) : 0}%` }} />
              </span>
              <span className="muted small">{tx("Models use {total} · {diskFree} free on disk", { total: fmtBytes(total), diskFree: fmtBytes(info.diskFree) })}</span>
            </div>
          )}
          {err && <div className="error small">{err}</div>}
          {tab === "installed" && info && (
            <>
              <SmallModelCard onDone={() => void load()} />
              {info.notes.map((n) => (
                <div key={n} className="muted small">
                  {n}
                </div>
              ))}
              <table className="lib-table">
                <tbody>
                  {info.models.map((m) => (
                    <tr key={m.source + m.name}>
                      <td>
                        <div className="mem-name">
                          {m.name} {m.active && <span className="badge">{tx("in use by ds4")}</span>}
                        </div>
                        <div className="muted small">
                          {SOURCE[m.source]}
                          {m.format ? ` · ${m.format.toUpperCase()}` : ""}
                        </div>
                      </td>
                      <td className="num">{fmtBytes(m.bytes)}</td>
                      <td className="actions">
                        {m.source !== "ds4" && (
                          <button className="small-btn" onClick={() => onUse(m.endpointId, m.source === "ollama" ? m.id : "")}>{tx("Chat")}</button>
                        )}
                        {m.path && (
                          <button className="small-btn" onClick={() => void api.revealPath(m.path)}>{tx("Show")}</button>
                        )}
                        <button className="small-btn danger" onClick={() => setConfirm(m)}>{tx("Delete")}</button>
                      </td>
                    </tr>
                  ))}
                  {info.models.length === 0 && (
                    <tr>
                      <td className="muted">{tx("No models found. Download one from the Download tab.")}</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </>
          )}
          {tab === "download" && <DownloadTab lmEp={lmEp} olEp={olEp} lmDir={info?.lmDir ?? ""} onError={setErr} />}
          {jobs.length > 0 && (
            <div className="jobs">
              <div className="pop-title">{tx("Downloads")}</div>
              {jobs.map((j) => (
                <div className="job" key={j.id}>
                  <div className="grow">
                    <div className="mem-name">{j.name}</div>
                    <div className="muted small">
                      {SOURCE[j.target]} ·{" "}
                      {j.status === "downloading"
                        ? j.total > 0
                          ? tx("{done} of {total}", { done: fmtBytes(j.done), total: fmtBytes(j.total) })
                          : j.message || tx("starting…")
                        : j.status === "done"
                          ? tx("Done")
                          : j.message || j.status}
                    </div>
                    {j.status === "downloading" && j.total > 0 && (
                      <span className="mem-bar wide">
                        <i style={{ width: `${Math.round((j.done / j.total) * 100)}%` }} />
                      </span>
                    )}
                  </div>
                  {j.status === "downloading" && (
                    <button className="small-btn" onClick={() => void api.cancelDownload(j.id)}>{tx("Cancel")}</button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
      {confirm && (
        <div className="modal-backdrop top" onMouseDown={(e) => { e.stopPropagation(); setConfirm(null); }}>
          <div className="modal narrow" onMouseDown={(e) => e.stopPropagation()}>
            <div className="modal-head">
              <h2>{tx("Delete {name}?", { name: confirm.name })}</h2>
            </div>
            <div className="modal-body">
              <p>
                {confirm.source === "ollama"
                  ? tx("Ollama will delete this model and free {bytes}. This can't be undone, but you can download it again.", { bytes: fmtBytes(confirm.bytes) })
                  : confirm.source === "ds4"
                    ? tx("The file moves to the Trash ({bytes}). Empty the Trash to free the space.", { bytes: fmtBytes(confirm.bytes) })
                    : tx("The folder moves to the Trash ({bytes}). Empty the Trash to free the space.", { bytes: fmtBytes(confirm.bytes) })}
                {confirm.active && tx(" ds4 uses this model, so it won't start until you download a model again.")}
              </p>
            </div>
            <div className="modal-foot">
              <button className="secondary" onClick={() => setConfirm(null)}>{tx("Cancel")}</button>
              <button
                className="primary danger"
                onClick={async () => {
                  const m = confirm;
                  setConfirm(null);
                  try {
                    await api.deleteModel(m);
                    await load();
                  } catch (e) {
                    setErr(errText(e));
                  }
                }}
              >{tx("Delete")}</button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function DownloadTab({ lmEp, olEp, lmDir, onError }: { lmEp?: Endpoint; olEp?: Endpoint; lmDir: string; onError: (e: string) => void }) {
  const [src, setSrc] = useState<"hf" | "ollama" | "ds4">("hf");
  const [q, setQ] = useState("");
  const [repos, setRepos] = useState<HFRepo[] | null>(null);
  const [repo, setRepo] = useState("");
  const [files, setFiles] = useState<HFFile[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");

  const search = async () => {
    if (!q.trim()) return;
    setBusy(true);
    onError("");
    setRepo("");
    setFiles(null);
    try {
      setRepos(await api.searchHF(q));
    } catch (e) {
      onError(errText(e));
    } finally {
      setBusy(false);
    }
  };
  const open = async (id: string) => {
    setRepo(id);
    setFiles(null);
    try {
      setFiles(await api.hfFiles(id));
    } catch (e) {
      onError(errText(e));
    }
  };
  return (
    <div className="dl">
      <div className="seg">
        <button className={src === "hf" ? "on" : ""} onClick={() => setSrc("hf")}>{tx("Hugging Face → LM Studio")}</button>
        <button className={src === "ollama" ? "on" : ""} onClick={() => setSrc("ollama")} disabled={!olEp}>{tx("Ollama")}</button>
        <button className={src === "ds4" ? "on" : ""} onClick={() => setSrc("ds4")}>{tx("ds4")}</button>
      </div>
      {src === "hf" && (
        <>
          <p className="muted small">{tx("Search GGUF models on Hugging Face. Files go to")}{" "}{lmDir || tx("LM Studio's models folder")}{tx(", where")}{" "}{lmEp ? tx("LM Studio") : tx("LM Studio (not set up in Models)")}{" "}{tx("finds them.")}</p>
          <div className="row">
            <input className="grow" placeholder={tx("Search, e.g. qwen4 35b")} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => e.key === "Enter" && void search()} />
            <button className="primary" disabled={busy} onClick={() => void search()}>
              {busy ? tx("Searching…") : tx("Search")}
            </button>
          </div>
          {repos && !repo && (
            <div className="hf-list">
              {repos.length === 0 && <div className="muted small">{tx("Nothing found.")}</div>}
              {repos.map((r) => (
                <button key={r.id} className="hf-item" onClick={() => void open(r.id)}>
                  <span className="grow mono">{r.id}</span>
                  <span className="muted small">{tx("{v0} downloads", { v0: r.downloads.toLocaleString() })}</span>
                </button>
              ))}
            </div>
          )}
          {repo && (
            <div className="hf-list">
              <button className="link small" onClick={() => setRepo("")}>{tx("‹ Back to results")}</button>
              <div className="mem-name mono">{repo}</div>
              {!files && <div className="muted small">{tx("Loading files…")}</div>}
              {files?.length === 0 && <div className="muted small">{tx("This repo has no GGUF files.")}</div>}
              {files?.map((f) => (
                <div className="hf-file" key={f.name}>
                  <span className="grow mono small">{f.name}</span>
                  {f.quant && <span className="badge">{f.quant}</span>}
                  {f.files.length > 1 && <span className="muted small">{tx("{length} parts", { length: f.files.length })}</span>}
                  <span className="num">{fmtBytes(f.bytes)}</span>
                  <button
                    className="small-btn"
                    onClick={async () => {
                      try {
                        await api.downloadHF(repo, f);
                      } catch (e) {
                        onError(errText(e));
                      }
                    }}
                  >{tx("Download")}</button>
                </div>
              ))}
              <p className="muted small">{tx("On a 128 GB Mac, files up to about 90 GB load comfortably. Q4_K_M is a good balance of size and quality.")}</p>
            </div>
          )}
        </>
      )}
      {src === "ollama" && olEp && (
        <>
          <p className="muted small">{tx("Type a model name from ollama.com/library, like qwen3:8b. Ollama starts if it isn't running.")}</p>
          <div className="row">
            <input className="grow mono" placeholder={tx("qwen3:8b")} value={name} onChange={(e) => setName(e.target.value)} />
            <button className="primary" onClick={async () => { try { await api.pullOllama(olEp.id, name); setName(""); } catch (e) { onError(errText(e)); } }}>{tx("Download")}</button>
          </div>
        </>
      )}
      {src === "ds4" && (
        <>
          <p className="muted small">{tx("Runs ds4's download_model.sh with a variant name, such as ds4f-q2. See the ds4 README for the list.")}</p>
          <div className="row">
            <input className="grow mono" placeholder={tx("ds4f-q2")} value={name} onChange={(e) => setName(e.target.value)} />
            <button className="primary" onClick={async () => { try { await api.downloadDs4(name); setName(""); } catch (e) { onError(errText(e)); } }}>{tx("Download")}</button>
          </div>
        </>
      )}
    </div>
  );
}
