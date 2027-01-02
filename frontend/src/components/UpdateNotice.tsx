import { useEffect, useState } from "react";
import { api, errText, onEvent } from "../api";
import type { UpdateInfo } from "../types";

import { tx } from "../i18n";
const DISMISSED = "owlbright.update.dismissed";

// UpdateNotice is the quiet line shown when a newer release is out.
export function UpdateNotice() {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [copied, setCopied] = useState(false);
  useEffect(
    () =>
      onEvent<UpdateInfo>("update:available", (u) => {
        if (u.available && localStorage.getItem(DISMISSED) !== u.latest) setInfo(u);
      }),
    [],
  );
  if (!info) return null;
  const copy = () => {
    void navigator.clipboard.writeText(info.command).then(() => setCopied(true)).catch(() => {});
  };
  const download = info.download;
  return (
    <div className="banner info update-notice" role="status">
      {info.command ? (
        <span>{tx("Owlbright {latest} is available. Update with:", { latest: info.latest })}{" "}<code>{info.command}</code>
        </span>
      ) : (
        <span>{tx("Owlbright {latest} is available.", { latest: info.latest })}</span>
      )}
      <span className="row gap0">
        {info.command ? (
          <button className="ghost small" onClick={copy}>{copied ? tx("Copied") : tx("Copy")}</button>
        ) : download ? (
          <button className="ghost small" onClick={() => void api.openUpdatePage(download).catch(() => {})}>{tx("Download")}</button>
        ) : null}
        <button
          className="ghost small"
          onClick={() => {
            localStorage.setItem(DISMISSED, info.latest);
            setInfo(null);
          }}
        >{tx("Dismiss")}</button>
      </span>
    </div>
  );
}

// UpdateSettings is the "Check for updates" switch and button in Settings > General.
export function UpdateSettings({ off, onChange }: { off: boolean; onChange: (off: boolean) => void }) {
  const [version, setVersion] = useState("");
  const [msg, setMsg] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api.appVersion().then(setVersion).catch(() => {});
  }, []);
  const check = async () => {
    setBusy(true);
    setMsg("");
    try {
      const u = await api.checkForUpdate();
      if (u.error) setMsg(tx("Couldn't check: {error}", { error: u.error }));
      else if (u.available && u.command) setMsg(tx("Owlbright {latest} is available. Update with: {command}", { latest: u.latest, command: u.command }));
      else if (u.available) {
        setMsg(tx("Owlbright {latest} is available. Opening the download…", { latest: u.latest }));
        if (u.download) void api.openUpdatePage(u.download).catch(() => {});
      }
      else setMsg(tx("You have the latest version{v0}.", { v0: u.latest ? ` (${u.latest})` : "" }));
    } catch (e) {
      setMsg(tx("Couldn't check: {e}", { e: errText(e) }));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div>
      <label className="check">
        <input type="checkbox" checked={!off} onChange={(e) => onChange(!e.target.checked)} />{" "}{tx("Check for updates once a day")}<span className="muted small">{tx("\u00a0(asks GitHub for the latest version; nothing about you is sent)")}</span>
      </label>
      <div className="row gap0">
        <button className="ghost small" disabled={busy} onClick={() => void check()}>
          {busy ? tx("Checking…") : tx("Check now")}
        </button>
        <span className="muted small">{"\u00a0"}{version ? tx("This is Owlbright {version}. ", { version }) : ""}{msg}</span>
      </div>
    </div>
  );
}
