//go:build release

package main

// The release build (Homebrew and paid builds) leaves out the LTX-2 video
// model: its licence forbids products that compete with Lightricks without a
// commercial licence. It keeps the built-in DuckDuckGo search, like other
// local AI apps, so web search works without a key; with a Brave Search key
// set, Brave is used instead. DuckDuckGo has no official search API and limits
// automated requests, so this stays a known risk (docs/LICENSES.md).
// Build with `-tags release` (scripts/release.sh and scripts/notarize.sh do).
const (
	videoEdition = false
	ddgEdition   = true
)
