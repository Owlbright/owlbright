import { createRoot } from "react-dom/client";
import { api } from "./api";
import { setLanguage } from "./i18n";
import "./styles.css";

// The language is set before App and its modules load, because some text
// tables are built when a module is first read.
async function start() {
  let lang = "";
  try {
    lang = (await api.getSettings()).language ?? "";
    if (!lang) lang = await api.systemLanguage();
  } catch {
    // Keep the browser's language.
  }
  setLanguage(lang);
  const { default: App } = await import("./App");
  createRoot(document.getElementById("root")!).render(<App />);
}

void start();
