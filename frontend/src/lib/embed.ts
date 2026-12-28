// Embeddings for folder search. The model runs in this web view with
// transformers.js (bundled under /vendor) and reads model files the Go side
// downloaded, served at /local-models/.
import { api, inWails } from "../api";

export const EMBED_MODEL = "Xenova/all-MiniLM-L6-v2";

type Extractor = (texts: string[], opts: { pooling: string; normalize: boolean }) => Promise<{ tolist(): number[][] }>;
let loading: Promise<Extractor> | null = null;

async function load(): Promise<Extractor> {
  const url = "/vendor/transformers/transformers.min.js";
  const T = await import(/* @vite-ignore */ url);
  T.env.allowRemoteModels = false;
  T.env.allowLocalModels = true;
  T.env.localModelPath = "/local-models/";
  T.env.useBrowserCache = false;
  T.env.backends.onnx.wasm.wasmPaths = "/vendor/transformers/";
  T.env.backends.onnx.wasm.numThreads = 1;
  return (await T.pipeline("feature-extraction", EMBED_MODEL, { dtype: "q8", device: "wasm" })) as Extractor;
}

// In the browser preview there is no model; fake vectors keep the UI testable.
function fakeVector(text: string): number[] {
  const v = new Array(8).fill(0);
  for (let i = 0; i < text.length; i++) v[i % 8] += text.charCodeAt(i) / 1000;
  return v;
}

export async function embed(texts: string[]): Promise<number[][]> {
  if (!inWails()) return texts.map(fakeVector);
  if (!loading) loading = load().catch((e) => { loading = null; throw e; });
  const ex = await loading;
  const out = await ex(texts, { pooling: "mean", normalize: true });
  return out.tolist();
}

export async function embedderReady(): Promise<boolean> {
  try {
    return (await api.embedderStatus()).ready;
  } catch {
    return false;
  }
}

// queryVector embeds a search query, or returns null when the model isn't
// available (search then uses keywords only).
export async function queryVector(text: string): Promise<number[] | null> {
  if (!(await embedderReady())) return null;
  try {
    return (await embed([text.slice(0, 2000)]))[0];
  } catch {
    return null;
  }
}

const running = new Map<string, Promise<void>>();

// embedProject embeds every chunk that still needs it, in batches, reporting
// progress. Only one run per project at a time.
export function embedProject(projectId: string, onProgress: (embedded: number, chunks: number) => void, signal?: { cancelled: boolean }): Promise<void> {
  const existing = running.get(projectId);
  if (existing) return existing;
  const job = (async () => {
    if (!(await embedderReady())) return;
    for (;;) {
      if (signal?.cancelled) return;
      const batch = await api.indexPending(projectId, EMBED_MODEL, 16);
      if (!batch.length) return;
      const vecs = await embed(batch.map((c) => c.text));
      const st = await api.indexStoreVectors(projectId, EMBED_MODEL, batch.map((c, i) => ({ id: c.id, vector: vecs[i] })));
      onProgress(st.embedded, st.chunks);
      await new Promise((r) => setTimeout(r, 0));
    }
  })().finally(() => running.delete(projectId));
  running.set(projectId, job);
  return job;
}
