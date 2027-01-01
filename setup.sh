#!/bin/bash
# Builds Owlbright into a Mac app. Run from this folder: ./setup.sh
set -euo pipefail
cd "$(dirname "$0")"

need() { command -v "$1" >/dev/null 2>&1 || { echo "Missing $1. Install it with: brew install $2"; exit 1; }; }
need go go
need npm node

export PATH="$PATH:$(go env GOPATH)/bin"
if ! command -v wails >/dev/null 2>&1; then
  echo "Installing the Wails CLI..."
  go install github.com/wailsapp/wails/v2/cmd/wails@latest
fi

# Use the same Wails library version as the CLI.
WV=$(wails version 2>/dev/null | grep -Eo 'v2\.[0-9]+\.[0-9]+' | head -1)
echo "Wails $WV"
go get "github.com/wailsapp/wails/v2@${WV:-latest}"
go mod tidy

# Voice input needs a microphone permission message in the app's Info.plist.
PLIST=build/darwin/Info.plist
if [ -f "$PLIST" ] && ! grep -q NSMicrophoneUsageDescription "$PLIST"; then
  perl -0pi -e 's|(\s*)<key>NSHumanReadableCopyright</key>|$1<key>NSMicrophoneUsageDescription</key>$1<string>Owlbright uses the microphone when you press the microphone button, to turn your speech into text on this Mac.</string>$1<key>NSHumanReadableCopyright</key>|' "$PLIST"
fi

# Check the Pilot helper compiles before the long app build.
if command -v xcrun >/dev/null 2>&1; then
  echo "Checking the Pilot helper..."
  xcrun swiftc -typecheck pilot/pilot.swift || { echo "The Pilot helper didn't compile. Send the error above to Claude."; exit 1; }
fi

# Pilot's live voice uses on-device speech recognition, which needs its own message.
if [ -f "$PLIST" ] && ! grep -q NSSpeechRecognitionUsageDescription "$PLIST"; then
  perl -0pi -e 's|(\s*)<key>NSHumanReadableCopyright</key>|$1<key>NSSpeechRecognitionUsageDescription</key>$1<string>Owlbright turns what you say to Pilot into text, on this Mac.</string>$1<key>NSHumanReadableCopyright</key>|' "$PLIST"
fi

# Quit a running Owlbright first, so the new build replaces it cleanly.
osascript -e 'tell application "Owlbright" to quit' >/dev/null 2>&1 || true

wails build -clean -platform darwin/arm64

APP=build/bin/Owlbright.app

# ---- Signing and permissions ----
#
# macOS remembers permissions (Device Control and Data Access, Screen
# Recording, Microphone) for an app's signing identity. A plain ad-hoc
# signature changes with every build, so macOS forgets them each time. A
# local "Owlbright Dev" certificate stays the same, so permissions survive
# rebuilds. This creates it once, by itself.
BUNDLE_ID=io.owlbright.app
CERT_NAME="Owlbright Dev"
KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"

have_cert() { security find-identity -v -p codesigning 2>/dev/null | grep -q "$CERT_NAME"; }

make_cert() {
  echo
  echo "Creating a local signing certificate ($CERT_NAME) so macOS keeps Owlbright's permissions after rebuilds."
  echo "macOS may ask for your password to trust it. This only happens once."
  local tmp
  tmp=$(mktemp -d)
  cat > "$tmp/cert.cnf" <<CNF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $CERT_NAME
[ext]
basicConstraints = critical,CA:false
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
CNF
  # Apple's own openssl writes a key file the keychain can import.
  /usr/bin/openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -config "$tmp/cert.cnf" \
    -keyout "$tmp/key.pem" -out "$tmp/cert.pem" >/dev/null 2>&1 &&
  /usr/bin/openssl pkcs12 -export -inkey "$tmp/key.pem" -in "$tmp/cert.pem" -name "$CERT_NAME" \
    -out "$tmp/cert.p12" -passout pass:owlbright >/dev/null 2>&1 &&
  security import "$tmp/cert.p12" -k "$KEYCHAIN" -P owlbright -T /usr/bin/codesign >/dev/null &&
  security add-trusted-cert -r trustRoot -p codeSign -k "$KEYCHAIN" "$tmp/cert.pem"
  local ok=$?
  rm -rf "$tmp"
  return $ok
}

# With an Apple Developer ID on this Mac, sign with it: releases use it too,
# so switching between a local build and a release keeps Pilot's permissions.
DEVID=$(security find-identity -v -p codesigning 2>/dev/null | grep -o '"Developer ID Application: [^"]*"' | head -1 | tr -d '"')
if [ -z "$DEVID" ] && ! have_cert; then
  make_cert || true
fi
IDENTITY="-"
SIGN_ID="-"
if [ -n "$DEVID" ]; then
  IDENTITY="$DEVID"
  SIGN_ID=$(security find-identity -v -p codesigning | grep "\"$DEVID\"" | head -1 | awk '{print $2}')
elif have_cert; then
  IDENTITY="$CERT_NAME"
  # Sign by fingerprint: the keychain can hold more than one certificate with
  # this name (an old copy without its key), and codesign refuses an
  # ambiguous name.
  SIGN_ID=$(security find-identity -v -p codesigning | grep "\"$CERT_NAME\"" | head -1 | awk '{print $2}')
else
  echo "Couldn't set up the signing certificate, so this build uses a temporary signature."
fi

# Build Pilot's helper as its own small app inside Owlbright. Owlbright
# installs it to ~/Applications on first run and only replaces it when
# Pilot's code changes, so macOS keeps its permissions across rebuilds.
echo "Building the Owlbright Pilot helper app..."
HELPER="$APP/Contents/Resources/Owlbright Pilot.app"
scripts/build-helper.sh "$APP" "$IDENTITY"

sign() {
  codesign --force --sign "$SIGN_ID" "$HELPER" && codesign --force --sign "$SIGN_ID" "$APP"
}
if ! sign; then
  echo "Signing with $IDENTITY failed; using a temporary signature."
  IDENTITY="-"
  SIGN_ID="-"
  # A temporary signature needs its own version, so Owlbright replaces the
  # installed helper when a properly signed one comes along.
  HELPER_VERSION=$( (cat pilot/pilot.swift pilot/AppInfo.plist; echo "$IDENTITY") | shasum -a 256 | cut -c1-16)
  sed "s/__VERSION__/$HELPER_VERSION/" pilot/AppInfo.plist > "$HELPER/Contents/Info.plist"
  sign
fi
codesign --verify --deep --strict "$APP" && echo "Signed with: $IDENTITY"

# Clear Owlbright's own stale permission entries (used by whisper voice
# input) when macOS can't match them to this build. Pilot's permissions
# belong to Owlbright Pilot and aren't touched here.
STAMP=build/.signed-with
LAST=$(cat "$STAMP" 2>/dev/null || true)
RESET=no
if [ "$IDENTITY" = "-" ] || [ "$LAST" != "$IDENTITY" ]; then
  if tccutil reset All "$BUNDLE_ID" >/dev/null 2>&1; then RESET=yes; fi
fi
echo "$IDENTITY" > "$STAMP"

echo
echo "Built: $APP"
echo "Pilot's permissions belong to \"Owlbright Pilot\" and carry over between rebuilds."
echo "They're only asked for again when Pilot's own code changes."
echo "Opening Owlbright..."
open "$APP"
