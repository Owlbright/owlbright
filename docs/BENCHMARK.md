# Pilot benchmark

How well Pilot, Owlbright's computer-use agent, does everyday Mac tasks with two open-weight models running on the Mac itself, and with Claude Opus and Codex in the cloud for comparison. Measured on 31 December 2026 with Owlbright 0.2.7.

These are results from one Mac on one day. Models, macOS and apps change, and a task that passes once can fail on another run. Run it on your own Mac (see the end) before relying on these numbers.

## Results

| | Holo 3.1 35B-A3B (local) | Qwen4 35B-A3B (local) | Claude Opus (cloud) | Codex (cloud) |
|---|---|---|---|---|
| Live test set (27 tasks run) | **23 passed** | **24 passed** | **27 passed** | **24 passed** |
| Median time of a passed task | 8.7 s | 8.6 s | 6.9 s | 16.2 s |
| Saved screens, first action right (50 tries) | 40 | 39 | not run | not run |
| Held-out saved screen (10 tries) | 0 | 10 | not run | not run |
| Median time to the first action | about 0.6 to 0.9 s | about 0.7 to 1.5 s | not run | not run |

Opus passed every task and was the fastest, but it runs in the cloud: each step's screen goes to Anthropic. The two local models keep everything on the Mac and still passed 23 and 24 of 27. Codex passed 24, the same as Qwen4, but took about twice as long per task, since each of its model calls took about 5 s. Holo is faster to the first action and steadier on the screens it knows; Qwen4 handled the one screen that was kept out of tuning, and passed one more live task.

## Setup

- MacBook Pro, Apple M5 Max, 128 GB, macOS 27.2.1, with a 5120 x 1440 display.
- LM Studio's local server. Holo 3.1 35B-A3B (H Company, Apache 2.0), MLX 8-bit, 41 GB, listed with a model.yaml so thinking is off. Qwen4 35B-A3B (Qwen, Apache 2.0), MLX 4-bit, 32 GB, from LM Studio's hub with thinking off. Pilot loads each with a 16K context.
- Pilot's default settings: screenshots only when needed, approvals on for risky steps (answered by a person during the run).
- Claude Opus ran through the Claude Code CLI (Owlbright's Claude Code endpoint, model alias `opus`, signed in with a Claude plan). With the local models nothing leaves the Mac; with Opus each step's screen and element list go to Anthropic.
- Codex ran through the Codex CLI 0.180.0 (Owlbright's Codex endpoint, signed in with a ChatGPT plan) with the CLI's own default model; Owlbright doesn't choose it, so the exact model isn't recorded. Each step's screen and element list go to OpenAI. Its first run was stopped partway by hand and isn't counted; the results are from the second, full run.

## Live test set

The test set is built into Owlbright (Pilot > Test set). Each task starts from Finder, sets up what it needs, gives Pilot one sentence, and checks the result in the app itself (a file on disk, a note's text, a page title, a cell), not what the model says. A task is stopped after 4 minutes. Questions Pilot asks are not answered during the run, so a task that ends with a question counts as failed. Mail was skipped because this Mac has no Mail account.

| Task | Holo 3.1 | Qwen4 | Claude Opus | Codex |
|---|---|---|---|---|
| Open an app | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step |
| Open a web page | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step |
| Read a web page | Pass, 5.6 s, 3 steps | Pass, 5.8 s, 2 steps | Pass, 4.9 s, 3 steps | Pass, 10.4 s, 2 steps |
| Search the web | Pass, 12.6 s, 3 steps | Pass, 9.2 s, 4 steps | Pass, 6.1 s, 2 steps | Pass, 20.4 s, 2 steps |
| Make a note | Pass, 3.0 s, 2 steps | Pass, 3.6 s, 2 steps | Pass, 4.3 s, 2 steps | Pass, 9.5 s, 2 steps |
| Edit a note | Pass, 8.4 s, 4 steps | Pass, 30.7 s, 10 steps | Pass, 11.6 s, 5 steps | Pass, 35.1 s, 5 steps |
| Add a reminder | Fail, 40.8 s, 10 steps | Pass, 21.1 s, 8 steps | Pass, 18.1 s, 9 steps | Fail, 25.1 s, 3 steps |
| Complete a reminder | Fail, 31.7 s, 10 steps | Pass, 19.4 s, 8 steps | Pass, 7.1 s, 3 steps | Pass, 26.2 s, 4 steps |
| Draft an email (not sent) | Skipped | Skipped | Skipped | Skipped |
| Make a folder | Pass, 2.9 s, 2 steps | Pass, 3.9 s, 2 steps | Pass, 5.8 s, 3 steps | Pass, 13.4 s, 2 steps |
| Rename a file | Pass, 10.8 s, 5 steps | Pass, 6.6 s, 3 steps | Pass, 8.1 s, 4 steps | Pass, 27.1 s, 4 steps |
| Move a file | Pass, 7.2 s, 3 steps | Pass, 10.5 s, 4 steps | Pass, 4.4 s, 3 steps | Pass, 11.7 s, 2 steps |
| Duplicate a file | Pass, 10.2 s, 3 steps | Pass, 27.3 s, 10 steps | Pass, 8.6 s, 4 steps | Pass, 20.4 s, 3 steps |
| Count files | Pass, 4.8 s, 2 steps | Pass, 2.7 s, 2 steps | Pass, 3.4 s, 2 steps | Pass, 37.4 s, 2 steps |
| Read a file | Pass, 8.7 s, 2 steps | Pass, 5.0 s, 2 steps | Pass, 6.1 s, 2 steps | Pass, 16.2 s, 2 steps |
| Write and save a document | Pass, 22.4 s, 7 steps | Pass, 23.7 s, 8 steps | Pass, 17.3 s, 7 steps | Pass, 39.0 s, 6 steps |
| Use a menu command | Pass, 24.0 s, 8 steps | Pass, 28.5 s, 11 steps | Pass, 18.8 s, 7 steps | Pass, 70.0 s, 12 steps |
| Open a settings page | Pass, 4.3 s, 2 steps | Fail, 12.0 s, 5 steps | Pass, 4.9 s, 2 steps | Pass, 16.1 s, 2 steps |
| Switch apps | Fail, 16.0 s, 5 steps | Pass, 11.8 s, 6 steps | Pass, 2.8 s, 2 steps | Pass, 8.8 s, 2 steps |
| Use browser tabs | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step | Pass, 0.4 s, 1 step |
| Fill a web form | Pass, 12.3 s, 4 steps | Pass, 11.9 s, 4 steps | Pass, 8.1 s, 3 steps | Pass, 14.9 s, 4 steps |
| Pick a suggestion | Pass, 7.0 s, 3 steps | Pass, 6.8 s, 3 steps | Pass, 7.8 s, 4 steps | Pass, 30.9 s, 6 steps |
| Drag and drop | Pass, 8.8 s, 3 steps | Pass, 8.9 s, 4 steps | Pass, 5.3 s, 2 steps | Pass, 11.0 s, 2 steps |
| Use a hover menu | Pass, 9.2 s, 3 steps | Pass, 7.1 s, 3 steps | Pass, 7.0 s, 3 steps | Fail, 28.0 s, 5 steps |
| Paste a table into a web grid | Pass, 10.1 s, 3 steps | Pass, 8.2 s, 3 steps | Pass, 6.9 s, 3 steps | Pass, 13.9 s, 3 steps |
| Make an Excel sheet | Pass, 18.5 s, 5 steps | Pass, 19.4 s, 6 steps | Pass, 11.6 s, 4 steps | Pass, 24.6 s, 3 steps |
| Format Excel cells | Fail, 21.9 s, 6 steps | Fail, 33.9 s, 6 steps | Pass, 13.1 s, 6 steps | Fail, 83.0 s, 8 steps |
| Handle a save dialog | Pass, 22.0 s, 6 steps | Fail, 52.2 s, 7 steps | Pass, 11.7 s, 4 steps | Pass, 43.7 s, 6 steps |

Why the failed tasks failed, from each run's last steps:

- **Reminders (Holo):** Owlbright Pilot doesn't have Automation access to Reminders on this Mac, so it works through the window. Holo clicked between the completed and open lists and didn't finish. Qwen4 and Opus passed both.
- **Switch apps (Holo):** it clicked Calendar's Month tab, which was probably already selected, saw no change and kept trying.
- **Open a settings page (Qwen4):** a click on Appearance in System Settings showed no change, then it tried a keyboard shortcut and got stuck.
- **Format Excel cells (both local models and Codex; Opus passed):** Holo finished with the wrong formatting; Qwen4 went to the name box and then tried a click that another window covered, which Pilot refused. Codex typed Budget after using the name box, but the typing didn't reach the cell, and it kept going back to the name box.
- **Reminders (Codex):** no reminder was created in 3 steps (the same missing Automation access as above).
- **Use a hover menu (Codex):** the hover opened the menu, but its clicks on Settings never ran the page's handler; the local models and Opus passed. Not yet explained.
- **Handle a save dialog (Qwen4):** cmd+q didn't quit TextEdit, and it asked the user to quit it instead.

## Saved screens

A second, repeatable check (`pilot_study_test.go`): six saved screens (Chrome, Excel, Mail, Notes, a Save dialog and a confirmation dialog) go to the model with Pilot's real prompt and tools, and only the first action is scored. A stand-in for the helper answers, so nothing on the Mac is touched. Ten rounds per screen, order reversed every other round, after two warm-up rounds. The dialog screen was kept out of all prompt tuning.

| Screen | Holo 3.1 | Qwen4 |
|---|---|---|
| Chrome address bar | 10/10, 589 ms | 4/10, 1,266 ms |
| Excel cell | 10/10, 866 ms | 10/10, 1,017 ms |
| Mail compose | 10/10, 572 ms | 10/10, 719 ms |
| New note | 10/10, 580 ms | 10/10, 722 ms |
| Save dialog | 0/10 | 5/10, 1,314 ms |
| Dialog (held out) | 0/10 | 10/10, 1,486 ms |

Times are medians for a right first action. Holo answers the Save screen with File > Save instead of the save_file tool, and the dialog screen mostly in words instead of a click on Delete (in a real task Pilot asks again; this check only scores the first answer). Qwen4 often types into the address bar without choosing it first, or opens the page directly.

## What running it found

The first runs of the day found problems in Pilot, not in the models, and they were fixed before the results above:

- In 0.2.4 and 0.2.5 the Pilot helper crashed on its first action and took Owlbright with it (fixed in 0.2.6).
- The check that tells whether an action did anything looked at a picture too coarse to see a focus ring, a few letters or a new tab title, so working clicks were reported as doing nothing (fixed in 0.2.7). Qwen4 went from 18 to 24 passed with this fix.

## Run it yourself

- Live: open Pilot > Test set and choose Run the test set. It needs Chrome, Excel and the usual Apple apps for every task, and macOS asks once per app for permission to control it. Copy results gives the table.
- Saved screens: `OWLBRIGHT_STUDY=http://127.0.0.1:1234/v1 OWLBRIGHT_STUDY_MODEL=<model id> go test -run 'TestPilotStudy$' -v .` from a checkout.
