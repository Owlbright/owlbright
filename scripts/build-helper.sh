#!/bin/bash
# Builds the Owlbright Pilot helper app inside an Owlbright.app bundle.
# Used by setup.sh, release.sh and notarize.sh so all three build it the same way.
#
#   scripts/build-helper.sh <path to Owlbright.app> <signing identity label> [short version]
#
# The helper's CFBundleVersion is a hash of its code, its plist and the
# signing identity. Owlbright copies the helper to ~/Applications only when
# that hash changes, so macOS keeps Pilot's permissions across app updates.
set -euo pipefail
cd "$(dirname "$0")/.."

APP="${1:?path to Owlbright.app}"
IDENTITY="${2:?signing identity label, or - for ad-hoc}"
SHORT="${3:-1.0}"

HELPER="$APP/Contents/Resources/Owlbright Pilot.app"
rm -rf "$HELPER"
mkdir -p "$HELPER/Contents/MacOS" "$HELPER/Contents/Resources"
HELPER_VERSION=$( (cat pilot/pilot.swift pilot/AppInfo.plist; echo "$IDENTITY") | shasum -a 256 | cut -c1-16)
sed -e "s/__VERSION__/$HELPER_VERSION/" pilot/AppInfo.plist > "$HELPER/Contents/Info.plist"
if [ "$SHORT" != "1.0" ]; then
  plutil -replace CFBundleShortVersionString -string "$SHORT" "$HELPER/Contents/Info.plist"
fi
cp build/darwin/iconfile.icns "$HELPER/Contents/Resources/iconfile.icns" 2>/dev/null || true
# Top-level code runs in order and app.run() never returns: a global declared
# after it is never set, and using it crashes the helper.
late=$(awk '/^app\.run\(\)/{after=1; next} after && /^(let|var) /' pilot/pilot.swift)
if [ -n "$late" ]; then echo "Pilot helper: move these globals above app.run():" >&2; echo "$late" >&2; exit 1; fi
xcrun swiftc -O pilot/pilot.swift -o "$HELPER/Contents/MacOS/Owlbright Pilot"
# Check the parts that need no screen or microphone (end of speech, secret
# fields, change detection). A failure stops the build.
"$HELPER/Contents/MacOS/Owlbright Pilot" --selftest >/dev/null || { "$HELPER/Contents/MacOS/Owlbright Pilot" --selftest; echo "Pilot helper self-test failed" >&2; exit 1; }
