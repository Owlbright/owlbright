// Translation of the interface. Text is written in English in the code and
// wrapped in tx(); each language has a file in locales/ that maps the
// English text to its translation. Missing entries show the English text.
// {name} placeholders are filled from the second argument.

import de from "./locales/de.json";
import es from "./locales/es.json";
import fr from "./locales/fr.json";
import it from "./locales/it.json";
import pt from "./locales/pt.json";

export const LANGUAGES: { code: string; name: string }[] = [
  { code: "en", name: "English" },
  { code: "fr", name: "Français" },
  { code: "es", name: "Español" },
  { code: "pt", name: "Português" },
  { code: "it", name: "Italiano" },
  { code: "de", name: "Deutsch" },
];

const tables: Record<string, Record<string, string>> = { de, es, fr, it, pt };

// macLanguage is the first supported language in the system's list.
export function macLanguage(): string {
  const prefs = typeof navigator !== "undefined" ? navigator.languages ?? [navigator.language] : [];
  for (const l of prefs) {
    const code = l.toLowerCase().split("-")[0];
    if (code === "en" || tables[code]) return code;
  }
  return "en";
}

let current = macLanguage();

// setLanguage picks the language: "" follows macOS.
export function setLanguage(code: string | undefined) {
  const next = code && (code === "en" || tables[code]) ? code : macLanguage();
  current = next;
  if (typeof document !== "undefined") document.documentElement.lang = next;
}

export function language(): string {
  return current;
}

export function tx(text: string, vars?: Record<string, unknown>): string {
  const out = (current !== "en" && tables[current]?.[text]) || text;
  if (!vars) return out;
  return out.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k] ?? "") : m));
}
