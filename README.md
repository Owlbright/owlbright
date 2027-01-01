<p align="center">
  <img src="docs/assets/owlbright-logo.png" alt="Owlbright" width="128" height="128">
</p>

<h1 align="center">Owlbright</h1>

<p align="center">
  <strong>AI that lives on your Mac, and can use it too.</strong><br>
  Chat with open models on your own machine, and let Pilot do tasks in your apps.
</p>

<p align="center">
  <a href="https://owlbright.io">Website</a> ·
  <a href="docs/GUIDE.md">Guide</a> ·
  <a href="CONTRIBUTING.md">Contributing</a> ·
  <a href="#licence">Licence</a> ·
  <a href="#contact">Contact</a>
</p>

<p align="center">
  <img alt="Platform: macOS on Apple silicon" src="https://img.shields.io/badge/platform-macOS%20%7C%20Apple%20silicon-5a4ba6">
  <img alt="Licence: AGPL 3.0" src="https://img.shields.io/badge/licence-AGPL--3.0-7f6fd8">
  <img alt="Built with Go, React and Swift" src="https://img.shields.io/badge/built%20with-Go%20%C2%B7%20React%20%C2%B7%20Swift-2c2550">
</p>

---

Owlbright is a desktop workspace for local AI on macOS. It talks to the models you already run with LM Studio, Ollama or the ds4 server, can add Claude or OpenAI with your own key, and keeps your chats encrypted on your Mac.

Its newest part is **Pilot**, a computer-use agent. A vision model looks at the screen, then clicks and types in your Mac apps to finish a task you describe, and it asks before anything risky.

> [!NOTE]
> Owlbright is in active development. Install it with Homebrew below, or build it from source.

## Pilot

Press **Option + Space**, then say or type what you want done.

- **Works in your real apps:** Mail, Notes, Reminders, Calendar, Finder, Excel, TextEdit, Chrome, Safari, and web apps such as Gmail and Google Docs, Sheets and Slides.
- **Shows its work:** a command bar lists each step with its timing, and a ring marks where it is about to click.
- **Hands control back:** it pauses when you take the mouse, accepts new instructions mid-task, and stops when you press Esc, say "stop" or lock the screen.
- **Runs locally:** with a local vision model in LM Studio, the screen never leaves your Mac. Cloud models work too, with a clear warning.
- **Lives in its own small helper app**, so macOS permissions survive app updates.
- **Live mode (optional, off by default):** talk while Pilot watches the screen and works, through Google Gemini Live or OpenAI Realtime with your own API key. Your voice and the whole screen stream to that service while it is on, and every action still goes through Pilot's safety rules.
- **Instant commands:** "scroll down", "a bit more", "next tab", "zoom in", "go back", "press cmd+t", "type hello", "click" and "open Safari" run at once, with no model call.
- **Acts while the model is still writing:** each step runs as soon as its instructions are complete (Settings > Pilot & privacy).
- **Four modes:** Drive (mouse and keyboard), Background (never moves your pointer, keeps going while you work), Dry run (shows what it would do, changes nothing) and Guide (points, you click). Switch from the bar, in settings, or by saying "background mode".
- **Saved workflows:** save a finished task from History, then run it again by name ("run workflow weekly report with week = 12"). Each step finds its button again by name; when the screen has changed, the model takes over from that step.
- **Remembers preferences** you state, like "always use Apple Mail", and keeps a local timing log of each step (no screen content) that you can copy from History.

How well it does: on one Mac, Pilot passed 24 of 27 everyday tasks with Qwen4 35B-A3B and 23 of 27 with Holo 3.1 35B-A3B, both running locally. In the cloud, Claude Opus passed all 27 and Codex (with a ChatGPT plan) 24. Every task, the method and how to run it yourself are in [docs/BENCHMARK.md](docs/BENCHMARK.md).

### Pilot for other agents (MCP)

With Settings > Other apps > "Let other apps use Pilot" on, Owlbright's local MCP server also offers `pilot_observe`, `pilot_run_task`, `pilot_task_status`, `pilot_stop`, `pilot_act` and `pilot_set_mode`, so a coding agent can see your screen and ask Pilot to act. Every action goes through Pilot's safety rules and your on-screen approvals. Add it to Claude Code with the port and token from that settings page:

```sh
claude mcp add --transport http owlbright http://127.0.0.1:8686/mcp \
  --header "Authorization: Bearer <your owl_ token>"
```

Any app with the token can read what is on your screen, so leave this off unless you need it.

## Features

| | |
|---|---|
| **Local models** | LM Studio, Ollama, the ds4 server (DeepSeek V4 Flash) or any OpenAI-style server. Owlbright finds what is installed and picks a sensible default. |
| **Cloud models** | Claude (official Anthropic SDK) and OpenAI, with keys kept in the macOS Keychain, or your own Claude or ChatGPT plan through the Claude Code or Codex command line tool you have signed in to. |
| **Chat** | Markdown, code with copy buttons, file and image attachments, projects with instructions, edit and retry with every version kept, compare two models side by side. |
| **Tools** | MCP servers (local or remote), web search and page fetching, chat with your folders, sandboxed code runs, scheduled prompts, local image generation. |
| **Voice** | Speech input with whisper.cpp or Apple's on-device recognition, and natural read-aloud with Kokoro. |
| **Phone** | Use your Mac's models, and hand Pilot a task, from your phone over Tailscale. |
| **For other apps** | A local OpenAI-style API and an MCP server, so tools such as Claude Code can use your local models. |
| **Your data** | Chats and settings are encrypted with AES-256-GCM by default, with the key in your Keychain. |

The [guide](docs/GUIDE.md) covers each feature in detail.

## Safety

Pilot can act in your real apps, so these rules are built in:

- It asks before sending, deleting, buying, posting or sharing, and before every step in mail, messaging and payment pages.
- It never types into password fields, and leaves sign-ins and "verify you are human" checks to you.
- In a terminal, every keystroke needs your approval, even after "Allow all".
- It stays out of password managers and security software. These rules can't be switched off.
- File tools stay inside your home folder and never overwrite a file.

## Requirements

- A Mac with Apple silicon. Pilot needs macOS 14 or later.
- For local models: [LM Studio](https://lmstudio.ai) or [Ollama](https://ollama.com). Pilot works best with a vision model in LM Studio.

## Install

With [Homebrew](https://brew.sh):

```sh
brew tap owlbright/tap
brew trust --cask owlbright/tap/owlbright
brew install --cask owlbright/tap/owlbright
```

Homebrew 7 and later only load casks from other taps after `brew trust`; on older Homebrew, leave that line out.

Owlbright isn't notarized by Apple yet, so macOS blocks the first launch once. Open Owlbright, click **Done** when macOS says it can't verify it, then go to **System Settings > Privacy & Security** and click **Open Anyway** next to "Owlbright was blocked". Every release is signed with the same certificate, so Pilot keeps its permissions after updates.

Update with `brew upgrade --cask owlbright` (Owlbright tells you when a new version is out). Uninstall with `brew uninstall --cask owlbright`, or add `--zap` to remove your chats and settings too.

## Build from source

You need Go 1.26 or later, Node and the Xcode command line tools.

```sh
git clone git@github.com:Owlbright/owlbright.git
cd owlbright
bash setup.sh
```

`setup.sh` installs the Wails CLI if needed, builds the app and the Owlbright Pilot helper, signs both with a local development certificate, and opens the app. For live reload while working on the UI, run `wails dev`.

Run the tests:

```sh
go test -race -timeout 120s ./...
cd frontend && npx tsc --noEmit -p . && npx vite build
```

## Project layout

| Path | What it holds |
|---|---|
| `*.go` (repo root) | The Go backend: chat, models, tools, storage, Pilot's agent |
| `pilot/` | The Swift helper app Pilot uses to see the screen and act |
| `frontend/` | The React and TypeScript interface |
| `docs/` | The guide, release steps and third-party licences |
| `scripts/` | Release and notarization scripts |

`CLAUDE.md` has a file-by-file map of the code.

## Contributing

Bug reports, ideas and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Contributions are accepted under the [Contributor License Agreement](CLA.md), which you sign once through the CLA Assistant bot on your first pull request.

## Licence

Owlbright is open source under the [GNU Affero General Public License 3.0](LICENSE); see [COPYRIGHT](COPYRIGHT). Commercial licences are available from the copyright holder: write to [contact@owlbright.io](mailto:contact@owlbright.io). The Owlbright name and logo are trademarks and are not covered by the licence.

Third-party components and models keep their own licences: see [docs/LICENSES.md](docs/LICENSES.md).

## Contact

- Questions, licences and anything else: [contact@owlbright.io](mailto:contact@owlbright.io)
- Security issues: [security@owlbright.io](mailto:security@owlbright.io), or see [SECURITY.md](SECURITY.md)
- Bugs and ideas: [GitHub issues](https://github.com/Owlbright/owlbright/issues)
