package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
)

// keepCrashes makes the Go runtime write a fatal error or unrecovered panic
// to crash.log in the data folder. A crash in a Mac app otherwise leaves no
// trace: its standard error goes nowhere when it is opened from Finder. The
// file holds only the stack, not chats or settings.
func keepCrashes() {
	base, err := os.UserConfigDir()
	if err != nil {
		return
	}
	dir := filepath.Join(base, dataDirName)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "crash.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	if fi, err := f.Stat(); err == nil && fi.Size() > 2<<20 {
		_ = f.Truncate(0)
	}
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	_ = f.Close() // SetCrashOutput keeps its own copy
}
