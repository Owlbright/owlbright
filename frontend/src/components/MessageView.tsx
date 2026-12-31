import { useEffect, useRef, useState } from "react";
import type { Message, Segment } from "../types";
import Markdown from "./Markdown";
import ToolCard from "./ToolCard";
import { splitThink } from "../lib/think";
import { formatBytes } from "../lib/files";
import { fmtTokens } from "../lib/tokens";

import { tx } from "../i18n";
export interface BranchNav {
  index: number;
  total: number;
  go: (delta: number) => void;
}

interface Props {
  msg: Message;
  streaming: boolean;
  isLast: boolean;
  statusLine?: string;
  branch?: BranchNav | null;
  compact?: boolean; // inside a compare column
  onRegenerate?: () => void;
  onEdit?: (text: string) => void;
  onToolDecision?: (callId: string, decision: "allow" | "always" | "deny") => void;
  speaking?: boolean;
  onSpeak?: () => void;
  onOpenSource?: (path: string) => void;
}

function SegmentView({ seg, live, onToolDecision }: { seg: Segment; live: boolean; onToolDecision?: Props["onToolDecision"] }) {
  const { thinking, answer, open } = splitThink(seg.content, seg.reasoning);
  const thinkingNow = live && (open || (!!thinking && !answer && !seg.toolCalls?.length));
  return (
    <>
      {thinking && (
        <details className="thinking" open={thinkingNow || undefined}>
          <summary>{thinkingNow ? <span className="pulse">{tx("Thinking…")}</span> : tx("Thought process")}</summary>
          <div className="thinking-body">{thinking}</div>
        </details>
      )}
      {answer && <Markdown text={answer} />}
      {seg.toolCalls?.map((c) => (
        <ToolCard key={c.id} call={c} onDecision={live && onToolDecision ? (d) => onToolDecision(c.id, d) : undefined} />
      ))}
    </>
  );
}

export function answerOf(msg: Message): string {
  return msg.segments?.length
    ? msg.segments.map((s) => splitThink(s.content).answer.trim()).filter(Boolean).join("\n\n")
    : splitThink(msg.content).answer;
}

export function BranchSwitch({ b }: { b: BranchNav }) {
  return (
    <span className="branch">
      <button disabled={b.index === 0} onClick={() => b.go(-1)} title={tx("Previous version")}>‹</button>
      {b.index + 1}/{b.total}
      <button disabled={b.index === b.total - 1} onClick={() => b.go(1)} title={tx("Next version")}>›</button>
    </span>
  );
}

export default function MessageView({ msg, streaming, isLast, statusLine, branch, compact, onRegenerate, onEdit, onToolDecision, speaking, onSpeak, onOpenSource }: Props) {
  const [copied, setCopied] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(msg.content);
  const ta = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (editing && ta.current) {
      ta.current.focus();
      ta.current.style.height = "auto";
      ta.current.style.height = Math.min(ta.current.scrollHeight, 320) + "px";
    }
  }, [editing, draft]);

  const copy = async () => {
    await navigator.clipboard.writeText(msg.role === "user" ? msg.content : answerOf(msg));
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };

  if (msg.role === "user") {
    const images = (msg.attachments ?? []).filter((a) => a.kind === "image");
    const files = (msg.attachments ?? []).filter((a) => a.kind !== "image");
    return (
      <div className="msg user">
        {images.length > 0 && (
          <div className="msg-images">
            {images.map((a, i) => (
              <img key={i} src={a.content} alt={a.name} title={a.name} />
            ))}
          </div>
        )}
        {files.length > 0 && (
          <div className="msg-files">
            {files.map((a, i) => (
              <span key={i} className="chip" title={a.name}>
                <FileIcon /> {a.name} <em>{formatBytes(a.size)}</em>
              </span>
            ))}
          </div>
        )}
        {editing ? (
          <div className="edit-box">
            <textarea
              ref={ta}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  if (draft.trim()) {
                    setEditing(false);
                    onEdit?.(draft.trim());
                  }
                }
                if (e.key === "Escape") setEditing(false);
              }}
            />
            <div className="row gap0 end">
              <button className="secondary" onClick={() => setEditing(false)}>{tx("Cancel")}</button>
              <button className="primary" disabled={!draft.trim()} onClick={() => { setEditing(false); onEdit?.(draft.trim()); }}>{tx("Send")}</button>
            </div>
          </div>
        ) : (
          msg.content && <div className="bubble">{msg.content}</div>
        )}
        {!editing && (
          <div className="msg-actions user-actions">
            {branch && branch.total > 1 && <BranchSwitch b={branch} />}
            {onEdit && <button onClick={() => { setDraft(msg.content); setEditing(true); }}>{tx("Edit")}</button>}
            <button onClick={copy}>{copied ? tx("Copied") : tx("Copy")}</button>
          </div>
        )}
      </div>
    );
  }

  const segments: Segment[] = msg.segments?.length ? msg.segments : [{ content: msg.content, reasoning: msg.reasoning }];
  const last = segments[segments.length - 1];
  const empty = !last.content && !last.reasoning && !last.toolCalls?.length;
  const hasText = segments.some((s) => splitThink(s.content).answer.trim());
  const st = msg.stats;
  return (
    <div className={"msg assistant" + (compact ? " compact" : "")}>
      {segments.map((s, i) => (
        <SegmentView key={i} seg={s} live={streaming && i === segments.length - 1} onToolDecision={onToolDecision} />
      ))}
      {streaming && empty && (statusLine ? <div className="status-line pulse">{statusLine}</div> : <div className="typing"><i /><i /><i /></div>)}
      {msg.error && <div className="msg-error">{msg.error}</div>}
      {msg.sources && msg.sources.length > 0 && (
        <div className="sources">
          <span className="sources-label">{tx("From your folders:")}</span>
          {msg.sources.map((src, i) => (
            <button key={i} className="chip source" title={tx("{path}, lines {startLine}-{endLine}", { path: src.path, startLine: src.startLine, endLine: src.endLine })} onClick={() => onOpenSource?.(src.path)}>
              <FileIcon /> {src.name}
              <em>
                {src.startLine}-{src.endLine}
              </em>
            </button>
          ))}
        </div>
      )}
      {!streaming && st?.trimmed ? <div className="trim-note">{tx("Earlier messages were left out of this reply to fit the context window.")}</div> : null}
      {!streaming && (hasText || msg.error) && (
        <div className="msg-actions">
          {branch && branch.total > 1 && <BranchSwitch b={branch} />}
          {hasText && <button onClick={copy}>{copied ? tx("Copied") : tx("Copy")}</button>}
          {onRegenerate && (isLast || compact) && <button onClick={onRegenerate}>{tx("Retry")}</button>}
          {hasText && onSpeak && <button onClick={onSpeak}>{speaking ? tx("Stop reading") : tx("Read aloud")}</button>}
          {msg.model && <span className="msg-model">{msg.model}</span>}
          {st && st.completionTokens > 0 && (
            <span className="msg-stats" title={tx("{completionTokens} tokens generated{v1}{v2}", { completionTokens: st.completionTokens, v1: st.promptTokens ? tx(", {n} in the prompt", { n: st.promptTokens }) : "", v2: st.estimated ? tx(" (estimated)") : "" })}>
              {st.tokensPerSec > 0 && tx("{v0} tok/s · ", { v0: st.tokensPerSec.toFixed(1) })}{tx("{v1}s to first token ·", { v1: (st.ttftMs / 1000).toFixed(1) })}{" "}{st.estimated ? "≈" : ""}{tx("{completionTokens} tokens", { completionTokens: fmtTokens(st.completionTokens) })}</span>
          )}
        </div>
      )}
    </div>
  );
}

export function FileIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <path d="M14 2v6h6" />
    </svg>
  );
}
