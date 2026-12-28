//go:build release

package main

// The release (paid) build leaves out parts whose terms don't allow selling
// them as they are: the LTX-2 video model (its licence forbids products that
// compete with Lightricks without a commercial licence) and DuckDuckGo search
// (it reads DuckDuckGo's results page, which their terms don't allow for
// automated use). Web search goes through Brave's API with the user's key.
// See docs/LICENSES.md. Build with `-tags release` (scripts/notarize.sh does).
const (
	videoEdition = false
	ddgEdition   = false
)
