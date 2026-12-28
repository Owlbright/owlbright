package main

import (
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const loginLabel = "io.owlbright.login"

func loginAgentPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", loginLabel+".plist")
}

// appBundle returns the .app folder this binary runs from, or "" in a
// development build.
func appBundle(exe string) string {
	i := strings.Index(exe, ".app/Contents/MacOS/")
	if i < 0 {
		return ""
	}
	return exe[:i+len(".app")]
}

func loginAgentPlist(app string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>/usr/bin/open</string>
		<string>-g</string>
		<string>-a</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`, loginLabel, html.EscapeString(app))
}

// applyOpenAtLogin adds or removes the login item that opens Owlbright in
// the background when you log in.
func applyOpenAtLogin(on bool, exe string) error {
	p := loginAgentPath()
	if !on {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	app := appBundle(exe)
	if app == "" {
		return errors.New("open at login works in the installed app, not in a development build")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(loginAgentPlist(app)), 0o644)
}

func (a *App) applyLogin(on bool) {
	exe, _ := os.Executable()
	if err := applyOpenAtLogin(on, exe); err != nil && on {
		log.Printf("open at login: %v", err)
	}
}
