//go:build !novideo && !release

package main

// The everyday build offers the create_video tool (LTX-2) and the built-in
// DuckDuckGo search. The release build drops both: see edition_release.go.
const (
	videoEdition = true
	ddgEdition   = true
)
