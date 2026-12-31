import { useEffect, useRef } from "react";
import type { Attachment, Conversation, Prompt } from "../types";
import Composer, { type ComposerHandle } from "./Composer";
import MessageView from "./MessageView";
import { path } from "../lib/tree";

import { tx } from "../i18n";
interface Props {
  conv: Conversation | null;
  streamingIds: Set<string>;
  statusLines: Record<string, string>;
  initialText: string;
  prompts: Prompt[];
  modelName: string;
  onSend: (text: string, files: Attachment[]) => void;
  onStop: () => void;
  onOpenInChat: () => void;
  onClose: () => void;
  onToolDecision: (callId: string, decision: "allow" | "always" | "deny") => void;
}

export default function QuickAsk(p: Props) {
  const composer = useRef<ComposerHandle>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const msgs = p.conv ? path(p.conv) : [];
  const streaming = msgs.some((m) => p.streamingIds.has(m.id));

  useEffect(() => {
    if (p.initialText) composer.current?.setText(p.initialText);
    composer.current?.focus();
  }, [p.initialText]);

  useEffect(() => {
    const el = scroller.current;
    if (el) el.scrollTop = el.scrollHeight;
  });

  useEffect(() => {
    const esc = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        if (streaming) p.onStop();
        else p.onClose();
      }
    };
    window.addEventListener("keydown", esc, true);
    return () => window.removeEventListener("keydown", esc, true);
  }, [streaming, p]);

  return (
    <div className="modal-backdrop top" onMouseDown={p.onClose}>
      <div className="quick" onMouseDown={(e) => e.stopPropagation()}>
        <div className="quick-head">
          <b>{tx("Quick ask")}</b>
          <span className="muted small">{p.modelName}</span>
          <span className="grow" />
          {msgs.length > 0 && <button className="link" onClick={p.onOpenInChat}>{tx("Open in chat")}</button>}
          <button className="icon-btn" onClick={p.onClose} title={tx("Close (Esc)")}>×</button>
        </div>
        {msgs.length > 0 && (
          <div className="quick-thread" ref={scroller}>
            {msgs.map((m, i) => (
              <MessageView key={m.id} msg={m} streaming={p.streamingIds.has(m.id)} statusLine={p.statusLines[m.id]} isLast={i === msgs.length - 1} onToolDecision={p.onToolDecision} />
            ))}
          </div>
        )}
        <Composer ref={composer} compact streaming={streaming} placeholder={tx("Ask anything…")} onSend={p.onSend} onStop={p.onStop} prompts={p.prompts} />
      </div>
    </div>
  );
}
