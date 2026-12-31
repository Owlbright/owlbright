import { useEffect, useMemo, useRef, useState } from "react";
import type { ConversationSummary } from "../types";
import { api } from "../api";

import { tx } from "../i18n";
export interface Command {
  id: string;
  label: string;
  hint?: string; // shortcut
  group: string;
  run: () => void;
}

interface Props {
  commands: Command[];
  onOpenChat: (id: string) => void;
  onClose: () => void;
}

function score(text: string, q: string): number {
  const t = text.toLowerCase();
  if (!q) return 1;
  if (t.startsWith(q)) return 3;
  if (t.includes(q)) return 2;
  // all letters in order
  let i = 0;
  for (const ch of t) if (ch === q[i]) i++;
  return i === q.length ? 1 : 0;
}

export default function CommandPalette({ commands, onOpenChat, onClose }: Props) {
  const [q, setQ] = useState("");
  const [chats, setChats] = useState<ConversationSummary[]>([]);
  const [sel, setSel] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const t = setTimeout(() => {
      api.listConversations(q).then((l) => setChats(l.slice(0, q ? 8 : 5))).catch(() => {});
    }, 120);
    return () => clearTimeout(t);
  }, [q]);

  type Item = { key: string; label: string; hint?: string; group: string; run: () => void; snippet?: string };
  const items = useMemo((): Item[] => {
    const ql = q.trim().toLowerCase();
    const cmds = commands
      .map((c) => ({ c, s: score(c.label, ql) }))
      .filter((x) => x.s > 0)
      .sort((a, b) => b.s - a.s)
      .map((x) => ({ key: x.c.id, label: x.c.label, hint: x.c.hint, group: x.c.group, run: x.c.run }));
    const chatItems = chats.map((c) => ({ key: "chat-" + c.id, label: c.title || tx("Untitled"), hint: c.snippet ? "" : undefined, group: "Chats", run: () => onOpenChat(c.id), snippet: c.snippet }));
    return ql ? [...cmds.slice(0, 8), ...chatItems] : [...chatItems, ...cmds];
  }, [q, commands, chats, onOpenChat]);

  useEffect(() => setSel(0), [q]);
  useEffect(() => {
    listRef.current?.querySelector(".pal-item.active")?.scrollIntoView({ block: "nearest" });
  }, [sel]);

  const run = (i: number) => {
    const it = items[i];
    if (!it) return;
    onClose();
    it.run();
  };

  let lastGroup = "";
  return (
    <div className="modal-backdrop top" onMouseDown={onClose}>
      <div className="palette" onMouseDown={(e) => e.stopPropagation()}>
        <input
          autoFocus
          placeholder={tx("Search chats and commands…")}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") { e.preventDefault(); setSel(Math.min(sel + 1, items.length - 1)); }
            else if (e.key === "ArrowUp") { e.preventDefault(); setSel(Math.max(sel - 1, 0)); }
            else if (e.key === "Enter") { e.preventDefault(); run(sel); }
            else if (e.key === "Escape") { e.preventDefault(); onClose(); }
          }}
        />
        <div className="pal-list" ref={listRef}>
          {items.length === 0 && <div className="muted small pad">{tx("No matches")}</div>}
          {items.map((it, i) => {
            const header = it.group !== lastGroup ? <div className="pal-group" key={"g" + it.group + i}>{it.group}</div> : null;
            lastGroup = it.group;
            return (
              <div key={it.key}>
                {header}
                <button className={"pal-item" + (i === sel ? " active" : "")} onMouseEnter={() => setSel(i)} onClick={() => run(i)}>
                  <span className="grow">
                    {it.label}
                    {it.snippet && <span className="muted small"> {it.snippet}</span>}
                  </span>
                  {it.hint && <kbd>{it.hint}</kbd>}
                </button>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
