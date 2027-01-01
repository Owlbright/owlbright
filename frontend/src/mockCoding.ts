// Mock coding agents for `npm run dev`.
import type { CodingSession, Settings } from "./types";
import { mockEvents } from "./mock";

const now = Date.now();
const sessions = new Map<string, CodingSession>([
  ["c1", {
    id: "c1", agent: "claude-code", folder: "/Users/me/Projects/shop", title: "Add a dark mode toggle to the settings page", status: "waiting", source: "phone",
    started: now - 600_000, updated: now - 20_000,
    log: [
      { kind: "user", text: "Add a dark mode toggle to the settings page", at: now - 600_000 },
      { kind: "text", text: "I'll look at how the settings page is built first.", at: now - 590_000 },
      { kind: "tool", text: "Read Settings.tsx", at: now - 580_000 },
      { kind: "tool", text: "Edit theme.ts", at: now - 500_000 },
      { kind: "ask", text: "Run a command", detail: "npm test -- settings", at: now - 20_000 },
    ],
    ask: { id: "a1", kind: "command", title: "Run a command", detail: "Run the settings tests\n\nnpm test -- settings", session: true },
  }],
  ["c2", {
    id: "c2", agent: "codex", folder: "/Users/me/Projects/api", title: "Fix the failing date parser test", status: "idle", source: "mac",
    started: now - 3_600_000, updated: now - 3_000_000,
    log: [
      { kind: "user", text: "Fix the failing date parser test", at: now - 3_600_000 },
      { kind: "tool", text: "Run: go test ./parse/...", at: now - 3_500_000 },
      { kind: "tool", text: "Edit date.go", at: now - 3_200_000 },
      { kind: "text", text: "The parser treated 12 AM as noon. Fixed it and the test passes now.", at: now - 3_000_000 },
      { kind: "done", text: "", at: now - 3_000_000 },
    ],
  }],
]);

function touch(id: string) {
  mockEvents.emit("coding:update", id);
}

export async function mockCoding(method: string, args: unknown[], getSettings: () => Settings, setSettings: (s: Settings) => void): Promise<unknown | undefined> {
  const s = getSettings();
  switch (method) {
    case "CodingAgents":
      return ["claude-code", "codex"];
    case "CodingSessions":
      return [...sessions.values()].sort((a, b) => b.started - a.started).map((x) => ({ ...x, log: x.log.slice(-1) }));
    case "CodingSession": {
      const x = sessions.get(args[0] as string);
      if (!x) throw new Error("that session is gone");
      return structuredClone(x);
    }
    case "StartCoding": {
      const [agent, folder, prompt] = args as string[];
      if (!prompt.trim()) throw new Error("say what the agent should do");
      const id = "c" + Math.random().toString(36).slice(2, 7);
      const x: CodingSession = { id, agent, folder, title: prompt.slice(0, 80), status: "working", source: "mac", started: Date.now(), updated: Date.now(), log: [{ kind: "user", text: prompt, at: Date.now() }] };
      sessions.set(id, x);
      setTimeout(() => {
        x.log.push({ kind: "tool", text: "Read README.md", at: Date.now() });
        x.log.push({ kind: "ask", text: "Edit README.md", at: Date.now() });
        x.ask = { id: "a" + id, kind: "edit", title: "Edit README.md", detail: "- # Shop\n+ # Shop\n+\n+ A small online shop.", session: true };
        x.status = "waiting";
        touch(id);
      }, 1200);
      return structuredClone(x);
    }
    case "CodingAnswer":
    case "CodingSend": {
      const x = sessions.get(args[0] as string);
      if (!x) throw new Error("that session is gone");
      const text = (method === "CodingSend" ? args[1] : args[3]) as string;
      if (x.ask) {
        const d = method === "CodingAnswer" ? (args[2] as string) : /^(yes|ok|allow)/i.test(text) ? "allow" : "deny";
        x.log.push({ kind: "answer", text: d === "allow" ? "Allowed" : d === "allow_session" ? "Allowed for this session" : d === "answer" ? "Answered: " + text : "Declined", at: Date.now() });
        x.ask = undefined;
      } else {
        x.log.push({ kind: "user", text, at: Date.now() });
      }
      x.status = "working";
      touch(x.id);
      setTimeout(() => {
        x.log.push({ kind: "text", text: "Done. The tests pass.", at: Date.now() }, { kind: "done", text: "", at: Date.now() });
        x.status = "idle";
        touch(x.id);
      }, 1500);
      return null;
    }
    case "CodingStop":
    case "CodingEnd": {
      const x = sessions.get(args[0] as string);
      if (x) {
        x.ask = undefined;
        x.status = method === "CodingEnd" ? "stopped" : "idle";
        touch(x.id);
      }
      return null;
    }
    case "CodingRemove":
      sessions.delete(args[0] as string);
      touch(args[0] as string);
      return null;
    case "AddCodingFolder": {
      const p = "/Users/me/Projects/site";
      setSettings({ ...s, coding: { ...s.coding, folders: [...(s.coding?.folders ?? []), p] } });
      mockEvents.emit("settings:changed", getSettings());
      return p;
    }
    case "RemoveCodingFolder":
      setSettings({ ...s, coding: { ...s.coding, folders: (s.coding?.folders ?? []).filter((f) => f !== args[0]) } });
      mockEvents.emit("settings:changed", getSettings());
      return null;
    case "CodingToolModels":
      return ["default", "lmstudio", "lmstudio/qwen/qwen4-35b-a3b", "ollama/qwen3-coder:30b"];
  }
  return undefined;
}
