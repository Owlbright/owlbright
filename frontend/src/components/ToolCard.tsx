import { useState } from "react";
import type { ToolCall } from "../types";
import { api } from "../api";

import { tx } from "../i18n";
const MEDIA_LABEL: Record<string, string> = {
  create_image: tx("Create image"),
  edit_image: tx("Edit image"),
  create_video: tx("Create video"),
};

const STATUS: Record<string, string> = {
  pending: tx("Preparing"),
  awaiting_approval: tx("Needs your approval"),
  running: tx("Running…"),
  done: tx("Done"),
  error: tx("Error"),
  denied: tx("Declined"),
  cancelled: tx("Cancelled"),
};

function pretty(json: string) {
  try {
    return JSON.stringify(JSON.parse(json), null, 2);
  } catch {
    return json;
  }
}

interface Props {
  call: ToolCall;
  onDecision?: (decision: "allow" | "always" | "deny") => void;
}

export default function ToolCard({ call, onDecision }: Props) {
  const waiting = call.status === "awaiting_approval";
  const [open, setOpen] = useState(false);
  const expanded = open || waiting;
  const label = call.tool ? `${call.server} · ${MEDIA_LABEL[call.tool] ?? call.tool}` : call.name;
  const media = call.media ?? [];
  return (
    <div className={`tool-card ${call.status}`}>
      <button className="tool-head" onClick={() => setOpen(!open)}>
        <WrenchIcon />
        <span className="tool-name">{label}</span>
        <span className={`tool-status ${call.status}`}>{STATUS[call.status] ?? call.status}</span>
        <span className="tool-chevron">{expanded ? "▾" : "▸"}</span>
      </button>
      {call.status === "running" && call.progress && <div className="tool-progress"><span className="spinner" /> {call.progress}</div>}
      {media.length > 0 && (
        <div className="tool-media">
          {media.map((m) => (
            <figure key={m.name}>
              {m.kind === "video" ? (
                <video src={`/media/${encodeURIComponent(m.name)}`} controls playsInline preload="metadata" />
              ) : (
                <a href={`/media/${encodeURIComponent(m.name)}`} target="_blank" rel="noreferrer">
                  <img src={`/media/${encodeURIComponent(m.name)}`} alt={m.name} loading="lazy" />
                </a>
              )}
              <figcaption>
                <span className="mono">{m.name}</span>
                <button className="link small" onClick={() => api.revealMedia(m.name).catch(() => {})}>{tx("Show in Finder")}</button>
              </figcaption>
            </figure>
          ))}
        </div>
      )}
      {expanded && (
        <div className="tool-body">
          <div className="tool-label">{tx("Input")}</div>
          <pre className="tool-pre">{pretty(call.arguments)}</pre>
          {call.result !== undefined && call.result !== "" && (
            <>
              <div className="tool-label">{call.isError ? tx("Error") : tx("Result")}</div>
              <pre className={"tool-pre" + (call.isError ? " err" : "")}>{call.result}</pre>
            </>
          )}
        </div>
      )}
      {waiting && onDecision && (
        <div className="tool-approve">
          <span>{call.server ? tx("Allow {server} to run {tool}?", { server: call.server, tool: call.tool ?? call.name }) : tx("Allow this tool to run {tool}?", { tool: call.tool ?? call.name })}</span>
          <div className="row gap0">
            <button className="secondary" onClick={() => onDecision("deny")}>{tx("Deny")}</button>
            <button className="secondary" onClick={() => onDecision("always")}>{tx("Always allow")}</button>
            <button className="primary" onClick={() => onDecision("allow")}>{tx("Allow once")}</button>
          </div>
        </div>
      )}
    </div>
  );
}

export function WrenchIcon({ size = 14 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
    </svg>
  );
}
