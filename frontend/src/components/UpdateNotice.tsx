import { useEffect, useState } from "react";
import { api, errText, onEvent } from "../api";
import type { UpdateInfo } from "../types";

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
  return (
    <div className="banner info update-notice" role="status">
      <span>
        Owlbright {info.latest} is available. Update with: <code>{info.command}</code>
      </span>
      <span className="row gap0">
        <button className="ghost small" onClick={copy}>{copied ? "Copied" : "Copy"}</button>
        <button
          className="ghost small"
          onClick={() => {
            localStorage.setItem(DISMISSED, info.latest);
            setInfo(null);
          }}
        >
          Dismiss
        </button>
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
      if (u.error) setMsg(`Couldn't check: ${u.error}`);
      else if (u.available) setMsg(`Owlbright ${u.latest} is available. Update with: ${u.command}`);
      else setMsg(`You have the latest version${u.latest ? ` (${u.latest})` : ""}.`);
    } catch (e) {
      setMsg(`Couldn't check: ${errText(e)}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div>
      <label className="check">
        <input type="checkbox" checked={!off} onChange={(e) => onChange(!e.target.checked)} /> Check for updates once a day
        <span className="muted small">&nbsp;(asks GitHub for the latest version; nothing about you is sent)</span>
      </label>
      <div className="row gap0">
        <button className="ghost small" disabled={busy} onClick={() => void check()}>
          {busy ? "Checking…" : "Check now"}
        </button>
        <span className="muted small">&nbsp;{version ? `This is Owlbright ${version}. ` : ""}{msg}</span>
      </div>
    </div>
  );
}
