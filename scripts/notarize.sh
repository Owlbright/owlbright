#!/bin/bash
# Build, sign with a Developer ID, notarize and staple Owlbright, then pack a
# zip for download. Needs a paid Apple Developer account.
#
#   DEVELOPER_ID   "Developer ID Application: Your Name (TEAMID)"; default: the
#                  first one on this Mac
#   NOTARY_PROFILE default owlbright-notary, a profile saved once with:
#                  xcrun notarytool store-credentials owlbright-notary \
#                    --apple-id you@example.com --team-id TEAMID
#   TAGS           Go build tags; default "release" (no video, no DuckDuckGo:
#                  see docs/LICENSES.md). Set TAGS="" for a full build.
#
# The first Developer ID build changes the signing identity, so people who
# used a dev build grant Pilot's permissions once more.
set -euo pipefail
cd "$(dirname "$0")/.."

# Both default to what's on this Mac: the first Developer ID Application
# certificate and the owlbright-notary profile.
DEVELOPER_ID="${DEVELOPER_ID:-$(security find-identity -v -p codesigning | grep -o '"Developer ID Application: [^"]*"' | head -1 | tr -d '"')}"
NOTARY_PROFILE="${NOTARY_PROFILE:-owlbright-notary}"
[ -n "$DEVELOPER_ID" ] || { echo "No Developer ID Application certificate on this Mac. Set DEVELOPER_ID." >&2; exit 1; }
security find-identity -v -p codesigning | grep -qF "$DEVELOPER_ID" || { echo "No signing identity named: $DEVELOPER_ID" >&2; exit 1; }

ENT=scripts/entitlements.plist
APP=build/bin/Owlbright.app
HELPER="$APP/Contents/Resources/Owlbright Pilot.app"
# build/darwin/Info.plist is a Wails template; the version lives in wails.json.
VERSION=$(python3 -c 'import json; print(json.load(open("wails.json"))["info"]["productVersion"])' 2>/dev/null || echo dev)
OUT="build/release/Owlbright-$VERSION.zip"

xcrun swiftc -typecheck pilot/pilot.swift
TAGS="${TAGS-release}"
# Leave this Mac's folder paths out of the binary.
export GOFLAGS="${GOFLAGS:-} -trimpath"
if [ -n "$TAGS" ]; then
  wails build -clean -platform darwin/arm64 -tags "$TAGS" -ldflags "-X main.appVersion=$VERSION"
else
  wails build -clean -platform darwin/arm64 -ldflags "-X main.appVersion=$VERSION"
fi

# The Pilot helper, as setup.sh builds it.
scripts/build-helper.sh "$APP" "$DEVELOPER_ID" "$VERSION"

sign() { codesign --force --timestamp --options runtime --entitlements "$ENT" --sign "$DEVELOPER_ID" "$1"; }
sign "$HELPER"   # inside out: the helper first, then the app around it
sign "$APP"
codesign --verify --deep --strict --verbose=2 "$APP"

mkdir -p build/release
ditto -c -k --keepParent "$APP" "$OUT"
xcrun notarytool submit "$OUT" --keychain-profile "$NOTARY_PROFILE" --wait
xcrun stapler staple "$APP"
rm "$OUT" && ditto -c -k --keepParent "$APP" "$OUT"   # zip again with the ticket
spctl --assess --type execute --verbose "$APP"

# The DMG for direct downloads: the stapled app next to an Applications
# shortcut, signed and notarized on its own so it opens without a prompt too.
DMG="build/release/Owlbright-$VERSION.dmg"
STAGE=$(mktemp -d)
ditto "$APP" "$STAGE/Owlbright.app"
ln -s /Applications "$STAGE/Applications"
rm -f "$DMG"
hdiutil create -quiet -volname Owlbright -srcfolder "$STAGE" -fs APFS -format ULFO "$DMG"
rm -rf "$STAGE"
codesign --force --timestamp --sign "$DEVELOPER_ID" "$DMG"
xcrun notarytool submit "$DMG" --keychain-profile "$NOTARY_PROFILE" --wait
xcrun stapler staple "$DMG"
spctl --assess --type open --context context:primary-signature --verbose "$DMG"
echo "Ready to ship: $OUT and $DMG"
