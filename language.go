package main

import (
	"os/exec"
	"strings"
)

// uiLanguages are the interface languages with a translation in
// frontend/src/locales; English is the text in the code.
var uiLanguages = []string{"en", "fr", "es", "pt", "it", "de"}

// SystemLanguage returns the first of macOS's preferred languages that the
// interface has, or "en". WKWebView's navigator.languages doesn't follow the
// system list for an app without its own localizations, so the window asks.
func (a *App) SystemLanguage() string {
	out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return "en"
	}
	return pickLanguage(string(out))
}

// pickLanguage reads `defaults read -g AppleLanguages` output, a list like
// ( "fr-FR", "en-US" ), and returns the first supported language.
func pickLanguage(list string) string {
	for _, f := range strings.FieldsFunc(list, func(r rune) bool { return r == '(' || r == ')' || r == ',' || r == '\n' }) {
		code := strings.ToLower(strings.Trim(strings.TrimSpace(f), `"`))
		if i := strings.IndexAny(code, "-_"); i > 0 {
			code = code[:i]
		}
		for _, l := range uiLanguages {
			if code == l {
				return l
			}
		}
	}
	return "en"
}

var languageNames = map[string]string{"en": "English", "fr": "French", "es": "Spanish", "pt": "Portuguese", "it": "Italian", "de": "German"}

// replyLanguage is the language models answer in: the one picked in
// Settings > General, or the macOS language with Match macOS.
func (a *App) replyLanguage() string {
	if l := a.GetSettings().Language; languageNames[l] != "" {
		return l
	}
	a.mu.Lock()
	l := a.sysLang
	a.mu.Unlock()
	if l == "" {
		l = a.SystemLanguage()
		a.mu.Lock()
		a.sysLang = l
		a.mu.Unlock()
	}
	return l
}

// withLanguage tells a chat model to answer in the app's language.
func withLanguage(system, lang string) string {
	name := languageNames[lang]
	if name == "" {
		return system
	}
	line := "Answer in " + name + ", the language the user picked for Owlbright, unless the user asks for another language."
	if strings.TrimSpace(system) == "" {
		return line
	}
	return strings.TrimSpace(system) + "\n\n" + line
}

// pilotLanguageNote is the same for Pilot and Live: what they say to the
// user follows the app's language, while text typed into apps follows the
// task.
func pilotLanguageNote(lang string) string {
	name := languageNames[lang]
	if name == "" {
		return ""
	}
	return "\n\nWrite what you say to the user (summaries, questions, notes, replies) in " + name + ", the language the user picked for Owlbright, unless the user asks for another language. Text you type into apps follows the task and the document, not this rule."
}

// pilotRelaunch closes an idle Pilot helper so it starts again with the new
// language (applyPilot starts it). A helper busy with a task keeps going
// and picks up the language at its next start.
func (a *App) pilotRelaunch() {
	m := &a.pilot
	m.mu.Lock()
	h := m.helper
	if m.running || h == nil {
		m.mu.Unlock()
		return
	}
	m.helper = nil
	m.mu.Unlock()
	h.Close()
}
