import { useState } from "react";
import { api, errText } from "../api";

import { tx } from "../i18n";
interface Props {
  braveKey: string;
  ddg: boolean; // this build has the DuckDuckGo search server
  onChange: (key: string) => void;
}

export default function SearchSettings({ braveKey, ddg, onChange }: Props) {
  const [show, setShow] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const test = async () => {
    setBusy(true);
    setMsg(null);
    try {
      setMsg({ ok: true, text: await api.testBraveKey(braveKey) });
    } catch (e) {
      setMsg({ ok: false, text: errText(e) });
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="ep-card">
      <div className="row">
        <b className="grow">{tx("Web search")}<span className="badge" style={{ marginLeft: 8 }}>{tx("Built-in")}</span>
        </b>
      </div>
      <p className="muted small">{tx("Models search the web through the Brave Search API with your own key. Brave gives each account $5 of searches a month (about 1,000) and asks for a card when you sign up. Create a key at api-dashboard.search.brave.com and paste it here. It is kept in your Keychain.")}</p>
      <div className="row">
        <input
          className="grow"
          type={show ? "text" : "password"}
          placeholder={tx("Brave Search API key")}
          value={braveKey}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => {
            setMsg(null);
            onChange(e.target.value.trim());
          }}
        />
        <button className="secondary" onClick={() => setShow(!show)}>
          {show ? tx("Hide") : tx("Show")}
        </button>
        <button className="secondary" disabled={!braveKey || busy} onClick={test}>
          {busy ? tx("Testing...") : tx("Test")}
        </button>
      </div>
      {msg && <p className={msg.ok ? "small" : "small error"}>{msg.text}</p>}
      <p className="muted small">
        {braveKey
          ? tx("Searches go to Brave with the words the model searches for.")
          : ddg
            ? tx("Without a key, the DuckDuckGo search server below is used. It reads DuckDuckGo's results page, which their terms don't allow for automated use, and it is often blocked.")
            : tx("Without a key, models can't search the web. They can still read a page you give them.")}
      </p>
    </div>
  );
}
