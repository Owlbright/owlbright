import { useEffect, useState } from "react";
import type { DownloadJob, Endpoint, HFFile, HFRepo, InstalledModel, LibraryInfo } from "../types";
import { api, errText, onEvent } from "../api";
import { fmtBytes } from "../lib/format";
import SmallModelCard from "./SmallModelCard";

const SOURCE: Record<string, string> = { ds4: "ds4", lmstudio: "LM Studio", ollama: "Ollama" };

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
          <h2>Model library</h2>
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            ✕
          </button>
        </div>
        <div className="tabs">
          <button className={tab === "installed" ? "on" : ""} onClick={() => setTab("installed")}>
            Installed
          </button>
          <button className={tab === "download" ? "on" : ""} onClick={() => setTab("download")}>
            Download
          </button>
        </div>
        <div className="modal-body">
          {info && (
            <div className="disk">
              <span className="mem-bar wide">
                <i style={{ width: `${info.diskTotal ? Math.round(((info.diskTotal - info.diskFree) / info.diskTotal) * 100) : 0}%` }} />
              </span>
              <span className="muted small">
                Models use {fmtBytes(total)} · {fmtBytes(info.diskFree)} free on disk
              </span>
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
                          {m.name} {m.active && <span className="badge">in use by ds4</span>}
                        </div>
                        <div className="muted small">
                          {SOURCE[m.source]}
                          {m.format ? ` · ${m.format.toUpperCase()}` : ""}
                        </div>
                      </td>
                      <td className="num">{fmtBytes(m.bytes)}</td>
                      <td className="actions">
                        {m.source !== "ds4" && (
                          <button className="small-btn" onClick={() => onUse(m.endpointId, m.source === "ollama" ? m.id : "")}>
                            Chat
                          </button>
                        )}
                        {m.path && (
                          <button className="small-btn" onClick={() => void api.revealPath(m.path)}>
                            Show
                          </button>
                        )}
                        <button className="small-btn danger" onClick={() => setConfirm(m)}>
                          Delete
                        </button>
                      </td>
                    </tr>
                  ))}
                  {info.models.length === 0 && (
                    <tr>
                      <td className="muted">No models found. Download one from the Download tab.</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </>
          )}
          {tab === "download" && <DownloadTab lmEp={lmEp} olEp={olEp} lmDir={info?.lmDir ?? ""} onError={setErr} />}
          {jobs.length > 0 && (
            <div className="jobs">
              <div className="pop-title">Downloads</div>
              {jobs.map((j) => (
                <div className="job" key={j.id}>
                  <div className="grow">
                    <div className="mem-name">{j.name}</div>
                    <div className="muted small">
                      {SOURCE[j.target]} ·{" "}
                      {j.status === "downloading"
                        ? j.total > 0
                          ? `${fmtBytes(j.done)} of ${fmtBytes(j.total)}`
                          : j.message || "starting…"
                        : j.status === "done"
                          ? "Done"
                          : j.message || j.status}
                    </div>
                    {j.status === "downloading" && j.total > 0 && (
                      <span className="mem-bar wide">
                        <i style={{ width: `${Math.round((j.done / j.total) * 100)}%` }} />
                      </span>
                    )}
                  </div>
                  {j.status === "downloading" && (
                    <button className="small-btn" onClick={() => void api.cancelDownload(j.id)}>
                      Cancel
                    </button>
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
              <h2>Delete {confirm.name}?</h2>
            </div>
            <div className="modal-body">
              <p>
                {confirm.source === "ollama"
                  ? `Ollama will delete this model and free ${fmtBytes(confirm.bytes)}. This can't be undone, but you can download it again.`
                  : `The ${confirm.source === "ds4" ? "file" : "folder"} moves to the Trash (${fmtBytes(confirm.bytes)}). Empty the Trash to free the space.`}
                {confirm.active && " ds4 uses this model, so it won't start until you download a model again."}
              </p>
            </div>
            <div className="modal-foot">
              <button className="secondary" onClick={() => setConfirm(null)}>
                Cancel
              </button>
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
              >
                Delete
              </button>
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
        <button className={src === "hf" ? "on" : ""} onClick={() => setSrc("hf")}>
          Hugging Face → LM Studio
        </button>
        <button className={src === "ollama" ? "on" : ""} onClick={() => setSrc("ollama")} disabled={!olEp}>
          Ollama
        </button>
        <button className={src === "ds4" ? "on" : ""} onClick={() => setSrc("ds4")}>
          ds4
        </button>
      </div>
      {src === "hf" && (
        <>
          <p className="muted small">
            Search GGUF models on Hugging Face. Files go to {lmDir || "LM Studio's models folder"}, where {lmEp ? "LM Studio" : "LM Studio (not set up in Models)"} finds them.
          </p>
          <div className="row">
            <input className="grow" placeholder="Search, e.g. qwen4 35b" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => e.key === "Enter" && void search()} />
            <button className="primary" disabled={busy} onClick={() => void search()}>
              {busy ? "Searching…" : "Search"}
            </button>
          </div>
          {repos && !repo && (
            <div className="hf-list">
              {repos.length === 0 && <div className="muted small">Nothing found.</div>}
              {repos.map((r) => (
                <button key={r.id} className="hf-item" onClick={() => void open(r.id)}>
                  <span className="grow mono">{r.id}</span>
                  <span className="muted small">{r.downloads.toLocaleString()} downloads</span>
                </button>
              ))}
            </div>
          )}
          {repo && (
            <div className="hf-list">
              <button className="link small" onClick={() => setRepo("")}>
                ‹ Back to results
              </button>
              <div className="mem-name mono">{repo}</div>
              {!files && <div className="muted small">Loading files…</div>}
              {files?.length === 0 && <div className="muted small">This repo has no GGUF files.</div>}
              {files?.map((f) => (
                <div className="hf-file" key={f.name}>
                  <span className="grow mono small">{f.name}</span>
                  {f.quant && <span className="badge">{f.quant}</span>}
                  {f.files.length > 1 && <span className="muted small">{f.files.length} parts</span>}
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
                  >
                    Download
                  </button>
                </div>
              ))}
              <p className="muted small">On a 128 GB Mac, files up to about 90 GB load comfortably. Q4_K_M is a good balance of size and quality.</p>
            </div>
          )}
        </>
      )}
      {src === "ollama" && olEp && (
        <>
          <p className="muted small">Type a model name from ollama.com/library, like qwen3:8b. Ollama starts if it isn't running.</p>
          <div className="row">
            <input className="grow mono" placeholder="qwen3:8b" value={name} onChange={(e) => setName(e.target.value)} />
            <button className="primary" onClick={async () => { try { await api.pullOllama(olEp.id, name); setName(""); } catch (e) { onError(errText(e)); } }}>
              Download
            </button>
          </div>
        </>
      )}
      {src === "ds4" && (
        <>
          <p className="muted small">Runs ds4's download_model.sh with a variant name, such as ds4f-q2. See the ds4 README for the list.</p>
          <div className="row">
            <input className="grow mono" placeholder="ds4f-q2" value={name} onChange={(e) => setName(e.target.value)} />
            <button className="primary" onClick={async () => { try { await api.downloadDs4(name); setName(""); } catch (e) { onError(errText(e)); } }}>
              Download
            </button>
          </div>
        </>
      )}
    </div>
  );
}
