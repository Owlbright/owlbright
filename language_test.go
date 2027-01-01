package main

import (
	"strings"
	"testing"
)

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
		"abra o Notes":                        {"Notes", ""},
		"abra o Safari e pesquise o tempo":    {"Safari", "pesquise o tempo"},
		"abra a Calculadora":                  {"Calculadora", ""},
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

func TestNumberCommandsInLanguages(t *testing.T) {
	cases := map[string]numberCmd{
		"affiche les numéros":                    {Kind: "show"},
		"muestra los números":                    {Kind: "show"},
		"mostre os números":                      {Kind: "show"},
		"mostra i numeri":                        {Kind: "show"},
		"zeig die Nummern":                       {Kind: "show"},
		"cache les numéros":                      {Kind: "hide"},
		"nascondi i numeri":                      {Kind: "hide"},
		"blende die Zahlen aus":                  {Kind: "hide"},
		"clique sur 3":                           {Kind: "click", N: 3},
		"clique sur le numéro 12, s'il te plaît": {Kind: "click", N: 12},
		"haz clic en 4":                          {Kind: "click", N: 4},
		"pulsa 7":                                {Kind: "click", N: 7},
		"clique no 5":                            {Kind: "click", N: 5},
		"clicca su 2":                            {Kind: "click", N: 2},
		"klicke auf 9":                           {Kind: "click", N: 9},
		"tape bonjour dans 5":                    {Kind: "type", N: 5, Text: "bonjour"},
		"escribe Hola Mundo en el 7":             {Kind: "type", N: 7, Text: "Hola Mundo"},
		"digite obrigado no 3":                   {Kind: "type", N: 3, Text: "obrigado"},
		"scrivi ciao nel 4":                      {Kind: "type", N: 4, Text: "ciao"},
		"schreib Hallo in 6":                     {Kind: "type", N: 6, Text: "Hallo"},
	}
	for in, want := range cases {
		got, ok := parseNumberCommand(in)
		if !ok || got != want {
			t.Errorf("%q: got %+v %v, want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{"clique sur Enregistrer", "escribe un correo a Juan", "abre Notas y pulsa 3"} {
		if got, ok := parseNumberCommand(in); ok {
			t.Errorf("%q should not parse, got %+v", in, got)
		}
	}
}

func TestMoreInstantInLanguages(t *testing.T) {
	keys := map[string]string{
		"appuie sur entrée":             "return",
		"appuie sur la touche échap":    "escape",
		"tape sur commande t":           "cmd+t",
		"pulsa intro":                   "return",
		"presiona comando mayúsculas t": "cmd+shift+t",
		"aperte a tecla enter":          "return",
		"aperte o enter":                "return",
		"premi invio":                   "return",
		"premi su invio":                "return",
		"drücke die Eingabetaste":       "return",
		"drück Befehl und T":            "cmd+t",
		"appuie sur la flèche du haut":  "up",
	}
	for in, want := range keys {
		act, ok := parseInstant(in)
		if !ok || act.tool != "press_key" || act.args["keys"] != want {
			t.Errorf("%q: %+v %v, want keys %s", in, act, ok, want)
		}
	}
	types := map[string]string{
		"tape Bonjour Luc": "Bonjour Luc",
		"teclea Hola":      "Hola",
		"digite Olá":       "Olá",
		"digita Ciao":      "Ciao",
		"tippe Hallo Welt": "Hallo Welt",
	}
	for in, want := range types {
		act, ok := parseInstant(in)
		if !ok || act.tool != "type_text" || act.args["text"] != want {
			t.Errorf("%q: %+v %v, want text %q", in, act, ok, want)
		}
	}
	clicks := map[string]string{
		"clique": "click", "double-clique": "double", "clic droit": "right",
		"haz clic": "click", "doble clic": "double", "clic derecho": "right",
		"clique aqui": "click", "duplo clique": "double", "clique com o botão direito": "right",
		"clicca qui": "click", "doppio clic": "double", "clic destro": "right",
		"klick": "click", "Doppelklick": "double", "Rechtsklick": "right",
	}
	for in, want := range clicks {
		act, ok := parseInstant(in)
		if !ok || act.click != want {
			t.Errorf("%q: %+v %v, want %s", in, act, ok, want)
		}
	}
	modes := map[string]string{
		"mode arrière-plan": modeBackground, "passe en mode simulation": modeDryRun, "mode guide": modeGuide,
		"modo segundo plano": modeBackground, "cambia a modo control": modeDrive, "modo guía": modeGuide,
		"modo simulação": modeDryRun, "mude para o modo guia": modeGuide,
		"modalità in background": modeBackground, "modalità guida": modeDrive, "modalità indica": modeGuide,
		"Hintergrundmodus": modeBackground, "wechsle in den Probelauf-Modus": modeDryRun, "Zeigen-Modus": modeGuide,
	}
	for in, want := range modes {
		act, ok := parseInstant(in)
		if !ok || !act.setMode || act.mode != want {
			t.Errorf("%q: %+v %v, want %s", in, act, ok, want)
		}
	}
	for _, in := range []string{"écris un mail à Luc", "escribe la lista de la compra", "tape sur le bouton Envoyer", "abra o Safari e pesquise o tempo"} {
		if act, ok := parseInstant(in); ok {
			t.Errorf("%q should go to the model, got %+v", in, act)
		}
	}
}

func TestWorkflowInLanguages(t *testing.T) {
	list := []PilotWorkflow{{ID: "1", Name: "facture"}, {ID: "2", Name: "Bericht"}}
	cases := map[string][2]string{
		"lance le workflow facture avec client = Acme":           {"1", "acme"},
		"ejecuta el flujo de trabajo facture con client es Acme": {"1", "acme"},
		"executa o fluxo facture com client é Acme":              {"1", "acme"},
		"esegui il flusso di lavoro facture con client è Acme":   {"1", "acme"},
		"führe den Workflow Bericht mit client = Acme aus":       {"2", "acme"},
		"starte den Workflow Bericht":                            {"2", ""},
	}
	for in, want := range cases {
		wf, vals, ok := matchWorkflow(in, list)
		if !ok || wf.ID != want[0] || strings.ToLower(vals["client"]) != want[1] {
			t.Errorf("%q: %+v %v %v", in, wf, vals, ok)
		}
	}
}

// TestDocsVoiceExamples checks the commands the website's docs give as
// examples in each language.
func TestDocsVoiceExamples(t *testing.T) {
	number := []string{
		"affiche les numéros", "clique sur 3", "tape bonjour dans 5",
		"muestra los números", "haz clic en 3", "escribe hola en 5",
		"mostre os números", "clique no 3", "digite olá no 5",
		"mostra i numeri", "clicca su 3", "scrivi ciao nel 5",
		"zeig die Nummern", "klicke auf 3", "schreib Hallo in 5",
	}
	for _, in := range number {
		if _, ok := parseNumberCommand(in); !ok {
			t.Errorf("number command %q", in)
		}
	}
	instant := []string{
		"appuie sur commande T", "tape bonjour", "clique", "double-clique", "clic droit", "mode arrière-plan",
		"pulsa comando T", "teclea hola", "haz clic", "doble clic", "clic derecho", "modo segundo plano",
		"aperte comando T", "digite olá", "clique", "duplo clique", "clique com o botão direito", "modo segundo plano",
		"premi comando T", "digita ciao", "clicca", "doppio clic", "clic destro", "modalità in background",
		"drücke Befehl T", "tippe Hallo", "klick", "Doppelklick", "Rechtsklick", "Hintergrundmodus",
	}
	for _, in := range instant {
		if act, ok := parseInstant(in); !ok {
			t.Errorf("instant %q", in)
		} else if act.tool == "press_key" && act.args["keys"] != "cmd+t" {
			t.Errorf("instant %q: keys %v", in, act.args["keys"])
		}
	}
	for _, in := range []string{"ouvre Safari", "abre Safari", "abra o Safari", "apri Safari", "öffne Safari"} {
		if target, _, _, ok := quickOpen(in); !ok || target != "Safari" {
			t.Errorf("quick open %q: %q", in, target)
		}
	}
	list := []PilotWorkflow{{ID: "1", Name: "rapport hebdo"}, {ID: "2", Name: "informe semanal"}, {ID: "3", Name: "relatório semanal"}, {ID: "4", Name: "report settimanale"}, {ID: "5", Name: "Wochenbericht"}}
	wf := map[string]string{
		"lance le workflow rapport hebdo avec semaine = 12":      "semaine",
		"ejecuta el flujo informe semanal con semana = 12":       "semana",
		"executa o fluxo relatório semanal com semana = 12":      "semana",
		"esegui il flusso report settimanale con settimana = 12": "settimana",
		"starte den Workflow Wochenbericht mit Woche = 12":       "woche",
	}
	for in, key := range wf {
		if _, vals, ok := matchWorkflow(in, list); !ok || vals[key] != "12" {
			t.Errorf("workflow %q: %v %v", in, vals, ok)
		}
	}
}
