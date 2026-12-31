import { language, tx } from "../i18n";

export function fmtBytes(n: number): string {
  if (!n || n < 0) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${u[i]}`;
}

export function timeAgo(ms: number): string {
  if (!ms) return tx("never");
  const s = Math.round((Date.now() - ms) / 1000);
  if (s < 60) return tx("just now");
  if (s < 3600) return tx("{n} min ago", { n: Math.round(s / 60) });
  if (s < 86400) return tx("{n} h ago", { n: Math.round(s / 3600) });
  return new Date(ms).toLocaleDateString(language());
}

export function timeUntil(ms: number): string {
  const s = Math.round((ms - Date.now()) / 1000);
  if (s <= 60) return tx("in a moment");
  if (s < 3600) return tx("in {n} min", { n: Math.round(s / 60) });
  if (s < 86400) return tx("in {n} h", { n: Math.round(s / 3600) });
  return new Date(ms).toLocaleString(language(), { weekday: "short", hour: "2-digit", minute: "2-digit" });
}
