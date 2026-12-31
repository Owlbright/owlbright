import { tx } from "../i18n";
import { fmtTokens } from "../lib/tokens";

export default function ContextMeter({ used, limit, exact }: { used: number; limit: number; exact: boolean }) {
  if (!limit) return null;
  const pct = Math.min(100, Math.round((used / limit) * 100));
  const level = pct >= 90 ? "high" : pct >= 70 ? "mid" : "low";
  const vars = { used: used.toLocaleString(), limit: limit.toLocaleString(), pct };
  const title =
    (exact ? tx("{used} of {limit} tokens in the context window ({pct}%).", vars) : tx("About {used} of {limit} tokens in the context window ({pct}%).", vars)) +
    (pct >= 70 ? " " + tx("Older messages will be left out once it's full. Start a new chat to reset.") : "");
  return (
    <span className={`ctx-meter ${level}`} title={title}>
      <span className="ctx-bar"><i style={{ width: `${pct}%` }} /></span>
      {exact ? "" : "≈"}
      {fmtTokens(used)} / {fmtTokens(limit)}
    </span>
  );
}
