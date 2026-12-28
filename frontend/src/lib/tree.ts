// Conversations are trees: each message points at the one before it
// (parentId). Editing a message or retrying a reply adds a sibling. The
// conversation's leafId picks which branch is on screen.
import type { Conversation, Message } from "../types";

// normalize upgrades chats saved before branching existed (a flat list).
export function normalize(c: Conversation): Conversation {
  const msgs = c.messages ?? [];
  const hasTree = msgs.some((m) => m.parentId);
  const messages = hasTree ? msgs : msgs.map((m, i) => ({ ...m, parentId: i > 0 ? msgs[i - 1].id : undefined }));
  let leafId = c.leafId;
  if (!leafId || !messages.some((m) => m.id === leafId)) leafId = messages[messages.length - 1]?.id;
  return { ...c, messages, leafId };
}

export function byId(c: Conversation): Map<string, Message> {
  return new Map(c.messages.map((m) => [m.id, m]));
}

// path returns the messages on screen, oldest first.
export function path(c: Conversation, leafId = c.leafId): Message[] {
  const map = byId(c);
  const out: Message[] = [];
  const seen = new Set<string>();
  let cur = leafId ? map.get(leafId) : undefined;
  while (cur && !seen.has(cur.id)) {
    seen.add(cur.id);
    out.push(cur);
    cur = cur.parentId ? map.get(cur.parentId) : undefined;
  }
  return out.reverse();
}

export function children(c: Conversation, parentId: string | undefined): Message[] {
  return c.messages.filter((m) => (m.parentId ?? "") === (parentId ?? "")).sort((a, b) => a.createdAt - b.createdAt);
}

// options lists the alternatives at a message's position. Replies from one
// "compare" send count as a single option.
export function options(c: Conversation, m: Message): Message[] {
  const sibs = children(c, m.parentId);
  const out: Message[] = [];
  const groups = new Set<string>();
  for (const s of sibs) {
    if (s.compareGroup) {
      if (groups.has(s.compareGroup)) continue;
      groups.add(s.compareGroup);
      out.push(s.compareGroup === m.compareGroup ? m : s);
    } else out.push(s);
  }
  return out;
}

// deepestLeaf follows the newest child down from a message.
export function deepestLeaf(c: Conversation, id: string): string {
  let cur = id;
  const seen = new Set<string>();
  for (;;) {
    if (seen.has(cur)) return cur;
    seen.add(cur);
    const kids = children(c, cur);
    if (!kids.length) return cur;
    cur = kids[kids.length - 1].id;
  }
}

export function compareSiblings(c: Conversation, m: Message): Message[] {
  if (!m.compareGroup) return [m];
  return children(c, m.parentId).filter((s) => s.compareGroup === m.compareGroup);
}
