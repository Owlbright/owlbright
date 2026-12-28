import type { Theme } from "./types";

// The saved theme, so a preview in Settings can be undone on close.
let saved: Theme = "dark";

export function applyTheme(t: Theme | undefined, save = false) {
  const theme: Theme = t === "light" || t === "auto" ? t : "dark";
  if (save) saved = theme;
  document.documentElement.dataset.theme = theme;
}

export function restoreTheme() {
  document.documentElement.dataset.theme = saved;
}

export function isDark() {
  const t = document.documentElement.dataset.theme;
  return t === "auto" ? window.matchMedia("(prefers-color-scheme: dark)").matches : t !== "light";
}
