import { useEffect, useRef, useState } from "react";
import type { EmbedderStatus, IndexStatus, Project } from "../types";
import { api, errText } from "../api";
import { readAttachment, formatBytes } from "../lib/files";
import { textTokens, fmtTokens } from "../lib/tokens";
import { FileIcon } from "./MessageView";

import { tx } from "../i18n";
export interface IndexInfo {
  status?: IndexStatus;
  working?: string; // what's happening now
  error?: string;
}

interface Props {
  project: Project | null; // null: new project
  onClose: () => void;
  onSaved: (p: Project, foldersChanged: boolean) => void;
  onDeleted: (id: string) => void;
  index?: IndexInfo;
  embedder?: EmbedderStatus | null;
  onReindex?: (id: string) => void;
  onDownloadEmbedder?: () => void;
}

export default function ProjectModal({ project, onClose, onSaved, onDeleted, index, embedder, onReindex, onDownloadEmbedder }: Props) {
  const [p, setP] = useState<Project>(
    project ? { ...project, folders: project.folders ?? [] } : { id: "", name: "", instructions: "", files: [], folders: [], createdAt: Date.now(), updatedAt: Date.now() },
  );
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmDel, setConfirmDel] = useState(false);
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, [onClose]);

  const addFiles = async (list: File[]) => {
    setErr("");
    setBusy(true);
    try {
      const out = [...p.files];
      for (const f of list) {
        const a = await readAttachment(f);
        if (a.kind === "image") throw new Error(`${f.name}: images can't be project files yet; attach them in the chat instead.`);
        out.push(a);
      }
      setP({ ...p, files: out });
    } catch (e) {
      setErr(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    setErr("");
    try {
      const saved = await api.saveProject({ ...p, updatedAt: Date.now() });
      onSaved(saved, JSON.stringify(saved.folders ?? []) !== JSON.stringify(project?.folders ?? []));
      onClose();
    } catch (e) {
      setErr(errText(e));
    }
  };

  const size = textTokens(p.instructions) + p.files.reduce((n, f) => n + textTokens(f.content), 0);

  return (
    <div className="modal-backdrop" onMouseDown={onClose}>
      <div className="modal narrow" onMouseDown={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <h2>{project ? tx("Edit project") : tx("New project")}</h2>
          <button className="icon-btn" onClick={onClose}>×</button>
        </div>
        <div className="modal-body">
          <label>{tx("Name")}<input autoFocus value={p.name} placeholder={tx("e.g. Website redesign")} onChange={(e) => setP({ ...p, name: e.target.value })} />
          </label>
          <label>{tx("Instructions")}<textarea rows={6} value={p.instructions} placeholder={tx("How the model should work in this project: context, tone, what to focus on…")} onChange={(e) => setP({ ...p, instructions: e.target.value })} />
          </label>
          <div>
            <div className="field-label">{tx("Reference files")}</div>
            <p className="muted small">{tx("Sent with every message in this project's chats. They use context space, so keep them focused.")}</p>
            <div className="composer-files" style={{ marginTop: 6 }}>
              {p.files.map((f, i) => (
                <span key={i} className="chip">
                  <FileIcon /> {f.name} <em>{formatBytes(f.size)}</em>
                  <button aria-label={tx("Remove")} onClick={() => setP({ ...p, files: p.files.filter((_, j) => j !== i) })}>×</button>
                </span>
              ))}
              <button className="secondary small-btn" disabled={busy} onClick={() => input.current?.click()}>{busy ? tx("Reading…") : tx("Add files")}</button>
              <input ref={input} type="file" multiple hidden onChange={(e) => { void addFiles(Array.from(e.target.files ?? [])); e.target.value = ""; }} />
            </div>
            {size > 0 && <p className={"small " + (size > 12000 ? "err-text" : "muted")}>{tx("About {size} tokens of context per message.", { size: fmtTokens(size) })}{size > 12000 ? tx(" That's a lot for a 32k window.") : ""}</p>}
          </div>
          <div>
            <div className="field-label">{tx("Folders to search")}</div>
            <p className="muted small">{tx("The app indexes these folders on this Mac. For each message, it finds the most relevant parts and gives only those to the model, with links back to the files. Good for code repos and document folders.")}</p>
            {p.folders.map((f, i) => (
              <div className="row hist-row" key={f}>
                <span className="grow mono small">{f}</span>
                <button className="icon-btn" title={tx("Remove")} onClick={() => setP({ ...p, folders: p.folders.filter((_, j) => j !== i) })}>
                  ×
                </button>
              </div>
            ))}
            <button
              className="secondary small-btn"
              onClick={async () => {
                try {
                  const f = await api.chooseFolder();
                  if (f && !p.folders.includes(f)) setP({ ...p, folders: [...p.folders, f] });
                } catch (e) {
                  setErr(errText(e));
                }
              }}
            >{tx("Add folder")}</button>
            {project && (project.folders ?? []).length > 0 && (
              <div className="index-box">
                {index?.working ? (
                  <span className="pulse small">{index.working}</span>
                ) : index?.status ? (
                  <span className="muted small">{tx("{files} files, {chunks} pieces indexed", { files: index.status.files, chunks: index.status.chunks })}{index.status.chunks > 0 && index.status.embedded < index.status.chunks ? tx(" ({embedded} with meaning search)", { embedded: index.status.embedded }) : ""}
                    {index.status.truncated ? tx(". Only the first 5,000 files were indexed.") : "."}
                  </span>
                ) : null}
                {index?.error && <div className="error small">{index.error}</div>}
                <div className="row gap0">
                  <button className="link small" disabled={!!index?.working} onClick={() => onReindex?.(project.id)}>{tx("Update index")}</button>
                </div>
              </div>
            )}
            {p.folders.length > 0 && embedder && !embedder.ready && (
              <div className="index-box">
                {embedder.downloading ? (
                  <span className="small pulse">{tx("Downloading the search model…")}{" "}{embedder.total ? Math.round((embedder.done / embedder.total) * 100) + "%" : ""}
                  </span>
                ) : (
                  <>
                    <span className="muted small">{tx("Keyword search works now. For search by meaning (finds matches that use different words), download the small search model (about 23 MB, runs on this Mac).")}</span>
                    <button className="secondary small-btn" onClick={onDownloadEmbedder}>{tx("Download")}</button>
                  </>
                )}
                {embedder.error && <div className="error small">{embedder.error}</div>}
              </div>
            )}
          </div>
        </div>
        {err && <div className="form-err">{err}</div>}
        <div className="modal-foot">
          {project && (confirmDel ? (
            <>
              <span className="small muted">{tx("Delete the project? Its chats are kept.")}</span>
              <button className="link danger" onClick={async () => { await api.deleteProject(project.id); onDeleted(project.id); onClose(); }}>{tx("Delete")}</button>
              <button className="link" onClick={() => setConfirmDel(false)}>{tx("Keep")}</button>
            </>
          ) : (
            <button className="link danger" onClick={() => setConfirmDel(true)}>{tx("Delete project")}</button>
          ))}
          <span className="grow" />
          <button className="secondary" onClick={onClose}>{tx("Cancel")}</button>
          <button className="primary" onClick={save}>{project ? tx("Save") : tx("Create")}</button>
        </div>
      </div>
    </div>
  );
}
