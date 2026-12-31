import { useEffect, useState } from "react";
import type { CLIStatus, Endpoint } from "../types";
import { api, errText } from "../api";

import { tx } from "../i18n";
// CLIModelStatus shows whether the Claude Code or Codex CLI is installed and
// signed in, with the Terminal commands to fix it, and what using it means.
export default function CLIModelStatus({ ep }: { ep: Endpoint }) {
  const [st, setSt] = useState<CLIStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const check = () => {
    setBusy(true);
    setErr("");
    api
      .cliModelStatus(ep.kind)
      .then(setSt)
      .catch((e) => setErr(errText(e)))
      .finally(() => setBusy(false));
  };
  useEffect(check, [ep.kind]);
  const claude = ep.kind === "claude-code";
  const tool = claude ? "Claude Code" : "Codex";
  const plan = claude ? tx("Claude plan") : tx("ChatGPT plan");
  return (
    <div className="privacy-note">
      <strong>
        {tool}: {busy && !st ? tx("checking...") : st ? st.detail : tx("unknown")}
      </strong>
      {st && !st.installed && (
        <span className="muted small">{tx("Install it in Terminal:")}{" "}<code className="mono">{st.install}</code>{tx(", then sign in:")}{" "}<code className="mono">{st.signIn}</code>
        </span>
      )}
      {st && st.installed && st.checked && !st.signedIn && (
        <span className="muted small">{tx("Sign in from Terminal:")}{" "}<code className="mono">{st.signIn}</code>
        </span>
      )}
      {st && st.installed && <span className="muted small">{tx("Found at {path}", { path: st.path })}</span>}
      {err && <span className="small danger">{err}</span>}
      <span className="muted small">{tx("Owlbright runs your own {tool} as a model only, with its tools, plugins and project files turned off. Requests count toward your {plan}. What you send, including Pilot's screenshots when Pilot uses it, goes to", { tool, plan })}{" "}{claude ? tx("Anthropic") : tx("OpenAI")}{tx(", and")}{" "}{claude ? tx("Anthropic's") : tx("OpenAI's")}{" "}{tx("own terms apply.")}</span>
      <div className="row">
        <button className="secondary" disabled={busy} onClick={check}>
          {busy ? tx("Checking...") : tx("Check again")}
        </button>
      </div>
    </div>
  );
}
