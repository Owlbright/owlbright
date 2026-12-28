import type { Attachment } from "../types";
import * as pdfjs from "pdfjs-dist";
import workerUrl from "pdfjs-dist/build/pdf.worker.min.mjs?url";

pdfjs.GlobalWorkerOptions.workerSrc = workerUrl;

export const MAX_CHARS = 400_000; // roughly 100k tokens; more will not fit the context

async function pdfText(buf: ArrayBuffer): Promise<string> {
  const task = pdfjs.getDocument({ data: new Uint8Array(buf) });
  const doc = await task.promise;
  const pages: string[] = [];
  for (let i = 1; i <= doc.numPages; i++) {
    const page = await doc.getPage(i);
    const tc = await page.getTextContent();
    const text = tc.items
      .map((it) => ("str" in it ? it.str + (it.hasEOL ? "\n" : "") : ""))
      .join("");
    pages.push(`[Page ${i}]\n${text.trim()}`);
  }
  await task.destroy();
  return pages.join("\n\n");
}

function decodeText(buf: ArrayBuffer): string | null {
  const bytes = new Uint8Array(buf);
  // A NUL byte in the first 8 KB almost always means a binary file.
  const head = bytes.subarray(0, 8192);
  if (head.includes(0)) return null;
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return null;
  }
}

const IMAGE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const MAX_SIDE = 1568; // larger images cost more tokens without helping most models

// readImage shrinks an image and returns it as a data: URL.
async function readImage(file: File): Promise<Attachment> {
  const url = URL.createObjectURL(file);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error(`${file.name} couldn't be read as an image.`));
      el.src = url;
    });
    const scale = Math.min(1, MAX_SIDE / Math.max(img.naturalWidth, img.naturalHeight));
    const w = Math.max(1, Math.round(img.naturalWidth * scale));
    const h = Math.max(1, Math.round(img.naturalHeight * scale));
    const canvas = document.createElement("canvas");
    canvas.width = w;
    canvas.height = h;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "#fff"; // JPEG has no transparency
    ctx.fillRect(0, 0, w, h);
    ctx.drawImage(img, 0, 0, w, h);
    const data = canvas.toDataURL("image/jpeg", 0.86);
    return { name: file.name, content: data, size: Math.round((data.length * 3) / 4), kind: "image", mimeType: "image/jpeg" };
  } finally {
    URL.revokeObjectURL(url);
  }
}

export async function readAttachment(file: File): Promise<Attachment> {
  if (IMAGE_TYPES.includes(file.type) || /\.(png|jpe?g|gif|webp)$/i.test(file.name)) {
    return readImage(file);
  }
  const buf = await file.arrayBuffer();
  let content: string | null;
  if (file.type === "application/pdf" || file.name.toLowerCase().endsWith(".pdf")) {
    content = await pdfText(buf);
    if (!content.replace(/\[Page \d+\]/g, "").trim()) {
      throw new Error(`${file.name} has no text layer (it may be a scanned PDF).`);
    }
  } else {
    content = decodeText(buf);
    if (content === null) {
      throw new Error(`${file.name} isn't a text file. Text, code, Markdown, CSV, JSON, PDF and image files are supported.`);
    }
  }
  if (content.length > MAX_CHARS) {
    throw new Error(`${file.name} is too large (${Math.round(content.length / 1000)}k characters). The limit is ${MAX_CHARS / 1000}k.`);
  }
  return { name: file.name, content, size: file.size };
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}
