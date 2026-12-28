import type { Message, Project } from "../types";

// About 3.5 characters per token for English text. Good enough for a meter;
// the server's own counts replace it when the server reports them.
export const textTokens = (s: string) => Math.ceil((s?.length ?? 0) / 3.5);

export function messageTokens(m: Message): number {
  let n = 6;
  if (m.segments?.length) {
    for (const s of m.segments) {
      n += textTokens(s.content);
      for (const t of s.toolCalls ?? []) n += 10 + textTokens(t.name + t.arguments + (t.result ?? ""));
    }
  } else n += textTokens(m.content);
  for (const a of m.attachments ?? []) n += a.kind === "image" ? 1000 : textTokens(a.content);
  return n;
}

export function contextUsed(pathMsgs: Message[], system: string, project: Project | null): { used: number; exact: boolean } {
  const last = pathMsgs[pathMsgs.length - 1];
  if (last?.role === "assistant" && last.stats?.promptTokens && !last.stats.estimated) {
    return { used: last.stats.promptTokens + last.stats.completionTokens, exact: true };
  }
  let used = textTokens(system);
  if (project) {
    used += textTokens(project.instructions);
    for (const f of project.files) used += f.kind === "image" ? 0 : textTokens(f.content);
  }
  for (const m of pathMsgs) used += messageTokens(m);
  return { used, exact: false };
}

export function fmtTokens(n: number): string {
  if (n >= 10000) return `${Math.floor(n / 1000)}k`;
  if (n >= 1000) return `${(Math.floor(n / 100) / 10).toFixed(1)}k`;
  return String(n);
}
