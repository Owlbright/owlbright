package main

// Owlbright's identity on macOS, under the owlbright.io domain. Changing any
// of these makes macOS treat the app as a new one: its permissions, Keychain
// items and data folder would no longer be found.
const (
	appBundleID     = "io.owlbright.app"   // build/darwin/Info.plist
	pilotBundleID   = "io.owlbright.pilot" // pilot/AppInfo.plist
	keychainService = "io.owlbright"       // encryption key and API keys
	dataDirName     = "Owlbright"          // ~/Library/Application Support/Owlbright
)
