package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Numbered controls. "show numbers" puts a small numbered badge on every
// control in the app in front (the same numbers the model uses). Then
// "click 3" or "type hello into 5" act on one without asking the model.
// The action goes through the same checks as the model's own (password
// fields, the never-touch list, privacy, approvals for risky steps).

// numberCmd is a parsed number command.
type numberCmd struct {
	Kind string // show | hide | click | type
	N    int
	Text string
}

// The same commands work in French, Spanish, Portuguese, Italian and German
// ("affiche les numéros", "clique sur 3", "escribe hola en 5").
var (
	numShowRe = regexp.MustCompile(`(?i)^(?:please\s+)?(?:(?:show|label|display)\s+(?:the\s+)?(?:numbers|number labels|numbered controls)(?:\s+on\s+(?:the\s+)?(?:screen|controls))?` +
		`|(?:affiche|afficher|montre|montrer)\s+(?:les\s+)?numéros` +
		`|(?:muestra|mostrar|enseña)\s+(?:los\s+)?números` +
		`|(?:mostra|mostre|mostrar|exibe|exiba)\s+(?:os\s+)?números` +
		`|(?:mostra|mostrare|visualizza)\s+(?:i\s+)?numeri` +
		`|(?:zeig|zeige|zeigen)\s+(?:die\s+)?(?:nummern|zahlen)(?:\s+an)?)$`)
	numHideRe = regexp.MustCompile(`(?i)^(?:please\s+)?(?:(?:hide|clear|remove)\s+(?:the\s+)?numbers` +
		`|(?:cache|masque|enlève|efface)\s+(?:les\s+)?numéros` +
		`|(?:oculta|esconde|quita)\s+(?:los\s+)?números` +
		`|(?:esconde|esconda|oculta|oculte|tira|tire)\s+(?:os\s+)?números` +
		`|(?:nascondi|togli)\s+(?:i\s+)?numeri` +
		`|(?:versteck|verstecke|verbirg)\s+(?:die\s+)?(?:nummern|zahlen)|blende\s+(?:die\s+)?(?:nummern|zahlen)\s+aus)$`)
	numClickRe = regexp.MustCompile(`(?i)^(?:please\s+)?(?:(?:click|press|tap|choose|pick|select)(?:\s+on)?` +
		`|clique(?:\s+sur)?|appuie\s+sur|choisis|sélectionne` +
		`|(?:haz|da|dale)\s+clic\s+en|clic\s+en|pulsa|toca|elige|selecciona` +
		`|(?:clique|clica|toque|toca)\s+(?:no|na|em)|escolha|escolhe|selecione|seleciona` +
		`|clicca(?:\s+(?:su|sul|il))?|premi|tocca|scegli|seleziona` +
		`|(?:klick|klicke|drück|drücke|tipp|tippe)(?:\s+auf)?|wähl|wähle)` +
		`\s+(?:(?:number|numéro|le\s+numéro|número|el\s+número|o\s+número|numero|il\s+numero|nummer|die\s+nummer)\s+|#)?(\d{1,4})$`)
	numTypeRe = regexp.MustCompile(`(?i)^(?:please\s+)?(?:type|tape|écris|escribe|teclea|digita|digite|escreve|escreva|scrivi|tippe|tipp|schreib|schreibe)\s+(.+?)\s+` +
		`(?:into|in|on|dans|sur|en|no|na|em|nel|nella|sul|auf)\s+(?:(?:le|la|el|o|a|il|lo|das|die|den)\s+)?` +
		`(?:(?:number|numéro|número|numero|nummer|feld|campo|champ)\s+|#)?(\d{1,4})$`)
	// numPoliteRe drops "please" in the six languages.
	numPoliteRe = regexp.MustCompile(`(?i)^(?:please|por favor|per favore|bitte|s'il te plaît|s'il vous plaît|s’il te plaît|s’il vous plaît)[\s,]+|[\s,]+(?:please|por favor|per favore|bitte|s'il te plaît|s'il vous plaît|s’il te plaît|s’il vous plaît)$`)
)

// parseNumberCommand recognizes a number command typed or said to Pilot.
func parseNumberCommand(text string) (numberCmd, bool) {
	t := strings.TrimSpace(text)
	t = strings.TrimRight(t, ".!?")
	t = strings.TrimSpace(strings.TrimSuffix(numPoliteRe.ReplaceAllString(t, ""), ","))
	switch {
	case numShowRe.MatchString(t):
		return numberCmd{Kind: "show"}, true
	case numHideRe.MatchString(t):
		return numberCmd{Kind: "hide"}, true
	}
	if m := numClickRe.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[1])
		return numberCmd{Kind: "click", N: n}, true
	}
	if m := numTypeRe.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[2])
		txt := strings.TrimSpace(m[1])
		if len(txt) >= 2 && (txt[0] == '"' && txt[len(txt)-1] == '"' || txt[0] == '\'' && txt[len(txt)-1] == '\'') {
			txt = txt[1 : len(txt)-1]
		}
		txt = strings.Trim(txt, "“”")
		if txt == "" {
			return numberCmd{}, false
		}
		return numberCmd{Kind: "type", N: n, Text: txt}, true
	}
	return numberCmd{}, false
}

type badgeItem struct {
	Label string
	Frame []int
	App   string
}

// pilotBadges remembers what the badges on screen point at, so a later
// "click 3" (a new task) can check the screen still matches.
var pilotBadges struct {
	mu    sync.Mutex
	at    time.Time
	items map[int]badgeItem
}

const badgeLife = 5 * time.Minute

func setBadges(items map[int]badgeItem) {
	pilotBadges.mu.Lock()
	pilotBadges.items, pilotBadges.at = items, time.Now()
	pilotBadges.mu.Unlock()
}

func getBadge(n int) (badgeItem, bool) {
	pilotBadges.mu.Lock()
	defer pilotBadges.mu.Unlock()
	if pilotBadges.items == nil || time.Since(pilotBadges.at) > badgeLife {
		return badgeItem{}, false
	}
	b, ok := pilotBadges.items[n]
	return b, ok
}

// badgeable reports whether a node gets a number badge.
func badgeable(n pilotNode) bool {
	if len(n.Frame) != 4 || n.Frame[2] <= 0 || n.Frame[3] <= 0 || n.Disabled {
		return false
	}
	return n.OCR || actionableRoles[n.Role]
}

// sameSpot reports whether two frames are the same control, give or take
// a few points.
func sameSpot(a, b []int) bool {
	if len(a) != 4 || len(b) != 4 {
		return false
	}
	for i := range a {
		if iabs(a[i]-b[i]) > 6 {
			return false
		}
	}
	return true
}

// numberCommand runs a number command without the model. handled is false
// when the task isn't one.
func (g *pilotAgent) numberCommand(ctx context.Context, task string) (bool, string, error) {
	cmd, ok := parseNumberCommand(task)
	if !ok || g.show {
		return false, "", nil
	}
	switch cmd.Kind {
	case "hide":
		_, _ = g.io.Call(ctx, "ui.badges.clear", nil)
		setBadges(nil)
		return true, "Numbers hidden.", nil
	case "show":
		if _, err := g.observe(ctx); err != nil {
			return true, "", err
		}
		if g.tree == nil {
			return true, "Couldn't read the screen to number its controls.", nil
		}
		if g.tree.Hidden {
			return true, "That app is hidden from Pilot in the privacy settings, so there is nothing to number.", nil
		}
		var items []map[string]any
		saved := map[int]badgeItem{}
		for _, n := range g.tree.Nodes {
			if !badgeable(n) || len(items) >= 120 {
				continue
			}
			items = append(items, map[string]any{"n": n.ID, "x": n.Frame[0], "y": n.Frame[1], "w": n.Frame[2], "h": n.Frame[3]})
			saved[n.ID] = badgeItem{Label: n.Label, Frame: append([]int{}, n.Frame...), App: g.tree.App}
		}
		if len(items) == 0 {
			return true, "I couldn't find any controls to number in " + orDash(g.tree.App) + ".", nil
		}
		if _, err := g.io.Call(ctx, "ui.badges", map[string]any{"items": items}); err != nil {
			return true, "Couldn't show the numbers: " + err.Error(), nil
		}
		setBadges(saved)
		return true, fmt.Sprintf("Numbered %d controls in %s. Say or type \"click\" and a number, or \"type hello into\" a number.", len(items), orDash(g.tree.App)), nil
	}

	// click or type
	b, ok := getBadge(cmd.N)
	if !ok {
		return true, fmt.Sprintf("There's no number %d on screen. Say \"show numbers\" first.", cmd.N), nil
	}
	if _, err := g.observe(ctx); err != nil {
		return true, "", err
	}
	n, found := g.node(cmd.N)
	if !found || g.tree == nil || g.tree.App != b.App || !sameSpot(n.Frame, b.Frame) || n.Label != b.Label {
		_, _ = g.io.Call(ctx, "ui.badges.clear", nil)
		setBadges(nil)
		return true, "The screen changed since the numbers were shown. Say \"show numbers\" again.", nil
	}
	_, _ = g.io.Call(ctx, "ui.badges.clear", nil)
	setBadges(nil)
	call := oaToolCall{ID: "number", Type: "function"}
	if cmd.Kind == "click" {
		call.Function.Name = "click"
		call.Function.Arguments = fmt.Sprintf(`{"id":%d}`, cmd.N)
	} else {
		args, _ := json.Marshal(map[string]any{"id": cmd.N, "text": cmd.Text})
		call.Function.Name = "type_text"
		call.Function.Arguments = string(args)
	}
	what := g.describe(call.Function.Name, pilotArgs{ID: &cmd.N, Text: cmd.Text})
	res, _, _, ok, err := g.act(ctx, 1, call)
	if err != nil {
		return true, "", err
	}
	if !ok || strings.HasPrefix(res, "That failed") || strings.HasPrefix(res, "The user said no") || strings.HasPrefix(res, "Not done") {
		return true, "Not done: " + firstSentence(res), nil
	}
	return true, "Done: " + what + ".", nil
}

// firstSentence keeps the part of a message meant for the user, not the
// instructions to the model that follow it.
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}
