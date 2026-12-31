import { forwardRef, useEffect, useImperativeHandle, useRef, useState, type ReactNode } from "react";
import type { Attachment, Prompt } from "../types";
import { readAttachment, formatBytes } from "../lib/files";
import { startRecording, type Recording } from "../lib/recorder";
import { api, errText, inWails } from "../api";
import { FileIcon } from "./MessageView";

import { tx } from "../i18n";
export interface ComposerHandle {
  focus: () => void;
  setText: (t: string) => void;
}

interface Props {
  streaming: boolean;
  disabled?: boolean;
  placeholder: string;
  onSend: (text: string, files: Attachment[]) => void;
  onStop: () => void;
  droppedFiles?: File[];
  onDroppedConsumed?: () => void;
  toolbar?: ReactNode;
  meter?: ReactNode;
  prompts?: Prompt[];
  autoFocus?: boolean;
  compact?: boolean;
  voiceReady?: boolean;
  onVoiceSetup?: () => void;
}

const Composer = forwardRef<ComposerHandle, Props>(function Composer(
  { streaming, disabled, placeholder, onSend, onStop, droppedFiles, onDroppedConsumed, toolbar, meter, prompts = [], autoFocus = true, compact, voiceReady, onVoiceSetup },
  ref,
) {
  const [text, setText] = useState("");
  const [files, setFiles] = useState<Attachment[]>([]);
  const [busy, setBusy] = useState(0);
  const [err, setErr] = useState("");
  const [sel, setSel] = useState(0);
  const [menuClosed, setMenuClosed] = useState(false);
  const ta = useRef<HTMLTextAreaElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const rec = useRef<Recording | null>(null);
  const [mic, setMic] = useState<"idle" | "recording" | "working">("idle");
  const [level, setLevel] = useState(0);

  useEffect(() => {
    if (mic !== "recording") return;
    const t = setInterval(() => setLevel(rec.current?.level() ?? 0), 80);
    return () => clearInterval(t);
  }, [mic]);
  useEffect(
    () => () => {
      rec.current?.cancel();
      if (inWails()) void api.cancelRecording();
    },
    [],
  );
  const native = inWails(); // the app records natively; the browser preview uses the web view

  const toggleMic = async () => {
    setErr("");
    if (mic === "working") return;
    if (mic === "recording") {
      const r = rec.current;
      rec.current = null;
      setMic("working");
      try {
        const said = native ? (await api.stopRecording()).trim() : (await api.transcribe(await r!.stop())).trim();
        if (said) setText((t) => (t.trim() ? t.replace(/\s*$/, " ") : "") + said);
        ta.current?.focus();
      } catch (e) {
        setErr(errText(e));
      } finally {
        setMic("idle");
      }
      return;
    }
    if (!voiceReady) {
      onVoiceSetup?.();
      return;
    }
    try {
      if (native) {
        setMic("working");
        await api.startRecording();
      } else {
        rec.current = await startRecording();
      }
      setMic("recording");
    } catch (e) {
      setMic("idle");
      setErr(errText(e).includes("Permission") || errText(e).includes("NotAllowed") ? tx("The microphone is blocked. Allow it for Owlbright in System Settings → Privacy & Security → Microphone.") : errText(e));
    }
  };

  useImperativeHandle(ref, () => ({ focus: () => ta.current?.focus(), setText: (t: string) => setText(t) }), []);

  useEffect(() => {
    const el = ta.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, 260) + "px";
  }, [text]);

  useEffect(() => {
    if (autoFocus) ta.current?.focus();
  }, [autoFocus]);

  const addFiles = async (list: File[]) => {
    setErr("");
    for (const f of list) {
      setBusy((n) => n + 1);
      try {
        const a = await readAttachment(f);
        setFiles((prev) => [...prev, a]);
      } catch (e) {
        setErr(e instanceof Error ? e.message : String(e));
      } finally {
        setBusy((n) => n - 1);
      }
    }
  };

  useEffect(() => {
    if (droppedFiles?.length) {
      void addFiles(droppedFiles);
      onDroppedConsumed?.();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [droppedFiles]);

  // "/name" at the start opens the prompt menu.
  const slash = /^\/([\w-]*)$/.exec(text);
  const matches = slash && !menuClosed
    ? prompts.filter((p) => p.name.startsWith(slash[1].toLowerCase()) || p.title.toLowerCase().includes(slash[1].toLowerCase())).slice(0, 8)
    : [];
  useEffect(() => {
    setSel(0);
    if (!text.startsWith("/")) setMenuClosed(false);
  }, [text]);

  const pick = (p: Prompt) => {
    setText(p.body);
    requestAnimationFrame(() => {
      const el = ta.current;
      if (el) {
        el.focus();
        el.setSelectionRange(p.body.length, p.body.length);
      }
    });
  };

  const canSend = !streaming && !disabled && busy === 0 && (text.trim() !== "" || files.length > 0);

  const send = () => {
    if (!canSend) return;
    onSend(text.trim(), files);
    setText("");
    setFiles([]);
    setErr("");
  };

  return (
    <div className={"composer-wrap" + (compact ? " compact" : "")}>
      {err && <div className="composer-err" onClick={() => setErr("")}>{err}</div>}
      <div className="composer">
        {matches.length > 0 && (
          <div className="prompt-menu">
            {matches.map((p, i) => (
              <button key={p.id} className={i === sel ? "active" : ""} onMouseEnter={() => setSel(i)} onClick={() => pick(p)}>
                <span className="mono">/{p.name}</span> <span className="muted">{p.title}</span>
              </button>
            ))}
          </div>
        )}
        {(files.length > 0 || busy > 0) && (
          <div className="composer-files">
            {files.map((f, i) => (
              <span key={i} className={"chip" + (f.kind === "image" ? " img" : "")}>
                {f.kind === "image" ? <img src={f.content} alt="" /> : <FileIcon />} {f.name} <em>{formatBytes(f.size)}</em>
                <button aria-label={tx("Remove")} onClick={() => setFiles(files.filter((_, j) => j !== i))}>×</button>
              </span>
            ))}
            {busy > 0 && <span className="chip muted">{tx("Reading file…")}</span>}
          </div>
        )}
        <textarea
          ref={ta}
          rows={1}
          value={text}
          placeholder={placeholder}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (matches.length) {
              if (e.key === "ArrowDown") { e.preventDefault(); setSel((sel + 1) % matches.length); return; }
              if (e.key === "ArrowUp") { e.preventDefault(); setSel((sel - 1 + matches.length) % matches.length); return; }
              if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); pick(matches[sel]); return; }
              if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); setMenuClosed(true); return; }
            }
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              send();
            }
          }}
          onPaste={(e) => {
            const pasted = Array.from(e.clipboardData.files);
            if (pasted.length) {
              e.preventDefault();
              void addFiles(pasted);
            }
          }}
        />
        <div className="composer-bar">
          <button className="icon-btn" title={tx("Attach files or images")} onClick={() => input.current?.click()}>
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />
            </svg>
          </button>
          <input
            ref={input}
            type="file"
            multiple
            hidden
            onChange={(e) => {
              void addFiles(Array.from(e.target.files ?? []));
              e.target.value = "";
            }}
          />
          {toolbar}
          <button
            className={"icon-btn mic" + (mic === "recording" ? " on" : "")}
            title={mic === "recording" ? tx("Stop and transcribe") : voiceReady ? tx("Speak (whisper.cpp on this Mac)") : tx("Set up voice input")}
            onClick={() => void toggleMic()}
            style={mic === "recording" ? { boxShadow: `0 0 0 ${native ? 4 : 2 + level * 6}px rgba(201,100,66,0.25)` } : undefined}
          >
            {mic === "working" ? (
              <span className="spinner" />
            ) : (
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <rect x="9" y="3" width="6" height="11" rx="3" />
                <path d="M5 11a7 7 0 0 0 14 0M12 18v3" />
              </svg>
            )}
          </button>
          <span className="hint">{compact ? "" : prompts.length ? tx("Type / for saved prompts") : tx("Enter to send, Shift+Enter for a new line")}</span>
          {meter}
          {streaming ? (
            <button className="send stop" title={tx("Stop (Esc)")} onClick={onStop}>
              <svg width="14" height="14" viewBox="0 0 24 24"><rect x="5" y="5" width="14" height="14" rx="2" fill="currentColor" /></svg>
            </button>
          ) : (
            <button className="send" title={tx("Send")} disabled={!canSend} onClick={send}>
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round">
                <path d="M12 19V5M5 12l7-7 7 7" />
              </svg>
            </button>
          )}
        </div>
      </div>
    </div>
  );
});

export default Composer;
