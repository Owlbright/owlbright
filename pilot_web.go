package main

// Tools and checks for everyday web and desktop apps: drag and hover,
// pasting tables and long text through the clipboard, dialogs and prompts
// floating over the screen, sign-in pages and human checks.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

func pilotWebToolDefs() []ToolDef {
	return []ToolDef{
		{Name: "drag", Description: "Drag from one element to another (from_id, to_id), or between two points on the 0 to 1000 screenshot grid (x1, y1 to x2, y2). For moving files, cards and sliders, or selecting text.",
			Parameters: pilotObj(`"from_id":{"type":"integer"},"to_id":{"type":"integer"},"x1":{"type":"number"},"y1":{"type":"number"},"x2":{"type":"number"},"y2":{"type":"number"}`)},
		{Name: "hover", Description: "Move the mouse over an element (id) or a point (x, y on the 0 to 1000 grid) to open a menu or show a tooltip.",
			Parameters: pilotObj(`"id":{"type":"integer"},"x":{"type":"number"},"y":{"type":"number"}`)},
		{Name: "paste_table", Description: "Paste a table into the selected cell of any spreadsheet or grid (Google Sheets, Airtable, web tables, Excel). Click the top-left cell first. Each row is a list of cell values; formulas start with =.",
			Parameters: pilotObj(`"rows":{"type":"array","items":{"type":"array","items":{"type":"string"}}}`, "rows")},
		{Name: "paste_text", Description: "Paste text where the cursor is. Faster than type_text for long text, and avoids autocorrect. Click the field first.",
			Parameters: pilotObj(`"text":{"type":"string"}`, "text")},
	}
}

// screenActions are the tools that click or type on screen.
var screenActions = map[string]bool{"click": true, "click_at": true, "type_text": true, "press_key": true,
	"drag": true, "draw": true, "paste_table": true, "paste_text": true}

var humanCheckRe = regexp.MustCompile(`(?i)captcha|i'?m not a robot|verify (that )?you are (a )?human|are you a robot|human verification|press and hold`)

// canvasAppRe matches window titles of web apps that draw on a canvas, so
// their content isn't in the accessibility tree.
var canvasAppRe = regexp.MustCompile(`(?i)(Google (Sheets|Docs|Slides)|Figma|Canva|Miro|Excalidraw|tldraw)\b`)

// permissionPrompts are processes that show macOS permission and password prompts.
var permissionPrompts = map[string]bool{"UserNotificationCenter": true, "SecurityAgent": true, "CoreServicesUIAgent": true,
	"universalAccessAuthWarn": true, "tccd": true, "coreautha": true, "LocalAuthenticationRemoteService": true}

// Security software: antivirus, firewalls and endpoint agents. Their alerts
// ask whether to trust or block an app, so Pilot never acts on them, the way
// it never answers macOS permission prompts. Not something users can turn off.
var securityBundlePrefixes = []string{"com.bitdefender.", "com.objective-see.", "at.obdev.littlesnitch", "com.malwarebytes.",
	"com.sophos.", "com.crowdstrike.", "com.sentinelone.", "com.intego.", "com.eset.", "com.kaspersky.", "com.mcafee.",
	"com.norton.", "com.symantec.", "com.avast.", "com.avg.", "com.trendmicro.", "com.clamxav.", "com.webroot.", "com.f-secure."}

var securityNameRe = regexp.MustCompile(`(?i)\b(bitdefender|little ?snitch|lulu|blockblock|malwarebytes|sophos|crowdstrike|sentinel ?one|intego|virusbarrier|eset|kaspersky|mcafee|norton|avast|trend ?micro|clamxav|webroot|f-secure)\b`)

func securityApp(app, bundle string) bool {
	bundle = strings.ToLower(bundle)
	for _, p := range securityBundlePrefixes {
		if strings.HasPrefix(bundle, p) {
			return true
		}
	}
	return app != "" && securityNameRe.MatchString(app)
}

const securityRefusal = "That's an alert from security software (antivirus or firewall). Pilot never answers those, even when asked: use ask_user so the user decides, then continue."

// Terminals: anything typed there can run a command.
var terminalBundles = map[string]bool{"com.apple.Terminal": true, "com.googlecode.iterm2": true, "com.mitchellh.ghostty": true,
	"dev.warp.Warp-Stable": true, "io.alacritty": true, "org.alacritty": true, "net.kovidgoyal.kitty": true, "com.github.wez.wezterm": true,
	"co.zeit.hyper": true, "org.tabby": true, "com.raphaelamorim.rio": true}

var terminalNameRe = regexp.MustCompile(`(?i)^(terminal|iterm2?|ghostty|warp|alacritty|kitty|wezterm|hyper|tabby|rio)$`)

// saveFieldIn reports a Save dialog's "Save As" field in the list.
func saveFieldIn(t *pilotTree) bool {
	for _, n := range t.Nodes {
		if n.Role == "text field" && (strings.EqualFold(n.Label, "save as:") || strings.EqualFold(n.Label, "save as")) {
			return true
		}
	}
	return false
}

func terminalApp(app, bundle string) bool {
	return terminalBundles[bundle] || terminalNameRe.MatchString(strings.TrimSuffix(app, ".app"))
}

// webLikeApps are browsers and apps built on web pages (Electron), where a
// field's value set from outside doesn't reach the page's own state.
var webLikeApps = map[string]bool{
	"com.google.Chrome": true, "com.apple.Safari": true, "com.brave.Browser": true, "com.microsoft.edgemac": true,
	"org.mozilla.firefox": true, "company.thebrowser.Browser": true, "com.operasoftware.Opera": true, "com.vivaldi.Vivaldi": true,
	"com.tinyspeck.slackmacgap": true, "com.microsoft.teams2": true, "com.hnc.Discord": true, "com.microsoft.VSCode": true,
	"notion.id": true, "com.figma.Desktop": true, "md.obsidian": true, "com.linear": true, "com.anthropic.claudefordesktop": true,
	"com.openai.chat": true, "com.electron.dockerdesktop": true, "com.spotify.client": true, "net.whatsapp.WhatsApp": true,
	"com.todesktop.230313mzl4w4u92": true, // Cursor
}

func webLikeApp(bundle string) bool { return webLikeApps[bundle] }

// treeNotes adds what the model must know beyond the element list.
func treeNotes(t *pilotTree) string {
	var b strings.Builder
	if t.Modal != nil {
		title := ""
		if t.Modal.Title != "" {
			title = fmt.Sprintf(" (%q)", t.Modal.Title)
		}
		fmt.Fprintf(&b, "(A %s is open in front of the window%s. Deal with it first; its buttons are in the list.)\n", t.Modal.Kind, title)
	}
	var perm, other []string
	security := securityApp(t.App, t.BundleID)
	for _, p := range t.Prompts {
		if securityApp(p, "") {
			security = true
		} else if permissionPrompts[p] {
			perm = append(perm, p)
		} else {
			other = append(other, p)
		}
	}
	if t.Modal != nil && (t.Modal.Kind == "sheet" || regexp.MustCompile(`(?i)^(save|open|export|choose|select|import)`).MatchString(t.Modal.Title+t.Window)) || saveFieldIn(t) {
		if saveFieldIn(t) || t.Modal.Kind == "sheet" && !regexp.MustCompile(`(?i)^open`).MatchString(t.Modal.Title) {
			b.WriteString("(A sheet is open. If it is a Save dialog, call save_file with the folder path and the file name: it fills the dialog and saves. Its fields have no labels, so don't click around in it.)\n")
		} else {
			b.WriteString("(In an Open dialog: to go to a folder, press cmd+shift+g, type its path like ~/Desktop/Owlbright Test, press return, then pick the file.)\n")
		}
	}
	if t.BundleID == "com.apple.reminders" {
		b.WriteString("(Reminders: each reminder is a group labeled \"Incomplete, <name>, ...\". Clicking that group ticks it as done (verified). If the reminder isn't listed, pick the list that holds it in the sidebar first.)\n")
	}
	if t.BundleID == "com.apple.finder" {
		b.WriteString("(Finder: for files use the tools, not Finder clicks or keys: rename_file, duplicate_file, move_files, new_folder, list_folder, open_file.)\n")
	}
	if terminalApp(t.App, t.BundleID) {
		b.WriteString("(This is a terminal: anything typed here can run a command, so every keystroke needs the user's OK. Don't use it unless the task is about the terminal. To open apps or web pages use open_app and open_url.)\n")
	}
	if security {
		b.WriteString("(Security software (antivirus or firewall) is showing an alert. Pilot can't act on it: use ask_user so the user decides, then continue.)\n")
	}
	if len(perm) > 0 {
		b.WriteString("(macOS is showing a permission or password prompt over the screen. Don't answer it and don't press keys: use ask_user so the user answers it, then continue.)\n")
	}
	if len(other) > 0 {
		fmt.Fprintf(&b, "(A window from %s is floating over the screen. It may need dealing with first; use look to see it.)\n", strings.Join(other, ", "))
	}
	if n := t.Dropped["rows"] + t.Dropped["text"]; n > 0 {
		fmt.Fprintf(&b, "(%d list rows and text items were left out so the buttons fit. Scroll to see more of a list, or use read_page in a browser.)\n", n)
	}
	if webLikeApps[t.BundleID] && canvasAppRe.MatchString(t.Window) {
		b.WriteString("(This app draws its content itself, so the document isn't in the element list. Use look and click_at to work in it, paste_table to put in tables, and paste_text for longer text.)\n")
		switch {
		case strings.Contains(t.Window, "Google Sheets"):
			b.WriteString("(Google Sheets: to select a cell, click the name box (the text field showing the current cell, like \"A1\"), type the cell and press return. Then paste_table puts a table there, formulas included. The toolbar and menus are in the list for formatting.)\n")
		case strings.Contains(t.Window, "Google Slides"):
			b.WriteString("(Google Slides: placeholders show up as the words \"Click to add title\" or \"subtitle\"; click one to edit it, type, then press escape. \"New slide\" is a button. Menus and the toolbar are in the list.)\n")
		case strings.Contains(t.Window, "Google Docs"):
			b.WriteString("(Google Docs: click the \"Document content\" area or the page, then type_text or paste_text. Menus and the toolbar are in the list for formatting.)\n")
		}
	}
	secure, human := false, false
	for _, n := range t.Nodes {
		if n.Secure {
			secure = true
		}
		if humanCheckRe.MatchString(n.Label + " " + n.Value) {
			human = true
		}
	}
	if secure {
		b.WriteString("(This screen asks for a password. Don't type it: use ask_user so the user signs in, then continue.)\n")
	}
	if human {
		b.WriteString("(This looks like a \"verify you are human\" check. Never try to solve it: use ask_user.)\n")
	}
	return b.String()
}

// promptRefusal stops keys and blind clicks while macOS shows a permission
// prompt (a Return could press Allow), and clicks on human checks.
func (g *pilotAgent) promptRefusal(name string, a pilotArgs) string {
	if g.tree == nil {
		return ""
	}
	for _, p := range g.tree.Prompts {
		if permissionPrompts[p] {
			switch name {
			case "click_at", "press_key", "drag", "draw", "paste_text", "paste_table":
				return "macOS is showing a permission or password prompt. Pilot never answers those: use ask_user so the user does it."
			case "type_text":
				if a.ID == nil {
					return "macOS is showing a permission or password prompt. Pilot never answers those: use ask_user so the user does it."
				}
			}
		}
	}
	label := ""
	if name == "click" && a.ID != nil {
		if n, ok := g.node(*a.ID); ok {
			label = n.Label + " " + n.Value + " " + n.Help
		}
	} else if name == "click_at" {
		label = g.labelAt(a)
	}
	if securityApp(g.tree.App, g.tree.BundleID) {
		return securityRefusal
	}
	for _, p := range g.tree.Prompts {
		if securityApp(p, "") {
			switch name {
			case "click_at", "press_key", "drag", "draw", "paste_text", "paste_table":
				return securityRefusal
			case "type_text":
				if a.ID == nil {
					return securityRefusal
				}
			}
		}
	}
	if label != "" && humanCheckRe.MatchString(label) {
		return "That's a \"verify you are human\" check. Pilot never solves those: use ask_user so the user does it."
	}
	return ""
}

// pointOf is an element's center, or a 0 to 1000 grid point on the screenshot.
func (g *pilotAgent) pointOf(id *int, x, y float64) (float64, float64, error) {
	if id != nil {
		n, ok := g.node(*id)
		if !ok || len(n.Frame) != 4 || n.Frame[2] <= 0 {
			return 0, 0, fmt.Errorf("element %d isn't on screen; look again", *id)
		}
		return float64(n.Frame[0]) + float64(n.Frame[2])/2, float64(n.Frame[1]) + float64(n.Frame[3])/2, nil
	}
	// Seen live (Holo 3.1, drag test page): with only the element list in
	// front of it the model guessed grid points, missed, and then said done.
	if !g.shotFresh {
		return 0, 0, errors.New("you haven't seen a screenshot of the screen as it is now, so points would be guesses. Use element numbers from the list (id, or from_id and to_id), or call look first")
	}
	sx, sy, ok := g.toScreen(x, y)
	if !ok {
		return 0, 0, errors.New("use element numbers, or call look first so points can be placed on the screenshot")
	}
	return sx, sy, nil
}

// tsv turns rows into tab-separated text, the format every spreadsheet
// accepts from the clipboard.
func tsv(rows [][]any) string {
	clean := strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteString("\n")
		}
		for j, v := range r {
			if j > 0 {
				b.WriteString("\t")
			}
			b.WriteString(clean.Replace(cellText(v)))
		}
	}
	return b.String()
}

// doWeb runs one of the tools above. handled is false for other names.
func (g *pilotAgent) doWeb(ctx context.Context, name string, a pilotArgs) (string, bool, error) {
	switch name {
	case "drag":
		x1, y1, err := g.pointOf(a.FromID, a.X1, a.Y1)
		if err != nil {
			return "", true, err
		}
		x2, y2, err := g.pointOf(a.ToID, a.X2, a.Y2)
		if err != nil {
			return "", true, err
		}
		if _, err := g.io.Call(ctx, "drag", map[string]any{"x1": x1, "y1": y1, "x2": x2, "y2": y2}); err != nil {
			return "", true, err
		}
		return "Dragged.", true, nil
	case "hover":
		x, y, err := g.pointOf(a.ID, a.X, a.Y)
		if err != nil {
			return "", true, err
		}
		if _, err := g.io.Call(ctx, "hover", map[string]any{"x": x, "y": y}); err != nil {
			return "", true, err
		}
		_ = sleepCtx(ctx, 400*time.Millisecond)
		return "Hovered. Whatever opened is in the next element list.", true, nil
	case "paste_table":
		if len(a.Rows) == 0 {
			return "", true, errors.New("give at least one row")
		}
		if _, err := g.io.Call(ctx, "paste", map[string]any{"text": tsv(a.Rows)}); err != nil {
			return "", true, err
		}
		g.wantShot = g.cfg.Screenshots != "never"
		return fmt.Sprintf("Pasted %d rows. Check the sheet in the next look.", len(a.Rows)), true, nil
	case "paste_text":
		if strings.TrimSpace(a.Text) == "" {
			return "", true, errors.New("nothing to paste")
		}
		if _, err := g.io.Call(ctx, "paste", map[string]any{"text": a.Text}); err != nil {
			return "", true, err
		}
		return "Pasted.", true, nil
	}
	return "", false, nil
}

// terminalGate sits between the agent and the helper. The helper refuses
// keys bound for a terminal (checked on the app that really gets them) with
// "TERMINAL:"; the gate then asks the user every time, whatever was allowed
// before, and retries only on an explicit allow.
type terminalGate struct {
	inner pilotIO
	g     *pilotAgent
}

func (t *terminalGate) Call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	if t.g.termOK {
		a2 := map[string]any{"terminalOK": true}
		for k, v := range args {
			a2[k] = v
		}
		args = a2
	}
	raw, err := t.inner.Call(ctx, cmd, args)
	if helperGoneErr(err) {
		t.g.gone.Store(true)
	}
	if err == nil || !strings.Contains(err.Error(), "TERMINAL:") {
		return raw, err
	}
	app := "the terminal"
	if m := regexp.MustCompile(`TERMINAL: (.+?) is a terminal`).FindStringSubmatch(err.Error()); m != nil {
		app = m[1]
	}
	what := "type there"
	switch cmd {
	case "key":
		what = fmt.Sprintf("press %v there", args["keys"])
	case "type", "paste":
		what = "type \"" + clipText(fmt.Sprint(args["text"]), 60) + "\" there"
	}
	q := fmt.Sprintf("Allow: %s is in front and runs what's typed. %s?", app, what)
	t.g.emit("ask", q, 0, cmd)
	ans, aerr := t.g.approve(ctx, q, app)
	if aerr != nil || ans == "stop" {
		return nil, errPilotStopped
	}
	if ans != "allow" && ans != "allow_app" && ans != "allow_all" {
		return nil, fmt.Errorf("%s is a terminal and the user said no to typing there. Don't type in a terminal; use open_app, open_url or open_file instead", app)
	}
	a2 := map[string]any{}
	for k, v := range args {
		a2[k] = v
	}
	a2["terminalOK"] = true
	return t.inner.Call(ctx, cmd, a2)
}
