#!/bin/bash
# Build, sign with a Developer ID, notarize and staple Owlbright, then pack a
# zip for download. Needs a paid Apple Developer account.
#
#   DEVELOPER_ID   "Developer ID Application: Your Name (TEAMID)"
#   NOTARY_PROFILE a profile saved once with:
#                  xcrun notarytool store-credentials owlbright-notary \
#                    --apple-id you@example.com --team-id TEAMID
#   TAGS           Go build tags; default "release" (no video, no DuckDuckGo:
#                  see docs/LICENSES.md). Set TAGS="" for a full build.
#
# The first Developer ID build changes the signing identity, so people who
# used a dev build grant Pilot's permissions once more.
set -euo pipefail
cd "$(dirname "$0")/.."

: "${DEVELOPER_ID:?Set DEVELOPER_ID to your Developer ID Application identity}"
: "${NOTARY_PROFILE:?Set NOTARY_PROFILE to a notarytool keychain profile}"
security find-identity -v -p codesigning | grep -qF "$DEVELOPER_ID" || { echo "No signing identity named: $DEVELOPER_ID" >&2; exit 1; }

ENT=scripts/entitlements.plist
APP=build/bin/Owlbright.app
HELPER="$APP/Contents/Resources/Owlbright Pilot.app"
VERSION=$(plutil -extract CFBundleShortVersionString raw build/darwin/Info.plist 2>/dev/null || echo dev)
OUT="build/release/Owlbright-$VERSION.zip"

xcrun swiftc -typecheck pilot/pilot.swift
TAGS="${TAGS-release}"
# Leave this Mac's folder paths out of the binary.
export GOFLAGS="${GOFLAGS:-} -trimpath"
if [ -n "$TAGS" ]; then
  wails build -clean -platform darwin/arm64 -tags "$TAGS"
else
  wails build -clean -platform darwin/arm64
fi

# The Pilot helper, as setup.sh builds it.
rm -rf "$HELPER"
mkdir -p "$HELPER/Contents/MacOS" "$HELPER/Contents/Resources"
HELPER_VERSION=$( (cat pilot/pilot.swift pilot/AppInfo.plist; echo "$DEVELOPER_ID") | shasum -a 256 | cut -c1-16)
sed "s/__VERSION__/$HELPER_VERSION/" pilot/AppInfo.plist > "$HELPER/Contents/Info.plist"
cp build/darwin/iconfile.icns "$HELPER/Contents/Resources/iconfile.icns" 2>/dev/null || true
xcrun swiftc -O pilot/pilot.swift -o "$HELPER/Contents/MacOS/Owlbright Pilot"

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
echo "Ready to ship: $OUT"
