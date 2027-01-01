import { useEffect, useRef, useState } from "react";
import type { ConversationSummary, Project } from "../types";

import { tx } from "../i18n";
interface Props {
  items: ConversationSummary[];
  activeId: string | null;
  query: string;
  onQuery: (q: string) => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onRename: (id: string, title: string) => void;
  onDelete: (id: string) => void;
  onMove: (id: string, projectId: string) => void;
  onSettings: () => void;
  onPilot: () => void;
  onModels: () => void;
  onTests?: () => void;
  onCoding?: () => void;
  collapsed: boolean;
  onToggle: () => void;
  projects: Project[];
  activeProject: string | null;
  onProject: (id: string | null) => void;
  onNewProject: () => void;
  searchRef?: React.RefObject<HTMLInputElement | null>;
}

function group(items: ConversationSummary[]) {
  const now = new Date();
  const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const day = 86_400_000;
  const groups: [string, ConversationSummary[]][] = [
    [tx("Today"), []],
    [tx("Yesterday"), []],
    [tx("Previous 7 days"), []],
    [tx("Previous 30 days"), []],
    [tx("Older"), []],
  ];
  for (const it of items) {
    const t = it.updatedAt;
    const idx = t >= startToday ? 0 : t >= startToday - day ? 1 : t >= startToday - 7 * day ? 2 : t >= startToday - 30 * day ? 3 : 4;
    groups[idx][1].push(it);
  }
  return groups.filter(([, v]) => v.length);
}

function MoveMenu({ projects, current, onPick, onClose }: { projects: Project[]; current?: string; onPick: (id: string) => void; onClose: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) onClose();
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, [onClose]);
  return (
    <div className="popover move-menu" ref={box} onClick={(e) => e.stopPropagation()}>
      <div className="picker-head">{tx("Move to project")}</div>
      {current && <button className="picker-item" onClick={() => onPick("")}>{tx("No project")}</button>}
      {projects.filter((p) => p.id !== current).map((p) => (
        <button key={p.id} className="picker-item" onClick={() => onPick(p.id)}>{p.name}</button>
      ))}
      {projects.length === 0 && <div className="picker-note">{tx("No projects yet")}</div>}
    </div>
  );
}

export default function Sidebar(p: Props) {
  const [editing, setEditing] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [confirmDel, setConfirmDel] = useState<string | null>(null);
  const [moving, setMoving] = useState<string | null>(null);
  const [showProjects, setShowProjects] = useState(true);

  if (p.collapsed) {
    return (
      <aside className="sidebar collapsed">
        <div className="sidebar-top drag">
          <button className="icon-btn no-drag" title={tx("Show sidebar (⌘B)")} onClick={p.onToggle}><SidebarIcon /></button>
          <button className="icon-btn no-drag" title={tx("New chat (⌘N)")} onClick={p.onNew}><PlusIcon /></button>
          <button className="icon-btn no-drag" title={tx("Pilot (⌥Space)")} onClick={p.onPilot}><PilotIcon /></button>
          <button className="icon-btn no-drag" title={tx("Models")} onClick={p.onModels}><ModelsIcon /></button>
        </div>
      </aside>
    );
  }

  const commit = (id: string) => {
    if (draft.trim()) p.onRename(id, draft.trim());
    setEditing(null);
  };
  const projName = new Map(p.projects.map((x) => [x.id, x.name]));

  return (
    <aside className="sidebar">
      <div className="sidebar-top drag">
        <button className="icon-btn no-drag" title={tx("Hide sidebar (⌘B)")} onClick={p.onToggle}><SidebarIcon /></button>
      </div>
      <button className="new-chat" onClick={p.onNew} title={tx("New chat (⌘N)")}>
        <PlusIcon />{" "}{tx("New chat")}{p.activeProject ? tx(" in {v0}", { v0: projName.get(p.activeProject) ?? tx("project") }) : ""}
      </button>
      <div className="side-nav" role="navigation" aria-label={tx("Features")}>
        <button className="side-nav-item" onClick={p.onPilot} title={tx("Let your model use apps on this Mac")}>
          <PilotIcon />{" "}{tx("Pilot")}{" "}<kbd>⌥Space</kbd>
        </button>
        <button className="side-nav-item" onClick={p.onModels} title={tx("Installed models, downloads, disk space")}>
          <ModelsIcon />{" "}{tx("Models")}</button>
        {p.onCoding && (
          <button className="side-nav-item" onClick={p.onCoding} title={tx("Run Claude Code or Codex in a project and answer it from here or your phone")}>
            <CodingIcon />{" "}{tx("Coding")}</button>
        )}
        {p.onTests && (
          <button className="side-nav-item" onClick={p.onTests} title={tx("Compare models on your own prompts")}>
            <TestsIcon />{" "}{tx("Model tests")}</button>
        )}
      </div>
      <input ref={p.searchRef} className="search" placeholder={tx("Search chats")} value={p.query} onChange={(e) => p.onQuery(e.target.value)} />

      <div className="proj-section">
        <div className="group-label row">
          <button className="link-plain" onClick={() => setShowProjects(!showProjects)}>{showProjects ? "▾" : "▸"}{" "}{tx("Projects")}</button>
          <span className="grow" />
          <button className="link-plain" title={tx("New project")} onClick={p.onNewProject}>+</button>
        </div>
        {showProjects && (
          <>
            <div className={"conv" + (p.activeProject === null ? " active" : "")} onClick={() => p.onProject(null)}>
              <span className="conv-title">{tx("All chats")}</span>
            </div>
            {p.projects.map((x) => (
              <div key={x.id} className={"conv" + (p.activeProject === x.id ? " active" : "")} onClick={() => p.onProject(x.id)}>
                <FolderIcon /> <span className="conv-title">{x.name}</span>
              </div>
            ))}
          </>
        )}
      </div>

      <nav className="conv-list">
        {p.items.length === 0 && <div className="empty-list">{p.query ? tx("No matches") : tx("No chats yet")}</div>}
        {group(p.items).map(([label, list]) => (
          <div key={label}>
            <div className="group-label">{label}</div>
            {list.map((c) => (
              <div key={c.id} className={"conv" + (c.id === p.activeId ? " active" : "")} onClick={() => editing !== c.id && p.onSelect(c.id)}>
                {editing === c.id ? (
                  <input
                    autoFocus
                    className="rename"
                    value={draft}
                    onChange={(e) => setDraft(e.target.value)}
                    onBlur={() => commit(c.id)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") commit(c.id);
                      if (e.key === "Escape") setEditing(null);
                    }}
                  />
                ) : (
                  <>
                    <div className="conv-text">
                      <div className="conv-title">{c.title || tx("Untitled")}</div>
                      {c.snippet && <div className="conv-snippet">{c.snippet}</div>}
                      {!p.activeProject && c.projectId && projName.get(c.projectId) && <div className="conv-snippet">{projName.get(c.projectId)}</div>}
                    </div>
                    {confirmDel === c.id ? (
                      <span className="conv-actions show">
                        <button className="danger" onClick={(e) => { e.stopPropagation(); setConfirmDel(null); p.onDelete(c.id); }}>{tx("Delete")}</button>
                        <button onClick={(e) => { e.stopPropagation(); setConfirmDel(null); }}>{tx("Cancel")}</button>
                      </span>
                    ) : (
                      <span className={"conv-actions" + (moving === c.id ? " show" : "")}>
                        <button title={tx("Rename")} onClick={(e) => { e.stopPropagation(); setDraft(c.title); setEditing(c.id); }}>✎</button>
                        <button title={tx("Move to project")} onClick={(e) => { e.stopPropagation(); setMoving(moving === c.id ? null : c.id); }}>⇥</button>
                        <button title={tx("Delete")} onClick={(e) => { e.stopPropagation(); setConfirmDel(c.id); }}>🗑</button>
                      </span>
                    )}
                    {moving === c.id && (
                      <MoveMenu projects={p.projects} current={c.projectId} onClose={() => setMoving(null)} onPick={(pid) => { setMoving(null); p.onMove(c.id, pid); }} />
                    )}
                  </>
                )}
              </div>
            ))}
          </div>
        ))}
      </nav>
      <div className="side-foot">
        <div className="side-logo" aria-hidden="true">O</div>
        <div className="side-foot-text">
          <span className="side-foot-name">{tx("Owlbright")}</span>
          <span className="side-foot-sub">{tx("Runs on this Mac")}</span>
        </div>
        <button className="icon-btn" onClick={p.onSettings} title={tx("Settings (⌘,)")} aria-label={tx("Settings")}>
          <GearIcon />
        </button>
      </div>
    </aside>
  );
}

export const PlusIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M12 5v14M5 12h14" /></svg>
);
export const FolderIcon = () => (
  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ flexShrink: 0, opacity: 0.7 }}>
    <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
  </svg>
);
export const SidebarIcon = () => (
  <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <rect x="3" y="4" width="18" height="16" rx="2" /><path d="M9 4v16" />
  </svg>
);
export const GearIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <circle cx="12" cy="12" r="3" />
    <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
  </svg>
);
export const PilotIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M4 4l7 17 2.5-7.5L21 11z" /></svg>
);
export const ModelsIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M21 16V8l-9-5-9 5v8l9 5 9-5z" /><path d="M3.3 7 12 12l8.7-5M12 22V12" /></svg>
);
export const TestsIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M9 3h6M10 3v6L4.5 19a1.5 1.5 0 0 0 1.3 2h12.4a1.5 1.5 0 0 0 1.3-2L14 9V3" /><path d="M7 15h10" /></svg>
);
export const ImageIcon = () => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2" /><circle cx="9" cy="9" r="2" /><path d="m21 15-5-5L5 21" /></svg>
);

function CodingIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <polyline points="8 6 2 12 8 18" />
      <polyline points="16 6 22 12 16 18" />
    </svg>
  );
}
