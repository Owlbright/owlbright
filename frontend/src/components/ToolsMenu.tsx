import { useEffect, useRef, useState } from "react";
import type { MCPServer, MCPServerStatus } from "../types";
import { WrenchIcon } from "./ToolCard";

import { tx } from "../i18n";
interface Props {
  enabled: boolean;
  servers: MCPServer[];
  statuses: MCPServerStatus[];
  onToggle: (on: boolean) => void;
  onManage: () => void;
}

export default function ToolsMenu({ enabled, servers, statuses, onToggle, onManage }: Props) {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const close = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    return () => document.removeEventListener("mousedown", close);
  }, []);

  const byId = new Map(statuses.map((s) => [s.id, s]));
  const count = statuses.reduce((n, s) => n + (s.state === "connected" ? (s.tools ?? []).filter((t) => !t.disabled).length : 0), 0);
  const failing = servers.some((s) => s.enabled && byId.get(s.id)?.state === "error");

  return (
    <div className="tools-menu" ref={box}>
      <button
        className={"tools-btn" + (enabled && count > 0 ? " on" : "")}
        title={enabled ? tx("{count} tools available", { count }) : tx("Tools are off")}
        onClick={() => setOpen(!open)}
      >
        <WrenchIcon size={15} />
        {enabled && count > 0 && <span>{count}</span>}
        {failing && <span className="dot err" />}
      </button>
      {open && (
        <div className="popover up">
          <label className="switch-row">
            <span>{tx("Use tools")}</span>
            <input type="checkbox" checked={enabled} onChange={(e) => onToggle(e.target.checked)} />
          </label>
          {servers.length === 0 && <p className="muted small">{tx("No MCP servers yet. Add one to let the model use other apps and tools.")}</p>}
          {servers.map((s) => {
            const st = byId.get(s.id);
            const state = s.enabled ? st?.state ?? "connecting" : "off";
            const n = (st?.tools ?? []).filter((t) => !t.disabled).length;
            return (
              <div key={s.id} className="tools-row">
                <span className={`dot ${state}`} />
                <span className="grow">{s.name}</span>
                <span className="muted small">
                  {state === "connected" ? tx("{n} tools", { n }) : state === "error" ? tx("Error") : state === "off" ? tx("Off") : tx("Connecting…")}
                </span>
              </div>
            );
          })}
          <button className="secondary full" onClick={() => { setOpen(false); onManage(); }}>{tx("Manage tools…")}</button>
        </div>
      )}
    </div>
  );
}
