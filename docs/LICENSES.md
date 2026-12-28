# Licences (audit of 27 December 2026)

Checked against the sources: Go module licence files, npm package.json and licence files, PyPI metadata, Hugging Face model cards, GitHub.

## Compiled into Owlbright

- Go modules (26): MIT, BSD or Apache 2.0. Includes Wails (MIT) and the Anthropic Go SDK (Apache 2.0).
- Frontend packages shipped in the bundle (241): MIT, ISC, Apache 2.0, BSD, Unlicense; DOMPurify is MPL 2.0 or Apache 2.0 (we use it under Apache 2.0). khroma has no licence field but its licence file is MIT. Build tools (vite, typescript, onnxruntime-web) are dev only and not shipped.
- transformers.js and onnxruntime-web, bundled in `frontend/public/vendor/transformers` (in-browser models): Apache 2.0 and MIT; their LICENSE and NOTICE files are included.
- Swift helper: Apple frameworks only. Fonts: macOS system fonts, not bundled.

## Installed or downloaded on the user's Mac at runtime (not shipped in the app)

| Part | Licence |
|---|---|
| ds4 (DeepSeek V4 Flash server) | MIT (includes Apache 2.0 code) |
| whisper.cpp and its ggml models | MIT |
| Kokoro-82M voice model | Apache 2.0 |
| mlx-audio, misaki, spaCy, en_core_web_sm | MIT / Apache 2.0 |
| num2words, pycountry, soxr (in the voice environment) | LGPL, used unchanged as separate libraries: fine for a paid product |
| espeak-ng, phonemizer | GPL: deliberately NOT installed; `kokoro/worker.py` replaces misaki's espeak fallback |
| duckduckgo-mcp-server, mcp-server-fetch | MIT (DuckDuckGo scraping is a terms-of-service risk, separate from licences) |
| mflux | MIT |
| Z-Image Turbo, FLUX.2 Klein 4B | Apache 2.0 |
| ltx-2-mlx (code) | MIT |
| LTX-2.3 video model | LTX-2 Community License: free under $10M annual revenue; clause 20 forbids use in a product that competes with Lightricks' products without a commercial licence. Release builds can leave it out with `-tags novideo`. |
| Holo3.1 (H Company), Qwen models | Apache 2.0 |

LM Studio, Ollama and Homebrew are the user's own installs, not part of Owlbright. Models a user downloads from the library come with their own licences; Owlbright doesn't check them.
