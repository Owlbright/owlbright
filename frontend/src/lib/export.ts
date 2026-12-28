import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import type { Conversation, Message } from "../types";
import { path } from "./tree";
import { splitThink } from "./think";

function answerText(m: Message): string {
  const parts = m.segments?.length ? m.segments.map((s) => s.content) : [m.content];
  return parts.map((p) => splitThink(p).answer.trim()).filter(Boolean).join("\n\n");
}

function toolLines(m: Message): string[] {
  const out: string[] = [];
  for (const s of m.segments ?? []) for (const t of s.toolCalls ?? []) out.push(`${t.server ?? ""}${t.server ? " · " : ""}${t.tool ?? t.name} (${t.status})`);
  return out;
}

export function safeFileName(title: string): string {
  return (title || "chat").replace(/[^\p{L}\p{N} ._-]+/gu, "").trim().slice(0, 80) || "chat";
}

export function toMarkdown(c: Conversation): string {
  const lines = [`# ${c.title || "Chat"}`, "", `_Exported from Owlbright on ${new Date().toLocaleString()}_`, ""];
  for (const m of path(c)) {
    if (m.role === "user") {
      lines.push("## You", "");
      for (const a of m.attachments ?? []) lines.push(`> Attached: ${a.name}`);
      if (m.attachments?.length) lines.push("");
      lines.push(m.content, "");
    } else {
      lines.push(`## ${m.model ?? "Assistant"}`, "");
      const tools = toolLines(m);
      if (tools.length) lines.push(...tools.map((t) => `> Tool: ${t}`), "");
      lines.push(answerText(m) || (m.error ? `_Error: ${m.error}_` : ""), "");
    }
  }
  return lines.join("\n");
}

const CSS = `body{font-family:-apple-system,BlinkMacSystemFont,"Helvetica Neue",Arial,sans-serif;max-width:760px;margin:40px auto;padding:0 24px;color:#1f1e1c;line-height:1.6}
h1{font-size:24px}h2.role{font-size:13px;text-transform:uppercase;letter-spacing:.04em;color:#6f6b64;margin:28px 0 6px}
.user{background:#f2f0ec;border-radius:12px;padding:10px 16px;white-space:pre-wrap}
pre{background:#f6f5f2;border:1px solid #e3e0da;border-radius:8px;padding:10px 12px;overflow-x:auto;font-size:13px}
code{font-family:"SF Mono",Menlo,monospace;font-size:.9em}table{border-collapse:collapse}th,td{border:1px solid #e3e0da;padding:5px 10px}
.meta{color:#6f6b64;font-size:12px}.tool{color:#6f6b64;font-size:13px}@media print{body{margin:0}}`;

function esc(s: string) {
  return s.replace(/[&<>"]/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[ch]!);
}

export function toHTML(c: Conversation): string {
  const body: string[] = [`<h1>${esc(c.title || "Chat")}</h1><p class="meta">Exported from Owlbright on ${esc(new Date().toLocaleString())}</p>`];
  for (const m of path(c)) {
    if (m.role === "user") {
      body.push(`<h2 class="role">You</h2>`);
      for (const a of m.attachments ?? []) body.push(`<p class="meta">Attached: ${esc(a.name)}</p>`);
      body.push(`<div class="user">${esc(m.content)}</div>`);
    } else {
      body.push(`<h2 class="role">${esc(m.model ?? "Assistant")}</h2>`);
      for (const t of toolLines(m)) body.push(`<p class="tool">Tool: ${esc(t)}</p>`);
      body.push(renderToStaticMarkup(createElement(ReactMarkdown, { remarkPlugins: [remarkGfm] }, answerText(m))));
    }
  }
  return `<!doctype html><html><head><meta charset="utf-8"><title>${esc(c.title || "Chat")}</title><style>${CSS}</style></head><body>${body.join("\n")}</body></html>`;
}
