# Owlbright

A desktop chat app for local models on macOS, built with Wails (Go + React).

- Starts `ds4-server` on port 8585 when it opens, shows loading progress, and stops it when you quit
- Chat history in a sidebar with search, rename and delete
- Markdown, tables, code highlighting with copy buttons, and a collapsible thinking block
- Switch between ds4, LM Studio, Ollama or any OpenAI-style server
- Attach text, code, Markdown, CSV, JSON and PDF files (click the paperclip, drag and drop, or paste)
- MCP tools: connect local (command) or remote (URL) MCP servers so the model can use other apps and tools
- Edit a sent message or retry an answer; every version is kept and you can flip between them with ‹ 1/2 ›
- Projects: group chats, give them custom instructions and reference files
- Context meter under the message box; the oldest turns are dropped automatically when a chat gets too long
- Speed under each answer (tokens per second, time to first token)
- Command palette (⌘K) and keyboard shortcuts
- Saved prompts: type `/` in the message box
- Images for vision models (attach, drop or paste)
- Compare: send each message to two models and see the answers side by side
- Quick ask (⌘⇧Space), plus a macOS Shortcut to open it from anywhere
- Unloads the model after it sits unused (30 minutes by default) and loads it again when you send
- Export a chat as Markdown or HTML (print the HTML to PDF); import ChatGPT and Claude exports
- Optional encryption of chats and settings, with the key in your macOS Keychain
- Local API: an OpenAI-style endpoint and an MCP server, so other apps and Claude Code can use your local models
- Starts LM Studio's server or Ollama by itself when you pick one of their models
- Memory monitor in the top bar: RAM in use, which models are loaded (ds4, LM Studio, Ollama), unload buttons, and a warning before loading a model that won't fit
- Chat with your folders: add folders to a project; they're indexed on this Mac and the relevant parts are given to the model, with links to the files
- Model library: installed models with sizes, delete to the Trash, download GGUFs from Hugging Face into LM Studio, pull Ollama models, run ds4's download script
- Per-chat settings (temperature, answer length, thinking on or off) and per-model defaults
- The model names each chat after its first answer
- Voice: speak with the microphone button (whisper.cpp on this Mac) and have answers read aloud
- Code preview and runner: preview HTML, SVG and Mermaid; run Python and Go in a macOS sandbox after you click Run
- Phone access over Tailscale, with a phone web page, pairing codes and per-phone sign-out
- Model testing: run your own prompt sets against several models and compare speed and quality
- Scheduled prompts: daily, every N minutes, or for each new file in a folder, saved as chats

## Build

Needs Go, Node and the Xcode command line tools.

```sh
./setup.sh
open build/bin/Owlbright.app
```

`setup.sh` installs the Wails CLI if needed, pulls the Go dependencies and builds the app.
To work on the app with live reload, run `wails dev` instead.

## Images and video

Ask in chat: "make an image of…", attach a photo and say "make it night", "make a 4-second video of…", or "animate this image". The model calls built-in tools that run on this Mac through `uvx`:

- Create images: Z-Image Turbo, 8-bit (mflux 0.25.0). First use downloads about 11 GB.
- Edit images: FLUX.2 Klein 4B, 8-bit (mflux). First use downloads about 17 GB.
- Video and image-to-video: LTX-2.3 distilled, 8-bit (ltx-2-mlx, pinned commit). First use downloads about 26 GB plus an 8 GB Gemma text model. A 4-second clip takes several minutes. The chat model is unloaded while it renders and loaded again after.

Results are saved in `~/Library/Application Support/Owlbright/media/` (not encrypted) and shown in the chat with a Show in Finder link. Turn the tools off, or see the last generation's log, under Settings → Tools. Models download to the Hugging Face cache (`~/.cache/huggingface`).

## MCP tools

Open **Settings → Tools (MCP)**, or click the wrench next to the message box.

Two tools come built in so the model can look things up: **Web search** (DuckDuckGo) and **Fetch web pages**. They run through `uvx`, from [uv](https://docs.astral.sh/uv/). If uv isn't installed, the server shows an **Install uv** button, or run `brew install uv`. The first connection downloads the packages and can take a minute. The model asks before each search or fetch unless you tick "Don't ask before running".

- **Add server**: a local server started with a command (for example `npx`, `uvx`, `docker`), or a remote server URL with optional headers such as `Authorization: Bearer …`.
- **Import JSON**: paste the `mcpServers` config used by Claude Desktop, Cursor and others.
- Click **Apply** to connect. The dot turns green and shows how many tools the server has.
- When the model wants to use a tool, the chat shows a card with the tool's input. Choose **Allow once**, **Always allow** (for that tool), or **Deny**. You can also turn on "Don't ask before running" for a whole server, and switch individual tools off.
- The wrench menu turns tools on or off for all chats. Turn them off for models that don't support tool calling.

The client speaks the current MCP protocol (2026-07-28) and falls back to the older one (2025-11-25 and earlier), over stdio and Streamable HTTP. Not supported yet: OAuth sign-in for remote servers, the deprecated HTTP+SSE transport, tools that ask you for input mid-call (elicitation), resources and prompts.

Local servers' output is logged to `~/Library/Application Support/Owlbright/mcp-logs/` (also under **Log** in Settings).

## Voice

Settings → Voice → Set up installs whisper.cpp with Homebrew (`brew install whisper-cpp`) and downloads the speech model you pick (base is 142 MB). The first time you press the microphone button, the app builds a small recorder with the Xcode command line tools (a few seconds) and macOS asks for microphone permission. Press the button again to stop; the text appears in the message box. macOS Dictation (press Fn twice) also works.

Read aloud uses the macOS `say` command; pick a voice and speed in Settings → Voice.

## Chat with your folders

Edit a project, click Add folder, and save. The app scans the folder (skipping .git, node_modules, build output and binary files, up to 5,000 files of 1 MB or less) and keeps the index in the data folder. Keyword search works right away. For search by meaning, download the small search model (all-MiniLM-L6-v2, about 23 MB) from the project window; it runs inside the app. Each message then gets the six most relevant excerpts, and the answer shows which files they came from. The index updates when you open the project (at most every 10 minutes) or with Update index.

## Running code

Code blocks in Python or Go get a Run button, and HTML, SVG and Mermaid blocks get Preview. Running opens a side panel and waits for you to click Run. Code runs under `sandbox-exec` with no network, no writes outside a scratch folder, no reading your home folder (except that scratch folder), and a 30-second limit. Go code can only use the standard library.

## Phone access

Install Tailscale on the Mac and the iPhone and sign in to the same account. In Settings → Phone, turn on phone access and click Apply, then scan the QR code with the iPhone and click Pair a phone to get a 6-digit code (valid 5 minutes, single use). The app listens only on the Mac's Tailscale address. Each phone gets its own sign-in, which you can remove in the same tab. Chats from the phone show up in the app.

## Model testing and schedules

Model testing (flask icon, or ⌘K) runs a prompt set against the models you tick, one model at a time, optionally unloading each after its turn. Rate answers with thumbs up or down; results are kept under Earlier runs.

Settings → Schedules runs a prompt every day at a time, every N minutes, or for each new file in a folder (text files are attached to the prompt). Each run is saved as a chat, with an optional macOS notification. Schedules only run while the app is open.

## Keyboard shortcuts

| Keys | Action |
|---|---|
| ⌘N | New chat |
| ⌘K | Search chats and run commands |
| ⌘⇧Space | Quick ask |
| ⌘, | Settings |
| ⌘B | Show or hide the sidebar |
| ⌘⇧C | Copy the last answer |
| ⌘E | Export the chat as Markdown |
| Esc | Stop the answer |
| / | Saved prompts |

## Local API and MCP server

Turn it on in **Settings → Integrations**. It listens on `127.0.0.1` only (port 8686 by default) and every request needs the token shown there.

- `http://127.0.0.1:8686/v1`: OpenAI-style `chat/completions` and `models`. Use `default` as the model for whatever is selected in the app, or `endpointId/model`. Add `"owlbright_tools": true` to let the model use your MCP tools that don't need approval (also needs "Allow tools" in Settings).
- `POST /app/ask`: send plain text, get the answer as plain text. Handy for scripts and Shortcuts.
- `POST /app/quick-ask`: brings the app forward and opens Quick ask.
- `/mcp`: an MCP server with `ask_local_model` and `list_local_models`. Add it to Claude Code with:

```sh
claude mcp add --transport http owlbright http://127.0.0.1:8686/mcp --header "Authorization: Bearer YOUR_TOKEN"
```

**Quick ask from anywhere**: macOS doesn't let a Wails app register a global hotkey yet, so use a Shortcut. In the Shortcuts app, make a shortcut with a "Run Shell Script" action containing the command shown in Settings → Integrations, then give it a keyboard shortcut in its details. The Integrations tab has the steps.

## Encryption

Settings → Data → Encryption. Encryption is on by default: the first time the app starts, it creates a key and encrypts your data. When on, chats, projects and settings are encrypted with AES-256-GCM. The key is kept in your login Keychain under "io.owlbright". If the Keychain item is deleted, encrypted chats can't be opened, so export anything important first. Turning it off decrypts everything back to plain JSON.

## Where things are stored

`~/Library/Application Support/Owlbright/`

- `settings.json`: endpoints, ds4 server settings, system prompt, saved prompts, API settings
- `projects.json`: projects, their instructions and reference files
- `conversations/`: one JSON file per chat
- `encryption.json`: whether encryption is on (the key itself is in the Keychain)
- `index/`: folder search indexes, one per project
- `tests/`: model test runs
- `schedule-state.json`: when each schedule last ran
- `models/`: the folder search model; `whisper/`: speech models; `bin/`: the microphone recorder; `sandbox/`: scratch folders for code runs
- `ds4-server.log`: output from the last server start (also viewable from the status button)

## Settings

- **ds4 server**: folder with `ds4-server` (default `~/ds4`), port (8585), context size (32768), extra arguments, start on launch
- **Models**: add or edit endpoints. The ds4 endpoint follows the port above.
- **General**: system prompt, temperature, list of shortcuts
- **Models**: each endpoint also has a context window, used by the meter and trimming
- **ds4 server**: also "unload after N minutes" (0 keeps it loaded)
- **Prompts**: saved prompts for `/`
- **Integrations**: local API, MCP server, Claude Code and Shortcuts setup
- **Data**: encryption, import chats, data folder

If a server is already running on the port when the app opens, the app uses it and leaves it running when you quit.

## Code layout

| File | What it does |
|---|---|
| `main.go` | Window setup |
| `app.go` | Methods the UI calls |
| `server.go` | Starts, watches and stops ds4-server |
| `chat.go` | Streams replies from `/v1/chat/completions` |
| `store.go` | Settings and chat history on disk |
| `mcp.go` | MCP client: stdio and HTTP transports, both protocol versions |
| `mcp_manager.go` | Connects enabled MCP servers and names their tools for the model |
| `crypto.go` | AES-GCM encryption and the Keychain key |
| `runtimes.go` | Starts LM Studio and Ollama; reads their model lists |
| `memory.go` | RAM use, loaded models, fit check, unloading |
| `index.go` | Folder indexing and search (BM25 plus embeddings) |
| `download.go` | Resumable downloads; the folder search model and the local model file server |
| `library.go` | Installed models, Hugging Face search and downloads, Ollama pulls |
| `voice.go`, `recorder.go` | whisper.cpp setup and transcription, native recording, read aloud |
| `runner.go` | Sandboxed Python and Go runs |
| `phone.go`, `mobile.go` | Phone access server and the phone page |
| `testing.go` | Model testing runs |
| `scheduler.go` | Scheduled prompts |
| `importer.go` | Reads ChatGPT and Claude exports |
| `apiserver.go` | Local OpenAI-style API and MCP server |
| `core_test.go`, `mcp_test.go`, `features_test.go`, `round3_test.go`, `locate_test.go` | Tests (`go test ./...`, needs python3) |
| `frontend/public/vendor/transformers` | transformers.js and the ONNX runtime (Apache-2.0 and MIT), used for folder search |
| `frontend/src` | React UI |

## Licence

Owlbright is open source under the GNU Affero General Public License 3.0 (`LICENSE`, `COPYRIGHT`). Commercial licences are available from the copyright holder. The Owlbright name and logo are trademarks and aren't covered by the licence. Third-party components and models keep their own licences: see `docs/LICENSES.md`.

Contributions are welcome under the Contributor License Agreement (`CLA.md`); see `CONTRIBUTING.md`.
