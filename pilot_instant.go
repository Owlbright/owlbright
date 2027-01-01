package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Instant commands: short requests like "scroll down", "next tab" or
// "press cmd+t" run at once, with no model call, through the same safety
// checks as every other action. Anything else goes to the model.
//
// Phrases are grouped by language so more can be added; each rule turns a
// match into a Pilot tool call.

type instantAction struct {
	tool    string
	args    map[string]any
	click   string // "click", "double" or "right": a click where the pointer is
	mode    string // the mode to switch to, with setMode
	setMode bool
	more    bool   // repeat the last scroll
	scale   string // for more: "little", "lot" or ""
}

type instantRule struct {
	re    *regexp.Regexp
	build func(m []string) (instantAction, bool)
}

func keysRule(pattern, keys string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func([]string) (instantAction, bool) {
		return instantAction{tool: "press_key", args: map[string]any{"keys": keys}}, true
	}}
}

// scrollAmount turns "a bit" or "a lot" into lines.
func scrollAmount(s string) int {
	switch {
	case strings.Contains(s, "lot") || strings.Contains(s, "way") || strings.Contains(s, "page"):
		return 15
	case strings.Contains(s, "bit") || strings.Contains(s, "little") || strings.Contains(s, "tad"):
		return 3
	}
	return 6
}

// scrollRule is a spoken scroll in one direction.
func scrollRule(pattern, dir string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func([]string) (instantAction, bool) {
		return instantAction{tool: "scroll", args: map[string]any{"direction": dir, "amount": 6}}, true
	}}
}

// moreRule is "a bit more" in another language.
func moreRule(pattern string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func([]string) (instantAction, bool) {
		return instantAction{more: true}, true
	}}
}

// pressRule is "press <keys>" in another language.
func pressRule(pattern string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `) (.+)$`), func(m []string) (instantAction, bool) {
		k, ok := spokenKeys(m[1])
		if !ok {
			return instantAction{}, false
		}
		return instantAction{tool: "press_key", args: map[string]any{"keys": k}}, true
	}}
}

// typeRule is "type <text>" in another language. The verbs used are the
// ones that only mean typing ("tape", "digita"), so "écris un mail à Luc"
// still goes to the model.
func typeRule(pattern string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `) (.+)$`), func(m []string) (instantAction, bool) {
		if strings.HasPrefix(m[1], "sur ") || strings.HasPrefix(m[1], "auf ") {
			return instantAction{}, false // "tape sur ..." with no key after it
		}
		t := strings.Trim(m[1], `"'“”‘’«» `)
		if t == "" {
			return instantAction{}, false
		}
		return instantAction{tool: "type_text", args: map[string]any{"text": t}}, true
	}}
}

// clickRule is a click where the pointer is; the first group says which.
func clickRule(pattern string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func(m []string) (instantAction, bool) {
		w := m[1]
		switch {
		case strings.Contains(w, "doub") || strings.Contains(w, "dobl") || strings.Contains(w, "dupl") || strings.Contains(w, "doppi") || strings.Contains(w, "doppel"):
			return instantAction{click: "double"}, true
		case strings.Contains(w, "droit") || strings.Contains(w, "derech") || strings.Contains(w, "direit") || strings.Contains(w, "destr") || strings.Contains(w, "recht"):
			return instantAction{click: "right"}, true
		}
		return instantAction{click: "click"}, true
	}}
}

// modeRule switches mode by the mode's name in the bar for that language.
func modeRule(pattern string, names map[string]string) instantRule {
	return instantRule{regexp.MustCompile(`^(?:` + pattern + `)$`), func(m []string) (instantAction, bool) {
		mode, ok := names[m[1]]
		if !ok {
			return instantAction{}, false
		}
		return instantAction{mode: mode, setMode: true}, true
	}}
}

var instantPhrases = map[string][]instantRule{
	"fr": {
		scrollRule(`(?:fais )?défile(?:r)? vers le bas|descends|plus bas`, "down"),
		scrollRule(`(?:fais )?défile(?:r)? vers le haut|monte|remonte|plus haut`, "up"),
		moreRule(`encore|(?:un peu )?plus|continue`),
		keysRule(`onglet suivant`, "ctrl+tab"),
		keysRule(`onglet précédent`, "ctrl+shift+tab"),
		keysRule(`(?:ouvre un )?nouvel onglet`, "cmd+t"),
		keysRule(`ferme(?:r)? (?:l'|cet |l’)?onglet`, "cmd+w"),
		keysRule(`(?:page )?précédente|retour|reviens en arrière`, "cmd+["),
		keysRule(`(?:page )?suivante|avance`, "cmd+]"),
		keysRule(`recharge(?:r)?(?: la page)?|actualise(?:r)?(?: la page)?`, "cmd+r"),
		keysRule(`copie(?:r)?(?: ça)?`, "cmd+c"),
		keysRule(`colle(?:r)?(?: ça)?`, "cmd+v"),
		keysRule(`annule ça|défais|défaire`, "cmd+z"),
		keysRule(`(?:sélectionne|tout sélectionner|sélectionne tout)`, "cmd+a"),
		keysRule(`zoome|agrandis|zoom avant`, "cmd+="),
		keysRule(`dézoome|réduis|zoom arrière`, "cmd+-"),
		pressRule(`appuie sur|appuyer sur|tape sur|presse`),
		typeRule(`tape|taper`),
		clickRule(`(double[- ]?clique?|clic droit|clique droit|clique|clic)(?: (?:ici|là|dessus))?`),
		modeRule(`(?:(?:passe|passer|bascule|mets-toi) en )?mode (pilotage|arrière-plan|arrière plan|simulation|guide)`,
			map[string]string{"pilotage": modeDrive, "arrière-plan": modeBackground, "arrière plan": modeBackground, "simulation": modeDryRun, "guide": modeGuide}),
	},
	"es": {
		scrollRule(`(?:desplázate |desplaza )?hacia abajo|baja(?: más)?`, "down"),
		scrollRule(`(?:desplázate |desplaza )?hacia arriba|sube(?: más)?`, "up"),
		moreRule(`más|un poco más|sigue`),
		keysRule(`(?:pestaña siguiente|siguiente pestaña)`, "ctrl+tab"),
		keysRule(`(?:pestaña anterior|anterior pestaña)`, "ctrl+shift+tab"),
		keysRule(`(?:abre una )?nueva pestaña`, "cmd+t"),
		keysRule(`cierra (?:la |esta )?pestaña`, "cmd+w"),
		keysRule(`atrás|vuelve(?: atrás)?|regresa`, "cmd+["),
		keysRule(`adelante`, "cmd+]"),
		keysRule(`recarga(?: la página)?|actualiza(?: la página)?`, "cmd+r"),
		keysRule(`copia(?: eso)?`, "cmd+c"),
		keysRule(`pega(?: eso)?`, "cmd+v"),
		keysRule(`deshaz(?: eso)?|deshacer`, "cmd+z"),
		keysRule(`selecciona todo|seleccionar todo`, "cmd+a"),
		keysRule(`acerca|amplía|zoom más`, "cmd+="),
		keysRule(`aleja|reduce|zoom menos`, "cmd+-"),
		pressRule(`pulsa|presiona|oprime|aprieta`),
		typeRule(`teclea`),
		clickRule(`(?:haz |da |dale )?(doble clic|clic derecho|clic)(?: (?:aquí|ahí|allí))?`),
		modeRule(`(?:(?:cambia|pasa|ponte) (?:a |en )?)?modo (control|segundo plano|simulación|guía)`,
			map[string]string{"control": modeDrive, "segundo plano": modeBackground, "simulación": modeDryRun, "guía": modeGuide}),
	},
	"pt": {
		scrollRule(`(?:rola |role )?para baixo|desce|desça`, "down"),
		scrollRule(`(?:rola |role )?para cima|sobe|suba`, "up"),
		moreRule(`mais|um pouco mais|continua`),
		keysRule(`próxima aba`, "ctrl+tab"),
		keysRule(`aba anterior`, "ctrl+shift+tab"),
		keysRule(`(?:abre uma |abra uma )?nova aba`, "cmd+t"),
		keysRule(`fech(?:a|e) (?:a |esta )?aba`, "cmd+w"),
		keysRule(`volta(?:r)?|volte`, "cmd+["),
		keysRule(`avança(?:r)?|avance`, "cmd+]"),
		keysRule(`recarrega(?:r)?(?: a página)?|atualiza(?:r)?(?: a página)?`, "cmd+r"),
		keysRule(`copia(?:r)?(?: isso)?|copie(?: isso)?`, "cmd+c"),
		keysRule(`cola(?:r)?(?: isso)?|cole(?: isso)?`, "cmd+v"),
		keysRule(`desfaz(?:er)?|desfaça`, "cmd+z"),
		keysRule(`seleciona(?:r)? tudo|selecione tudo`, "cmd+a"),
		keysRule(`aumenta(?:r)? o zoom|aproxima`, "cmd+="),
		keysRule(`diminui(?:r)? o zoom|afasta`, "cmd+-"),
		pressRule(`aperte|aperta|pressione|pressiona|tecle`),
		typeRule(`digite|digita`),
		clickRule(`(clique duplo|duplo clique|clique com o botão direito|clique|clica)(?: (?:aqui|aí|ali))?`),
		modeRule(`(?:(?:muda|mude|passa|passe|vai|vá) para o )?modo (controle|segundo plano|simulação|guia)`,
			map[string]string{"controle": modeDrive, "segundo plano": modeBackground, "simulação": modeDryRun, "guia": modeGuide}),
	},
	"it": {
		scrollRule(`scorri (?:in )?giù|scendi|più giù`, "down"),
		scrollRule(`scorri (?:in )?su|sali|più su`, "up"),
		moreRule(`ancora|(?:un po' )?di più|continua`),
		keysRule(`(?:scheda successiva|prossima scheda)`, "ctrl+tab"),
		keysRule(`scheda precedente`, "ctrl+shift+tab"),
		keysRule(`(?:apri una )?nuova scheda`, "cmd+t"),
		keysRule(`chiudi (?:la |questa )?scheda`, "cmd+w"),
		keysRule(`indietro|torna indietro`, "cmd+["),
		keysRule(`avanti`, "cmd+]"),
		keysRule(`ricarica(?: la pagina)?|aggiorna(?: la pagina)?`, "cmd+r"),
		keysRule(`copia(?:lo)?`, "cmd+c"),
		keysRule(`incolla(?:lo)?`, "cmd+v"),
		keysRule(`annulla(?: l'ultima)?|annullalo`, "cmd+z"),
		keysRule(`seleziona tutto`, "cmd+a"),
		keysRule(`ingrandisci|zoom avanti`, "cmd+="),
		keysRule(`rimpicciolisci|zoom indietro`, "cmd+-"),
		pressRule(`premi|schiaccia`),
		typeRule(`digita`),
		clickRule(`(doppio clic|doppio click|clic destro|click destro|clicca|fai clic)(?: (?:qui|qua|lì|là))?`),
		modeRule(`(?:(?:passa|passare|vai) (?:alla |in )?)?modalità (guida|in background|background|simulazione|indica)`,
			map[string]string{"guida": modeDrive, "in background": modeBackground, "background": modeBackground, "simulazione": modeDryRun, "indica": modeGuide}),
	},
	"de": {
		scrollRule(`(?:nach unten scrollen|scroll(?:e)? (?:nach )?unten|runter(?:scrollen)?|weiter unten)`, "down"),
		scrollRule(`(?:nach oben scrollen|scroll(?:e)? (?:nach )?oben|hoch(?:scrollen)?|weiter oben)`, "up"),
		moreRule(`mehr|noch (?:ein bisschen|etwas)(?: mehr)?|weiter`),
		keysRule(`nächster tab`, "ctrl+tab"),
		keysRule(`vorheriger tab`, "ctrl+shift+tab"),
		keysRule(`neuer tab|(?:öffne einen )?neuen tab`, "cmd+t"),
		keysRule(`(?:schließ(?:e)?|schliess(?:e)?) (?:den |diesen )?tab`, "cmd+w"),
		keysRule(`zurück|geh zurück`, "cmd+["),
		keysRule(`vorwärts`, "cmd+]"),
		keysRule(`neu laden|aktualisier(?:en|e)?(?: die seite)?`, "cmd+r"),
		keysRule(`kopier(?:en|e)?(?: das)?`, "cmd+c"),
		keysRule(`einfügen|füg(?:e)? (?:das |es )?ein`, "cmd+v"),
		keysRule(`rückgängig(?: machen)?`, "cmd+z"),
		keysRule(`alles auswählen|alle auswählen`, "cmd+a"),
		keysRule(`vergrößern|reinzoomen`, "cmd+="),
		keysRule(`verkleinern|rauszoomen`, "cmd+-"),
		pressRule(`drück|drücke|drücken`),
		typeRule(`tippe|tipp`),
		clickRule(`(doppelklick|rechtsklick|klick|klicke|klicken)(?: (?:hier|da|dort|drauf))?`),
		modeRule(`(?:(?:wechsle|wechsel|schalte|geh) (?:in den |zum |auf )?)?(steuern|hintergrund|probelauf|zeigen)[- ]?modus`,
			map[string]string{"steuern": modeDrive, "hintergrund": modeBackground, "probelauf": modeDryRun, "zeigen": modeGuide}),
	},
	"en": {
		{regexp.MustCompile(`^scroll (up|down|left|right)(?: (a (?:little )?bit|a little|a lot|a tad|way|a page|more))?$`), func(m []string) (instantAction, bool) {
			return instantAction{tool: "scroll", args: map[string]any{"direction": m[1], "amount": scrollAmount(m[2])}}, true
		}},
		{regexp.MustCompile(`^(?:(?:a )?(little|bit|lot)(?: bit)? more|(?:some )?more|again|keep (?:going|scrolling)|a (?:little|bit) (?:further|more)|further)$`), func(m []string) (instantAction, bool) {
			return instantAction{more: true, scale: m[1]}, true
		}},
		keysRule(`(?:go to the )?next tab|tab (?:right|forward)`, "ctrl+tab"),
		keysRule(`(?:go to the )?(?:previous|prev|last) tab|tab (?:left|back)`, "ctrl+shift+tab"),
		keysRule(`(?:open (?:a )?)?new tab`, "cmd+t"),
		keysRule(`close (?:the |this )?tab`, "cmd+w"),
		keysRule(`(?:reopen|restore) (?:the )?(?:closed |last )?tab`, "cmd+shift+t"),
		keysRule(`zoom in|bigger|make it bigger`, "cmd+="),
		keysRule(`zoom out|smaller|make it smaller`, "cmd+-"),
		keysRule(`(?:reset zoom|actual size)`, "cmd+0"),
		keysRule(`(?:go )?back|go back a page`, "cmd+["),
		keysRule(`(?:go )?forward`, "cmd+]"),
		keysRule(`reload|refresh|reload (?:the )?page|refresh (?:the )?page`, "cmd+r"),
		keysRule(`copy(?: (?:it|that|this))?`, "cmd+c"),
		keysRule(`paste(?: (?:it|that|this))?`, "cmd+v"),
		keysRule(`cut(?: (?:it|that|this))?`, "cmd+x"),
		keysRule(`undo(?: (?:it|that))?`, "cmd+z"),
		keysRule(`redo(?: (?:it|that))?`, "cmd+shift+z"),
		keysRule(`select all`, "cmd+a"),
		keysRule(`(?:scroll to (?:the )?top|go to (?:the )?top)`, "cmd+up"),
		keysRule(`(?:scroll to (?:the )?bottom|go to (?:the )?bottom)`, "cmd+down"),
		{regexp.MustCompile(`^(?:press|hit) (.+)$`), func(m []string) (instantAction, bool) {
			k, ok := spokenKeys(m[1])
			if !ok {
				return instantAction{}, false
			}
			return instantAction{tool: "press_key", args: map[string]any{"keys": k}}, true
		}},
		{regexp.MustCompile(`^type (.+)$`), func(m []string) (instantAction, bool) {
			t := strings.Trim(m[1], `"'“”‘’`)
			if t == "" {
				return instantAction{}, false
			}
			return instantAction{tool: "type_text", args: map[string]any{"text": t}}, true
		}},
		{regexp.MustCompile(`^(left |double |right )?click(?: (?:here|there|it))?$`), func(m []string) (instantAction, bool) {
			switch strings.TrimSpace(m[1]) {
			case "double":
				return instantAction{click: "double"}, true
			case "right":
				return instantAction{click: "right"}, true
			}
			return instantAction{click: "click"}, true
		}},
		{regexp.MustCompile(`^(?:switch to |use |go to |turn on )?(drive|background|dry[ -]?run|guide) mode$`), func(m []string) (instantAction, bool) {
			return instantAction{mode: normalizePilotMode(m[1]), setMode: true}, true
		}},
	},
}

// typeRaw keeps the case of the text after "type".
var typeRaw = regexp.MustCompile(`(?i)^\s*(?:(?:please|por favor|per favore|bitte)\s+)?(?:type|tape|taper|teclea|digite|digita|tippe|tipp)\s+(.+?)\s*$`)

var politeRe = regexp.MustCompile(`^(?:please |can you |could you |ok |okay |now |and |then |s'il te plaît |s’il te plaît |por favor |per favore |bitte )+|(?: please| now| for me|,? s'il te plaît|,? s’il te plaît|,? s'il vous plaît|,? s’il vous plaît|,? por favor|,? per favore|,? bitte)+$`)

// parseInstant matches text against the instant phrases.
func parseInstant(text string) (instantAction, bool) {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.TrimRight(s, ".!?")
	s = strings.Join(strings.Fields(s), " ")
	for i := 0; i < 3; i++ {
		s = strings.TrimSpace(politeRe.ReplaceAllString(s, ""))
	}
	if s == "" || len(s) > 80 {
		return instantAction{}, false
	}
	for _, lang := range []string{"en", "fr", "es", "pt", "it", "de"} {
		for _, r := range instantPhrases[lang] {
			if m := r.re.FindStringSubmatch(s); m != nil {
				act, ok := r.build(m)
				if !ok {
					continue
				}
				if act.tool == "type_text" {
					if m := typeRaw.FindStringSubmatch(strings.TrimRight(strings.TrimSpace(text), ".!?")); m != nil {
						act.args["text"] = strings.Trim(m[1], `"'“”‘’«» `)
					}
				}
				return act, true
			}
		}
	}
	return instantAction{}, false
}

var spokenKeyWords = map[string]string{
	"command": "cmd", "cmd": "cmd", "control": "ctrl", "ctrl": "ctrl", "option": "alt", "alt": "alt", "opt": "alt",
	"shift": "shift", "enter": "return", "return": "return", "escape": "escape", "esc": "escape", "tab": "tab",
	"space": "space", "spacebar": "space", "delete": "delete", "backspace": "delete", "up": "up", "down": "down",
	"left": "left", "right": "right", "home": "home", "end": "end", "page up": "pageup", "page down": "pagedown",
	"fn": "fn", "plus": "=", "minus": "-",
	// French, Spanish, Portuguese, Italian and German names for the same keys.
	"commande": "cmd", "contrôle": "ctrl", "majuscule": "shift", "maj": "shift", "entrée": "return", "échap": "escape",
	"échappement": "escape", "espace": "space", "tabulation": "tab", "effacer": "delete", "supprimer": "delete",
	"haut": "up", "bas": "down", "gauche": "left", "droite": "right",
	"comando": "cmd", "mayúsculas": "shift", "mayús": "shift", "opción": "alt", "intro": "return",
	"escapar": "escape", "espacio": "space", "tabulador": "tab", "borrar": "delete", "suprimir": "delete",
	"arriba": "up", "abajo": "down", "izquierda": "left", "derecha": "right",
	"controle": "ctrl", "opção": "alt", "espaço": "space", "apagar": "delete", "cima": "up", "baixo": "down", "esquerda": "left", "direita": "right",
	"controllo": "ctrl", "maiusc": "shift", "maiuscolo": "shift", "opzione": "alt", "invio": "return", "spazio": "space",
	"cancella": "delete", "alto": "up", "basso": "down", "giù": "down", "sinistra": "left", "destra": "right",
	"befehl": "cmd", "befehlstaste": "cmd", "umschalt": "shift", "umschalttaste": "shift", "wahltaste": "alt",
	"eingabe": "return", "eingabetaste": "return", "leertaste": "space", "tabulator": "tab", "löschen": "delete",
	"rückschritt": "delete", "hoch": "up", "runter": "down", "oben": "up", "unten": "down", "links": "left", "rechts": "right",
}

// keyFiller are words around key names that mean nothing on their own
// ("the key", "la touche", "die Taste", "la flèche du haut").
var keyFiller = map[string]bool{
	"the": true, "key": true, "keys": true, "arrow": true,
	"la": true, "le": true, "les": true, "touche": true, "touches": true, "flèche": true, "du": true, "de": true, "vers": true,
	"el": true, "los": true, "tecla": true, "teclas": true, "flecha": true, "hacia": true, "del": true,
	"seta": true, "para": true, "do": true, "da": true,
	"il": true, "lo": true, "tasto": true, "tasti": true, "freccia": true, "di": true, "verso": true, "su": true, "in": true,
	"die": true, "der": true, "den": true, "taste": true, "tasten": true, "pfeil": true, "pfeiltaste": true, "nach": true,
}

// spokenKeys turns "command t" or "cmd+shift+t" into a key combo.
func spokenKeys(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "page up", "pageup")
	s = strings.ReplaceAll(s, "page down", "pagedown")
	s = strings.NewReplacer("+", " ", "-", " ", " and ", " ", " et ", " ", " und ", " ").Replace(s)
	var parts []string
	words := strings.Fields(s)
	// A one-letter article in front ("aperte a tecla enter", "o enter") is
	// not the letter key.
	if len(words) > 1 && (words[0] == "a" || words[0] == "o") {
		words = words[1:]
	}
	for _, w := range words {
		if keyFiller[w] {
			continue
		}
		if k, ok := spokenKeyWords[w]; ok {
			parts = append(parts, k)
			continue
		}
		if w == "pageup" || w == "pagedown" || len([]rune(w)) == 1 || (len(w) <= 3 && w[0] == 'f' && w[1] >= '1' && w[1] <= '9') {
			parts = append(parts, w)
			continue
		}
		return "", false
	}
	if len(parts) == 0 || len(parts) > 4 {
		return "", false
	}
	return strings.Join(parts, "+"), true
}

// instantScroll remembers the last scroll for "a little more", across tasks.
var instantScroll struct {
	sync.Mutex
	dir string
	amt int
	at  time.Time
}

// tryInstant runs an instant command. ok is false when the text isn't one,
// so the model gets the task.
func (g *pilotAgent) tryInstant(ctx context.Context, task string) (string, bool, error) {
	if g.show {
		return "", false, nil
	}
	act, ok := parseInstant(task)
	if !ok {
		return "", false, nil
	}
	t0 := time.Now()
	if act.setMode {
		if g.setMode == nil {
			return "", false, nil
		}
		if err := g.setMode(act.mode); err != nil {
			return "", true, err
		}
		g.emit("step", "switch to "+modeName(act.mode)+" mode", 1, "mode")
		return "Pilot is in " + modeName(act.mode) + " mode now.", true, nil
	}
	if act.more {
		instantScroll.Lock()
		dir, amt, at := instantScroll.dir, instantScroll.amt, instantScroll.at
		instantScroll.Unlock()
		if dir == "" || time.Since(at) > 15*time.Second {
			return "", false, nil // nothing to repeat: let the model read it
		}
		switch act.scale {
		case "little", "bit":
			amt = 3
		case "lot":
			amt = 15
		}
		act.tool, act.args = "scroll", map[string]any{"direction": dir, "amount": amt}
	}
	obsStart := time.Now()
	if _, err := g.observe(ctx); err != nil {
		if ctx.Err() != nil {
			return "", true, errPilotStopped
		}
		return "", false, nil
	}
	obsMs := time.Since(obsStart).Milliseconds()
	g.lastModelMs = 0
	var res string
	var okAct bool
	var err error
	tool := act.tool
	if act.click != "" {
		tool = "click_here"
		res, okAct, err = g.clickHere(ctx, act.click)
	} else {
		raw, _ := json.Marshal(act.args)
		var fin bool
		res, fin, _, okAct, err = g.act(ctx, 1, oaToolCall{ID: "instant", Type: "function", Function: oaFunction{Name: act.tool, Arguments: string(raw)}})
		_ = fin
	}
	if err != nil {
		return "", true, err
	}
	ms := time.Since(t0).Milliseconds()
	if g.stepClock != nil {
		g.stepClock(PilotClock{Step: 1, Instant: true, ObserveMs: obsMs, ActionMs: obsMs, DoneMs: ms, Tools: []string{tool}})
	}
	if act.tool == "scroll" && okAct {
		instantScroll.Lock()
		instantScroll.dir, _ = act.args["direction"].(string)
		instantScroll.amt, _ = act.args["amount"].(int)
		instantScroll.at = time.Now()
		instantScroll.Unlock()
	}
	g.emit("status", fmt.Sprintf("Done in %d ms, no model needed.", ms), 1, tool)
	if !okAct {
		return strings.TrimSpace(res), true, nil
	}
	if strings.HasPrefix(res, "Dry run:") {
		return g.dryRunSummary("Dry run of an instant command."), true, nil
	}
	if res == "" || res == "Done." {
		return "Done: " + g.lastDescOr(tool) + ".", true, nil
	}
	return res, true, nil
}

func (g *pilotAgent) lastDescOr(tool string) string {
	if g.lastDesc != "" {
		return g.lastDesc
	}
	return tool
}

// clickHere clicks where the pointer is, after the same checks as a click.
func (g *pilotAgent) clickHere(ctx context.Context, kind string) (string, bool, error) {
	desc := map[string]string{"click": "click", "double": "double-click", "right": "right-click"}[kind]
	g.lastDesc = desc + " where the pointer is"
	g.emit("step", g.lastDesc, 1, "click_here")
	if g.mode == modeBackground {
		return "Not done: in background mode Pilot doesn't click with the pointer.", false, nil
	}
	raw, err := g.io.Call(ctx, "pointer", nil)
	if err != nil {
		return "Couldn't find the pointer: " + err.Error(), false, nil
	}
	var p struct{ X, Y float64 }
	_ = json.Unmarshal(raw, &p)
	label := ""
	if raw, err := g.io.Call(ctx, "elementAt", map[string]any{"x": p.X, "y": p.Y}); err == nil {
		var n struct{ Label, Help, Value string }
		_ = json.Unmarshal(raw, &n)
		label = strings.TrimSpace(n.Label + " " + n.Help)
	}
	if g.tree != nil && g.never(g.tree.App, g.tree.BundleID) {
		return fmt.Sprintf("Pilot doesn't work in %s: it's on your never-touch list.", g.tree.App), false, nil
	}
	if g.tree != nil {
		for _, pr := range g.tree.Prompts {
			if permissionPrompts[pr] || securityApp(pr, "") {
				return "Not done: a system or security prompt is on screen. Pilot never clicks those.", false, nil
			}
		}
		if securityApp(g.tree.App, g.tree.BundleID) {
			return securityRefusal, false, nil
		}
	}
	if humanCheckRe.MatchString(label) {
		return "Not done: that's a \"verify you are human\" check. Pilot never solves those.", false, nil
	}
	if g.mode == modeDryRun {
		_, _ = g.io.Call(ctx, "ui.mark", map[string]any{"x": p.X, "y": p.Y, "kind": "point", "label": "Would " + desc})
		_ = sleepCtx(ctx, 700*time.Millisecond)
		_, _ = g.io.Call(context.Background(), "ui.clearMark", nil)
		g.planned = append(g.planned, g.lastDesc)
		return "Dry run: not done.", true, nil
	}
	risky := (label != "" && riskyWords.MatchString(label)) || g.sensitive() || g.cfg.AskBefore == "every" || (g.tree != nil && len(g.tree.Prompts) > 0)
	if risky && !g.allowApps[strings.ToLower(g.frontApp())] {
		q := "Allow: " + desc
		if label != "" {
			q += " “" + clipText(label, 50) + "”"
		}
		q += "?"
		g.emit("ask", q, 1, "click_here")
		ans, err := g.approve(ctx, q, g.frontApp())
		if err != nil || ans == "stop" {
			return "", false, errPilotStopped
		}
		if ans != "allow" && ans != "allow_app" && ans != "allow_all" {
			return "Not done: you said no.", false, nil
		}
	}
	args := map[string]any{"x": p.X, "y": p.Y}
	switch kind {
	case "double":
		args["count"] = 2
	case "right":
		args["button"] = "right"
	}
	if _, err := g.io.Call(ctx, "click", args); err != nil {
		return "That didn't work: " + err.Error(), false, nil
	}
	return "Done.", true, nil
}
