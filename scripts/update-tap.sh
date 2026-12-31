#!/bin/bash
# Points the Homebrew cask at a new release.
#
#   scripts/update-tap.sh <version> <path to a homebrew-tap checkout>
#
# Reads dist/Owlbright-<version>-arm64.zip (from scripts/release.sh), and
# writes its version and SHA-256 into Casks/owlbright.rb in the tap. It
# doesn't commit or push.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${1:?Usage: scripts/update-tap.sh <version> <tap checkout>}"
VERSION="${VERSION#v}"
TAP="${2:?Usage: scripts/update-tap.sh <version> <tap checkout>}"
ZIP="dist/Owlbright-$VERSION-arm64.zip"
CASK="$TAP/Casks/owlbright.rb"

[ -f "$ZIP" ] || { echo "No $ZIP. Run scripts/release.sh $VERSION first." >&2; exit 1; }
[ -f "$CASK" ] || { echo "No cask at $CASK" >&2; exit 1; }

SHA=$(shasum -a 256 "$ZIP" | cut -d' ' -f1)
perl -pi -e "s/^  version \"[^\"]*\"/  version \"$VERSION\"/; s/^  sha256 \"[^\"]*\"/  sha256 \"$SHA\"/" "$CASK"
grep -q "version \"$VERSION\"" "$CASK" && grep -q "sha256 \"$SHA\"" "$CASK" || { echo "Couldn't update $CASK" >&2; exit 1; }
echo "Updated $CASK to $VERSION ($SHA)"
echo "Check it with: brew style $CASK"
