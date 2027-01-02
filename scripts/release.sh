#!/bin/bash
# Builds a release of Owlbright for Apple silicon and packs it for the
# Homebrew cask. It doesn't install or open the app.
#
#   scripts/release.sh <version> [--allow-dirty] [--notarize|--no-notarize]
#
#   <version>      for example 0.2.0. Written into wails.json, so commit that
#                  change and tag it v<version>.
#   --allow-dirty  build even with uncommitted changes (for trying the script)
#   --notarize     sign with a Developer ID and notarize, through
#                  scripts/notarize.sh. This is the default when a "Developer ID
#                  Application" certificate and the notarytool profile
#                  (NOTARY_PROFILE, default owlbright-notary) are on this Mac.
#   --no-notarize  sign with SIGN_IDENTITY instead and skip Apple
#
# Environment:
#   SIGN_IDENTITY  certificate for --no-notarize builds; default "Owlbright Dev".
#                  Every release must use the same certificate, or people grant
#                  Pilot's permissions again after updating.
#   TAGS           Go build tags; default "release" (see docs/LICENSES.md).
#
# The result is dist/Owlbright-<version>-arm64.zip and its SHA-256, which
# scripts/update-tap.sh puts into the cask, and (notarized builds only)
# dist/Owlbright.dmg for direct downloads. Upload both to the release.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=""
ALLOW_DIRTY=no
NOTARIZE=auto
for arg in "$@"; do
  case "$arg" in
    --allow-dirty) ALLOW_DIRTY=yes ;;
    --notarize) NOTARIZE=yes ;;
    --no-notarize) NOTARIZE=no ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    -*) echo "Unknown option: $arg" >&2; exit 2 ;;
    *) VERSION="${arg#v}" ;;
  esac
done
[ -n "$VERSION" ] || { echo "Usage: scripts/release.sh <version> [--allow-dirty] [--notarize]" >&2; exit 2; }
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "Not a version: $VERSION (use 1.2.3 or 1.2.3-beta)" >&2; exit 2; }

if [ "$ALLOW_DIRTY" = no ] && [ -n "$(git status --porcelain)" ]; then
  echo "There are uncommitted changes. Commit them first, or pass --allow-dirty to try the script." >&2
  git status --short >&2
  exit 1
fi

need() { command -v "$1" >/dev/null 2>&1 || { echo "Missing $1. Install it with: brew install $2" >&2; exit 1; }; }
need go go
need npm node
export PATH="$PATH:$(go env GOPATH)/bin"
command -v wails >/dev/null 2>&1 || { echo "Missing the Wails CLI. Run setup.sh once, or: go install github.com/wailsapp/wails/v2/cmd/wails@latest" >&2; exit 1; }

# The version goes into wails.json (Wails fills Info.plist from it) and into
# the binary, which the update check reads.
python3 - "$VERSION" <<'PY'
import json, sys
p = "wails.json"
d = json.load(open(p))
d.setdefault("info", {})["productVersion"] = sys.argv[1]
open(p, "w").write(json.dumps(d, indent=2) + "\n")
PY
echo "Version $VERSION written to wails.json"

if [ "$NOTARIZE" = auto ]; then
  NOTARIZE=no
  export NOTARY_PROFILE="${NOTARY_PROFILE:-owlbright-notary}"
  if security find-identity -v -p codesigning | grep -q '"Developer ID Application: ' &&
     xcrun notarytool history --keychain-profile "$NOTARY_PROFILE" >/dev/null 2>&1; then
    NOTARIZE=yes
  fi
fi
if [ "$NOTARIZE" = yes ]; then
  scripts/notarize.sh
  mkdir -p dist
  OUT="dist/Owlbright-$VERSION-arm64.zip"
  cp "build/release/Owlbright-$VERSION.zip" "$OUT"
  # The DMG keeps the same name in every release, so the website's link
  # (releases/latest/download/Owlbright.dmg) always gets the newest one.
  cp "build/release/Owlbright-$VERSION.dmg" dist/Owlbright.dmg
  echo "Built: $OUT and dist/Owlbright.dmg"
  echo "SHA-256: $(shasum -a 256 "$OUT" | cut -d' ' -f1)"
  exit 0
fi

CERT_NAME="${SIGN_IDENTITY:-Owlbright Dev}"
# Sign by fingerprint: the keychain can hold more than one certificate with
# this name, and codesign refuses an ambiguous name.
SIGN_ID=$(security find-identity -v -p codesigning | grep "\"$CERT_NAME\"" | head -1 | awk '{print $2}')
[ -n "$SIGN_ID" ] || { echo "No signing certificate named \"$CERT_NAME\". Run setup.sh once to create it." >&2; exit 1; }

xcrun swiftc -typecheck pilot/pilot.swift

TAGS="${TAGS-release}"
# Leave this Mac's folder paths out of the binary.
export GOFLAGS="${GOFLAGS:-} -trimpath"
LDFLAGS="-X main.appVersion=$VERSION"
if [ -n "$TAGS" ]; then
  wails build -clean -platform darwin/arm64 -tags "$TAGS" -ldflags "$LDFLAGS"
else
  wails build -clean -platform darwin/arm64 -ldflags "$LDFLAGS"
fi

APP=build/bin/Owlbright.app
HELPER="$APP/Contents/Resources/Owlbright Pilot.app"
scripts/build-helper.sh "$APP" "$CERT_NAME" "$VERSION"

# Hardened runtime with the same entitlements a notarized build uses, so the
# switch to a Developer ID later changes only the certificate.
ENT=scripts/entitlements.plist
sign() { codesign --force --options runtime --entitlements "$ENT" --sign "$SIGN_ID" "$1"; }
sign "$HELPER"   # inside out: the helper first, then the app around it
sign "$APP"
codesign --verify --deep --strict --verbose=2 "$APP"

mkdir -p dist
OUT="dist/Owlbright-$VERSION-arm64.zip"
rm -f "$OUT"
ditto -c -k --keepParent "$APP" "$OUT"

echo
echo "Built: $OUT ($(du -h "$OUT" | cut -f1 | tr -d ' '))"
echo "SHA-256: $(shasum -a 256 "$OUT" | cut -d' ' -f1)"
echo "Signed with: $CERT_NAME (not notarized: macOS asks people to allow the first launch)"
echo
echo "Next: commit wails.json, tag v$VERSION, create the GitHub release with this zip,"
echo "then run scripts/update-tap.sh $VERSION <tap checkout>. See docs/RELEASE.md."
