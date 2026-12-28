# Releasing Owlbright

How to turn a working build into something people can download and pay for. Steps marked **(you)** need your accounts or decisions.

## 1. Sign and notarize

Builds from `setup.sh` are signed with the local "Owlbright Dev" certificate. That's fine on your Mac, but on anyone else's Mac Gatekeeper blocks them. To ship, sign with a Developer ID and have Apple notarize the build.

1. **(you)** Join the Apple Developer Program, then create a "Developer ID Application" certificate in Xcode (Settings > Accounts > Manage Certificates).
2. **(you)** Save notary credentials once (this needs an app-specific password from appleid.apple.com):
   ```
   xcrun notarytool store-credentials owlbright-notary --apple-id you@example.com --team-id TEAMID
   ```
3. Build, sign, notarize and staple:
   ```
   DEVELOPER_ID="Developer ID Application: Your Name (TEAMID)" NOTARY_PROFILE=owlbright-notary scripts/notarize.sh
   ```
   For the paid edition without the video tool, add `TAGS=novideo` (see Licences).

The script signs the Pilot helper first and then the app around it, using the hardened runtime and `scripts/entitlements.plist` (microphone and Apple Events, which Pilot needs). The result is `build/release/Owlbright-<version>.zip`.

Leave these alone: the bundle IDs `io.owlbright.app` and `io.owlbright.pilot`, the data folder `~/Library/Application Support/Owlbright` and the Keychain service `io.owlbright` (all in `identity.go`). Changing any of them loses users' chats, encryption key and permissions.

Not tested yet: the script has passed a syntax check but has never run, because there's no Developer ID on this Mac. Expect to adjust it the first time.

## 2. Updates

**(you)** Choose how updates reach people. Sparkle 2 is the usual choice for apps sold directly. It needs an EdDSA key pair (keep the private key out of the repo), an appcast feed on a host you control, and some glue code, since Wails doesn't bundle Sparkle. Until that exists, people download new versions by hand.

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
| Web search tool (DuckDuckGo scraping) | DuckDuckGo terms | Risky in a paid product. Replace it with a search API you pay for, or make it opt-in with the user's own key |


Add a licences screen (Settings > Data, or an About window) listing these notices before the first paid release.

## 6. Store page and launch

**(you)** A landing page with a 60-second video of Pilot doing a real task, by voice, start to finish, works better than screenshots. Show the approval card and Esc to stop: that's what people worry about with an agent. Sell directly rather than through the Mac App Store: its sandbox would block Pilot's accessibility control and the helper app.

## Checklist before each release

- `go test -race -timeout 120s ./...` (TestServerManager already failed before the redesign; see CLAUDE.md)
- `cd frontend && npx tsc --noEmit -p . && npx vite build`
- `xcrun swiftc -typecheck pilot/pilot.swift`
- Run the Pilot test set (Pilot > Test set, with advanced features on) and compare with the last run
- Fresh-user check: log in to a separate macOS user account and go through first-run setup there. Don't move or edit your own data folder for this
