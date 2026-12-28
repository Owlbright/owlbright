// Copies the ONNX Runtime files that transformers.js (public/vendor) loads
// into public/vendor so they ship with the app. The version is pinned in
// package.json to the one transformers.min.js was built against.
import { copyFileSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const from = join(root, "node_modules", "onnxruntime-web", "dist");
const to = join(root, "public", "vendor", "transformers");
mkdirSync(to, { recursive: true });
for (const f of ["ort-wasm-simd-threaded.asyncify.mjs", "ort-wasm-simd-threaded.asyncify.wasm"]) {
  copyFileSync(join(from, f), join(to, f));
}
