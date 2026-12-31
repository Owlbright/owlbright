import { createContext, memo, useContext, useRef, useState, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypeHighlight from "rehype-highlight";

import { tx } from "../i18n";
// Code blocks can be previewed (HTML, SVG, Mermaid) or run (Python, Go).
export interface CodeActions {
  preview?: (lang: string, code: string) => void;
  run?: (lang: string, code: string) => void;
}
export const CodeActionsContext = createContext<CodeActions>({});

export const PREVIEW_LANGS = ["html", "svg", "xml", "mermaid"];
export const RUN_LANGS = ["python", "py", "python3", "go", "golang"];

function CodeBlock({ children }: { children?: ReactNode }) {
  const actions = useContext(CodeActionsContext);
  const ref = useRef<HTMLPreElement>(null);
  const [copied, setCopied] = useState(false);
  // react-markdown passes <code class="language-xx"> as the child
  const child = Array.isArray(children) ? children[0] : children;
  const className: string =
    (child && typeof child === "object" && "props" in child && (child.props as { className?: string }).className) || "";
  const lang = /language-([\w+-]+)/.exec(className)?.[1] ?? "";
  const copy = async () => {
    await navigator.clipboard.writeText(ref.current?.innerText ?? "");
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };
  return (
    <div className="codeblock">
      <div className="codeblock-bar">
        <span>{lang || tx("code")}</span>
        <span className="grow" />
        {actions.preview && PREVIEW_LANGS.includes(lang.toLowerCase()) && (
          <button onClick={() => actions.preview!(lang.toLowerCase(), ref.current?.innerText ?? "")}>{tx("Preview")}</button>
        )}
        {actions.run && RUN_LANGS.includes(lang.toLowerCase()) && (
          <button onClick={() => actions.run!(lang.toLowerCase(), ref.current?.innerText ?? "")}>{tx("Run")}</button>
        )}
        <button onClick={copy}>{copied ? tx("Copied") : tx("Copy")}</button>
      </div>
      <pre ref={ref}>{children}</pre>
    </div>
  );
}

function Markdown({ text }: { text: string }) {
  return (
    <div className="md">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        rehypePlugins={[[rehypeHighlight, { detect: true, ignoreMissing: true }]]}
        components={{
          pre: ({ children }) => <CodeBlock>{children}</CodeBlock>,
          a: ({ href, children }) => (
            <a href={href} target="_blank" rel="noreferrer">
              {children}
            </a>
          ),
          table: ({ children }) => (
            <div className="table-wrap">
              <table>{children}</table>
            </div>
          ),
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
}

export default memo(Markdown);
