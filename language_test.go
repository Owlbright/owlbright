package main

import "testing"

func TestPickLanguage(t *testing.T) {
	cases := map[string]string{
		"(\n    \"fr-FR\",\n    \"en-US\"\n)\n": "fr",
		"(\n    \"ja-JP\",\n    \"de-DE\"\n)\n": "de",
		"(\n    \"pt-BR\"\n)\n":                 "pt",
		"(\n    \"zh-Hans-CN\"\n)\n":            "en",
		"":                                      "en",
	}
	for in, want := range cases {
		if got := pickLanguage(in); got != want {
			t.Errorf("%q: got %s, want %s", in, got, want)
		}
	}
}

func TestVoiceFor(t *testing.T) {
	voices := parseVoices("Amélie              fr_CA    # Bonjour\nEddy (French (France)) fr_FR    # Bonjour\nAnna                de_DE    # Hallo\nSamantha            en_US    # Hello\n")
	if got := voiceFor(voices, "fr"); got != "Eddy (French (France)) (fr_FR)" {
		t.Fatalf("fr: %q", got)
	}
	if got := voiceFor(voices, "de"); got != "Anna (de_DE)" {
		t.Fatalf("de: %q", got)
	}
	if voiceSpeaks("Samantha (en_US)", "fr") || !voiceSpeaks("Anna (de_DE)", "de") || voiceSpeaks("Kokoro Heart (American, female)", "fr") {
		t.Fatal("voiceSpeaks")
	}
	if got := withLanguage("Be brief.", "fr"); got != "Be brief.\n\nAnswer in French, the language the user picked for Owlbright, unless the user asks for another language." {
		t.Fatalf("withLanguage: %q", got)
	}
}

func TestSpokenAnswersInLanguages(t *testing.T) {
	yes := []string{"oui", "Oui, vas-y", "sí", "Sim", "sì", "ja", "d'accord.", "va bene"}
	no := []string{"non", "No, salta", "não", "nein", "überspringen"}
	stop := []string{"arrête", "Para.", "pare", "basta", "stopp", "hör auf"}
	all := []string{"oui à tout", "permitir todo", "alles erlauben", "sì a tutto"}
	for _, s := range yes {
		if !yesRe.MatchString(s) {
			t.Errorf("yes: %q", s)
		}
	}
	for _, s := range no {
		if !noRe.MatchString(s) || yesRe.MatchString(s) {
			t.Errorf("no: %q", s)
		}
	}
	for _, s := range stop {
		if !stopRe.MatchString(s) {
			t.Errorf("stop: %q", s)
		}
	}
	for _, s := range all {
		if !allRe.MatchString(s) {
			t.Errorf("all: %q", s)
		}
	}
	for _, s := range []string{"los archivos de ayer", "mach das nicht", "si puedes, abre Notas", "para el lunes que viene"} {
		if yesRe.MatchString(s) || stopRe.MatchString(s) {
			t.Errorf("not an answer: %q", s)
		}
	}
}

func TestQuickOpenInLanguages(t *testing.T) {
	cases := map[string][2]string{
		"ouvre Chrome et cherche des tacos":   {"Chrome", "cherche des tacos"},
		"abre Safari y busca el tiempo":       {"Safari", "busca el tiempo"},
		"abra o Notes":                        {"o Notes", ""},
		"apri Mail e scrivi a Luca":           {"Mail", "scrivi a Luca"},
		"öffne die Notizen und schreib Milch": {"Notizen", "schreib Milch"},
		"ouvre l'App Store":                   {"App Store", ""},
	}
	for in, want := range cases {
		target, rest, _, ok := quickOpen(in)
		if !ok || target != want[0] || rest != want[1] {
			t.Errorf("%q: got %q / %q (%v)", in, target, rest, ok)
		}
	}
}

func TestInstantInLanguages(t *testing.T) {
	cases := map[string]string{
		"défile vers le bas": "scroll", "nouvel onglet": "press_key", "baja": "scroll", "cierra la pestaña": "press_key",
		"para baixo": "scroll", "nova aba": "press_key", "scorri giù": "scroll", "chiudi la scheda": "press_key",
		"runter": "scroll", "neuer Tab": "press_key", "Alles auswählen": "press_key",
	}
	for in, tool := range cases {
		act, ok := parseInstant(in)
		if !ok || act.tool != tool {
			t.Errorf("%q: %+v %v", in, act, ok)
		}
	}
	if _, ok := parseInstant("abre Notas y escribe la lista"); ok {
		t.Error("a task was taken as an instant command")
	}
}
