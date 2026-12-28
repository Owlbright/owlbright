# Contributing to Owlbright

Thanks for helping. Owlbright is a macOS app for local AI with a
computer-use agent (Pilot). It is open source under the AGPL 3.0 (see
LICENSE and COPYRIGHT).

## Before you start

- Contributions need the Contributor License Agreement (CLA.md). On your
  first pull request the CLA Assistant bot asks you to sign it with your
  GitHub account. It lets the
  project keep paid official builds and commercial licences going, which pay
  for the work.
- For anything larger than a fix, open an issue first so we can agree on the
  approach.
- Security problems: don't open a public issue. Email the maintainer and give
  time for a fix first.

## Building

You need a Mac with Apple Silicon, Go, Node.js, Xcode command line tools and
the Wails CLI.

```sh
bash setup.sh                                   # build, sign and open
go test -race -timeout 180s ./...               # Go tests
go test -race -tags release -timeout 180s ./... # the release edition
cd frontend && npx tsc --noEmit -p . && npx vite build
xcrun swiftc -typecheck pilot/pilot.swift       # the Pilot helper
```

In a plain browser the UI runs against `frontend/src/mock.ts`: a new backend
call needs an entry there. `CLAUDE.md` describes how the code fits together.

## Guidelines

- Keep the tests passing, and add tests for what you change.
- UI text and docs: plain and direct, no em dashes or flourishes.
- Don't change the app's identity in `identity.go` (bundle IDs, Keychain
  service, data folder): it would cost users their data and permissions.
- Settings changes for existing users need a `settingsVersion` bump and a
  migration in `store.go`.
- Pilot acts on people's real apps. Keep its safety rules (CLAUDE.md, "Safety
  rules"): never type passwords, never act on security software, ask before
  risky actions and in terminals.
- New dependencies must have a licence compatible with the AGPL and with
  commercial licensing: MIT, BSD, ISC, Apache 2.0 and similar. No GPL or
  AGPL code from others, and no models or services whose terms forbid paid
  use. Add new ones to docs/LICENSES.md.
- Never commit personal data, API keys or machine-specific paths. Put private
  notes for your own machine in `CLAUDE.local.md` (ignored by git).

<!-- CLA check test -->
<!-- recheck -->
<!-- recheck 2 -->
<!-- recheck 3 -->
