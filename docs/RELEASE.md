# Releasing Owlbright

How to turn a working build into something people can download and pay for. Steps marked **(you)** need your accounts or decisions.

## 0. Homebrew release (what ships today)

Owlbright is installed with a Homebrew cask from the public tap `Owlbright/homebrew-tap`. Since 0.3.1, releases are signed with the maintainer's Developer ID (team FVV7RPST74) and notarized by Apple, so they open without any Gatekeeper prompt. Always sign releases with that same certificate: macOS ties Pilot's permissions to it, and a different certificate makes everyone grant them again. Keep a backup of the certificate and its private key (an exported .p12) somewhere safe and offline. Before 0.3.1, releases were signed with the local "Owlbright Dev" certificate and people clicked Open Anyway once.

1. Run the checklist at the end of this page.
2. Build:
   ```
   scripts/release.sh 0.2.0
   ```
   This writes the version into `wails.json`, builds the `release` edition for Apple silicon, signs the helper and the app (hardened runtime, `scripts/entitlements.plist`), checks the signature and writes `dist/Owlbright-0.2.0-arm64.zip` with its SHA-256. With a Developer ID certificate and the `owlbright-notary` profile on the Mac (section 1), it goes through `scripts/notarize.sh`: it submits the build to Apple, waits for notarization (usually a few minutes), staples the ticket and checks the result with `spctl`. `--no-notarize` signs with "Owlbright Dev" instead. It refuses to run with uncommitted changes (`--allow-dirty` is for trying the script only).
3. Commit and tag:
   ```
   git commit -am "Release 0.2.0" && git tag v0.2.0 && git push && git push --tags
   ```
4. Publish the zip:
   ```
   gh release create v0.2.0 dist/Owlbright-0.2.0-arm64.zip dist/Owlbright.dmg --title "Owlbright 0.2.0" --notes "..."
   ```
   The asset names must stay `Owlbright-<version>-arm64.zip` (the cask's URL is built from it) and `Owlbright.dmg` (the website's download button and the app's update notice link to `releases/latest/download/Owlbright.dmg`).
5. Update the cask in a checkout of the tap (the template lives in `packaging/homebrew/`):
   ```
   scripts/update-tap.sh 0.2.0 ../homebrew-tap
   cd ../homebrew-tap && brew style Casks/owlbright.rb && git commit -am "owlbright 0.2.0" && git push
   ```
6. Check it as a user would: `brew update && brew upgrade --cask owlbright` (or a fresh `brew install --cask owlbright/tap/owlbright` after `brew trust --cask owlbright/tap/owlbright`).

Running copies find out about the release by themselves: `update.go` asks GitHub for the latest release once a day and shows "Owlbright X is available. Update with: brew upgrade --cask owlbright". Pre-releases (`gh release create --prerelease`) aren't offered.

setup.sh also signs with the Developer ID when it's on the Mac, so a local build and a release carry the same signature and Pilot keeps its permissions when you switch between them.

## 1. Sign and notarize

Builds from `setup.sh` are signed with the local "Owlbright Dev" certificate. That's fine on your Mac, but on anyone else's Mac Gatekeeper blocks them. To ship, sign with a Developer ID and have Apple notarize the build.

1. **(you)** Join the Apple Developer Program, then create a "Developer ID Application" certificate (G2). Xcode (Settings > Apple Accounts > Manage Certificates) refused on the day the membership was approved ("can only be performed by the Account Holder"), so it was made on developer.apple.com instead, from a certificate request made in Keychain Access. macOS only trusts it once Apple's intermediate "Developer ID Certification Authority" G2 certificate is in the Keychain (https://www.apple.com/certificateauthority/DeveloperIDG2CA.cer); Xcode normally installs it.
2. **(you)** Save notary credentials once (this needs an app-specific password from appleid.apple.com):
   ```
   xcrun notarytool store-credentials owlbright-notary --apple-id you@example.com --team-id TEAMID
   ```
3. Build, sign, notarize and staple (both variables default to what's on the Mac):
   ```
   scripts/notarize.sh
   ```
   For the paid edition without the video tool, add `TAGS=novideo` (see Licences).

The script signs the Pilot helper first and then the app around it, using the hardened runtime and `scripts/entitlements.plist` (microphone and Apple Events, which Pilot needs). The result is `build/release/Owlbright-<version>.zip`.

Leave these alone: the bundle IDs `io.owlbright.app` and `io.owlbright.pilot`, the data folder `~/Library/Application Support/Owlbright` and the Keychain service `io.owlbright` (all in `identity.go`). Changing any of them loses users' chats, encryption key and permissions.

First run: 0.3.1 (1 Jan 2027).

## 2. Updates

Homebrew delivers updates (`brew upgrade --cask owlbright`), and the app's daily check tells people when one is out (section 0). Sparkle 2 would allow updating from inside the app, but it isn't needed while Homebrew is the way to install.

## 3. Payments and licences

**(you)** Pick a merchant of record that handles VAT and sales tax for you (Paddle, Lemon Squeezy and similar). The app then needs a licence check: a key entered in Settings and checked offline with a signature, so the app still works without internet. Nothing for this is built yet, on purpose: it depends on the provider.

## 4. Crash and error reports

**(you)** Pick a crash reporting service, or decide to have none. Users are promised that their data stays on their Mac, so any reporting must be opt-in and must never include chat text or screenshots.

## 5. Licences of what Owlbright uses

| Part | Licence | Fine to sell? |
| --- | --- | --- |
| ds4, DeepSeek V4 Flash | MIT | Yes, keep the notices |
| mflux, ltx-2-mlx (code) | MIT | Yes |
| Z-Image, FLUX.2 Klein 4B | Apache 2.0 | Yes, keep the notices |
| LTX-2 model weights | LTX-2 licence | Needs a paid licence for resale or competing products. Build with `-tags novideo` to remove the video tool until that's settled |
| Web search tool (DuckDuckGo scraping) | DuckDuckGo terms | Kept in every build (30 Dec 2026), as other local AI apps do. Brave with the user's own key replaces it when set. Revisit if DuckDuckGo objects or blocks it |


Add a licences screen (Settings > Data, or an About window) listing these notices before the first paid release.

## 6. Store page and launch

**(you)** A landing page with a 60-second video of Pilot doing a real task, by voice, start to finish, works better than screenshots. Show the approval card and Esc to stop: that's what people worry about with an agent. Sell directly rather than through the Mac App Store: its sandbox would block Pilot's accessibility control and the helper app.

## Checklist before each release

- `go test -race -timeout 120s ./...` (TestServerManager already failed before the redesign; see CLAUDE.md)
- `cd frontend && npx tsc --noEmit -p . && npx vite build`
- `xcrun swiftc -typecheck pilot/pilot.swift`
- Run the Pilot test set (Pilot > Test set, with advanced features on) and compare with the last run
- Fresh-user check: log in to a separate macOS user account and go through first-run setup there. Don't move or edit your own data folder for this
