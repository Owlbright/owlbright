package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// One-step tools: they do in one call what would take many clicks, which is
// the biggest speed win with a local model.

func pilotMoreToolDefs() []ToolDef {
	return append(append(pilotWebToolDefs(), pilotFileToolDefs()...), []ToolDef{
		{Name: "open_folder", Description: "Open a folder in a Finder window, like \"~/Desktop/Receipts\" or \"Downloads\". Much faster than clicking through Finder.",
			Parameters: pilotObj(`"path":{"type":"string","description":"A folder in the home folder"}`, "path")},
		{Name: "read_page", Description: "Read the whole web page in front (Safari, Chrome, Brave or Edge) as text, with its address. Use it to find information on a page instead of scrolling and looking.",
			Parameters: pilotObj(``)},
		{Name: "add_event", Description: "Add an event to Calendar. Start is local time like \"2026-12-28 15:00\".",
			Parameters: pilotObj(`"title":{"type":"string"},"start":{"type":"string"},"minutes":{"type":"integer","description":"Length, default 60"},"notes":{"type":"string"},"calendar":{"type":"string","description":"Calendar name, optional"}`, "title", "start")},
		{Name: "fill_cells", Description: "Write a block of cells in Microsoft Excel or Numbers (the one in front), starting at a cell like \"A1\". Each row is a list of cell values; formulas start with = like \"=SUM(B2:B20)\". Much faster and more reliable than clicking and typing cells. It writes into the sheet in front: if the user asked for a new workbook or document, make it first (press cmd+n). Cells that already hold data need the user's OK.",
			Parameters: pilotObj(`"start":{"type":"string","description":"Top-left cell, default A1"},"rows":{"type":"array","items":{"type":"array","items":{"type":"string"}}}`, "rows")},
		{Name: "format_cells", Description: "Style cells in Microsoft Excel (or Numbers) in one step. Give a list of styles, each for a range like \"A1:C1\" or \"C2:C40\". Colors are names (dark blue, light green) or #RRGGBB. Number formats use Excel codes like \"$#,##0.00\" or \"d-mmm\".",
			Parameters: pilotObj(`"styles":{"type":"array","items":{"type":"object","properties":{"range":{"type":"string"},"bold":{"type":"boolean"},"italic":{"type":"boolean"},"font":{"type":"string","description":"Font name, like Helvetica Neue"},"size":{"type":"number"},"color":{"type":"string","description":"Text color"},"fill":{"type":"string","description":"Background color"},"numberFormat":{"type":"string"},"align":{"type":"string","enum":["left","center","right"]},"wrap":{"type":"boolean"},"autofit":{"type":"boolean","description":"Fit column widths to the content"}},"required":["range"]}}`, "styles")},
		{Name: "new_folder", Description: "Make a folder, like \"~/Desktop/Receipts\". Faster than Finder.",
			Parameters: pilotObj(`"path":{"type":"string"}`, "path")},
		{Name: "move_files", Description: "Move files or folders into a folder, like from [\"~/Desktop/Screenshot*.png\"] to \"~/Desktop/Screenshots\". Patterns with * are allowed. Never replaces existing files.",
			Parameters: pilotObj(`"from":{"type":"array","items":{"type":"string"}},"to":{"type":"string"}`, "from", "to")},
	}...)
}

// doMore runs one of these tools. handled is false for other tool names.
func (g *pilotAgent) doMore(ctx context.Context, name string, a pilotArgs) (string, bool, error) {
	m := a
	switch name {
	case "read_page":
		if app := g.frontApp(); g.never(app, g.frontBundle()) {
			return "", true, fmt.Errorf("%s is on the user's never-touch list", app)
		}
		out, err := g.io.Call(ctx, "readPage", nil)
		if err != nil {
			return "", true, err
		}
		var r struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal(out, &r)
		return "The page:\n" + clipText(strings.TrimSpace(r.Result), 6000), true, nil
	case "fill_cells":
		app, bundle := g.frontApp(), g.frontBundle()
		if g.never(app, bundle) {
			return "", true, fmt.Errorf("%s is on the user's never-touch list", app)
		}
		if !spreadsheetApps[bundle] {
			return "", true, errors.New("fill_cells works in Microsoft Excel and Numbers; open one with open_app first")
		}
		rows := make([][]string, 0, len(m.Rows))
		for _, r := range m.Rows {
			row := make([]string, 0, len(r))
			for _, v := range r {
				row = append(row, cellText(v))
			}
			rows = append(rows, row)
		}
		start := strings.TrimSpace(m.Start)
		if start == "" {
			start = "A1"
		}
		// Never overwrite someone's data silently: once, a test that asked
		// for a new workbook wrote into the user's open budget instead.
		if raw, cerr := g.io.Call(ctx, "filledCells", map[string]any{"start": start, "rows": rows}); cerr == nil && !g.allowAll {
			var fc struct {
				Result string `json:"result"`
			}
			_ = json.Unmarshal(raw, &fc)
			n, doc, _ := strings.Cut(strings.TrimSpace(fc.Result), "|")
			if k, _ := strconv.Atoi(n); k > 0 {
				name := doc
				if name == "" {
					name = app
				}
				ans, aerr := g.approve(ctx, fmt.Sprintf("Allow: write over %d filled cells in \"%s\"?", k, name), app)
				if aerr != nil || ans == "stop" {
					return "", true, errPilotStopped
				}
				if ans != "allow" && ans != "allow_app" && ans != "allow_all" {
					return fmt.Sprintf("Not filled: those cells in \"%s\" already hold data and the user said no. If the task asked for a new workbook or document, make one first (press cmd+n), then fill it.", name), true, nil
				}
				if ans == "allow_all" {
					g.allowAll = true
				}
			}
		}
		out, err := g.io.Call(ctx, "fillCells", map[string]any{"start": start, "rows": rows})
		if err != nil {
			return "", true, err
		}
		var r struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal(out, &r)
		g.wantShot = g.cfg.Screenshots != "never"
		return strings.TrimSpace(r.Result) + ". Check the sheet in the next look.", true, nil
	case "format_cells":
		app, bundle := g.frontApp(), g.frontBundle()
		if g.never(app, bundle) {
			return "", true, fmt.Errorf("%s is on the user's never-touch list", app)
		}
		if !spreadsheetApps[bundle] {
			return "", true, errors.New("format_cells works in Microsoft Excel and Numbers; open one with open_app first")
		}
		styles, err := cleanStyles(m.Styles)
		if err != nil {
			return "", true, err
		}
		out, err := g.io.Call(ctx, "formatCells", map[string]any{"styles": styles})
		if err != nil {
			return "", true, err
		}
		var r struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal(out, &r)
		g.wantShot = g.cfg.Screenshots != "never"
		return strings.TrimSpace(r.Result) + ". Check the sheet in the next look.", true, nil
	case "add_event":
		if g.never("Calendar", "com.apple.iCal") {
			return "", true, errors.New("Calendar is on the user's never-touch list")
		}
		t, err := parseLocalTime(m.Start)
		if err != nil {
			return "", true, err
		}
		args := map[string]any{"title": a.Title, "notes": a.Notes, "calendar": m.Calendar, "minutes": m.Minutes,
			"year": t.Year(), "month": int(t.Month()), "day": t.Day(), "hour": t.Hour(), "minute": t.Minute()}
		if _, err := g.io.Call(ctx, "addEvent", args); err != nil {
			return "", true, err
		}
		return fmt.Sprintf("Added \"%s\" to Calendar on %s.", clipText(a.Title, 60), t.Format("Mon 2 Jan at 15:04")), true, nil
	case "open_folder":
		p, err := homePath(a.Path)
		if err != nil {
			return "", true, err
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return "", true, fmt.Errorf("%s isn't a folder", tildePath(p))
		}
		if err := exec.Command("open", p).Run(); err != nil {
			return "", true, blockedErr(err, p)
		}
		_ = sleepCtx(ctx, 800*time.Millisecond)
		return "Opened " + tildePath(p) + " in Finder." + g.confirmFront(ctx, "Finder"), true, nil
	case "new_folder":
		p, err := homePath(a.Path)
		if err != nil {
			return "", true, err
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", true, blockedErr(err, p)
		}
		return "Made the folder " + tildePath(p) + ".", true, nil
	case "move_files":
		dst, err := homePath(m.To)
		if err != nil {
			return "", true, err
		}
		if fi, err := os.Stat(dst); err != nil || !fi.IsDir() {
			return "", true, fmt.Errorf("%s isn't a folder; make it with new_folder first", tildePath(dst))
		}
		srcs, err := expandSources(m.From)
		if err != nil {
			return "", true, err
		}
		moved, skipped, blocked := 0, []string{}, false
		for _, s := range srcs {
			target := filepath.Join(dst, filepath.Base(s))
			if s == dst || strings.HasPrefix(dst, s+string(filepath.Separator)) {
				continue
			}
			if _, err := os.Lstat(target); err == nil {
				skipped = append(skipped, filepath.Base(s)+" (already there)")
				continue
			}
			if err := os.Rename(s, target); err != nil {
				skipped = append(skipped, filepath.Base(s))
				blocked = blocked || errors.Is(err, fs.ErrPermission)
				continue
			}
			moved++
		}
		msg := fmt.Sprintf("Moved %d item(s) to %s.", moved, tildePath(dst))
		if len(skipped) > 0 {
			msg += " Not moved: " + clipText(strings.Join(skipped, ", "), 300) + "."
		}
		if blocked {
			msg += " " + blockedErr(fs.ErrPermission, dst).Error()
		}
		return msg, true, nil
	case "open_file", "list_folder", "save_file", "rename_file", "duplicate_file", "append_note":
		out, err := g.doFiles(ctx, name, a)
		return out, true, err
	}
	return g.doWeb(ctx, name, a)
}

// blockedErr explains a refused file change: macOS privacy settings or
// security software (Bitdefender Safe Files, for one) can stop Owlbright
// from changing files in Desktop, Documents and other folders, while Finder
// itself still can.
func blockedErr(err error, path string) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return fmt.Errorf("Owlbright isn't allowed to change files in %s. macOS (Privacy & Security > Files & Folders) or security software such as Bitdefender may be blocking it. Do it in Finder instead, or tell the user so they can allow Owlbright", tildePath(path))
}

// spreadsheetApps are the apps fill_cells and real-key typing work in.
var spreadsheetApps = map[string]bool{"com.microsoft.Excel": true, "com.apple.iWork.Numbers": true}

// cellText turns a cell value from the model (text, number, true/false or
// nothing) into the text to put in the cell.
func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "TRUE"
		}
		return "FALSE"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (g *pilotAgent) frontBundle() string {
	if g.tree != nil {
		return g.tree.BundleID
	}
	return ""
}

// homePath expands ~ and makes sure the path stays in the user's home
// folder, outside Library and hidden folders.
func homePath(p string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("give a path, like ~/Desktop/Receipts")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(home, p)
	}
	p = filepath.Clean(p)
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("Pilot only moves and makes files inside your home folder")
	}
	first := strings.Split(rel, string(filepath.Separator))[0]
	if first == "Library" || strings.HasPrefix(first, ".") {
		return "", errors.New("Pilot doesn't change files in Library or hidden folders")
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") {
			return "", errors.New("Pilot doesn't change hidden files")
		}
	}
	return p, nil
}

func expandSources(from []string) ([]string, error) {
	if len(from) == 0 {
		return nil, errors.New("say which files to move")
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range from {
		p, err := homePath(f)
		if err != nil {
			return nil, err
		}
		matches, _ := filepath.Glob(p)
		if len(matches) == 0 {
			if _, err := os.Lstat(p); err == nil {
				matches = []string{p}
			}
		}
		for _, mt := range matches {
			if _, err := homePath(mt); err != nil || seen[mt] {
				continue
			}
			seen[mt] = true
			out = append(out, mt)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no files match")
	}
	if len(out) > 500 {
		return nil, fmt.Errorf("that matches %d items; narrow it down", len(out))
	}
	return out, nil
}

func parseLocalTime(s string) (time.Time, error) {
	s = strings.TrimSpace(strings.Replace(s, "T", " ", 1))
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02 3:04pm", "2006-01-02 3:04 PM", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			if f == "2006-01-02" {
				t = t.Add(9 * time.Hour)
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("give the start as a date and time like 2026-12-28 15:00, not %q", s)
}

// cellStyle is one format_cells entry as the model sends it.
type cellStyle struct {
	Range        string  `json:"range"`
	Bold         *bool   `json:"bold"`
	Italic       *bool   `json:"italic"`
	Font         string  `json:"font"`
	Size         float64 `json:"size"`
	Color        string  `json:"color"`
	Fill         string  `json:"fill"`
	NumberFormat string  `json:"numberFormat"`
	Align        string  `json:"align"`
	Wrap         *bool   `json:"wrap"`
	Autofit      bool    `json:"autofit"`
}

var cellRangeRe = regexp.MustCompile(`^[A-Za-z]{1,3}[0-9]{0,7}(:[A-Za-z]{1,3}[0-9]{0,7})?$`)

var colorNames = map[string]string{
	"black": "000000", "white": "FFFFFF", "red": "C00000", "dark red": "8B0000", "light red": "F4CCCC",
	"green": "2E7D32", "dark green": "1B5E20", "light green": "D9EAD3", "blue": "1F6FB2", "dark blue": "1F3864",
	"navy": "1F3864", "light blue": "DDEBF7", "yellow": "FFD966", "light yellow": "FFF2CC", "orange": "ED7D31",
	"light orange": "FCE4D6", "purple": "5A4BA6", "light purple": "E4DFEC", "gray": "808080", "grey": "808080",
	"dark gray": "404040", "dark grey": "404040", "light gray": "EDEDED", "light grey": "EDEDED",
	"pink": "F4B6C2", "teal": "008080", "brown": "7B4A2A",
}

// rgbOf turns a color name or #RRGGBB into [r, g, b].
func rgbOf(c string) ([]int, error) {
	k := strings.ToLower(strings.TrimSpace(c))
	if hex, ok := colorNames[k]; ok {
		k = hex
	}
	k = strings.TrimPrefix(k, "#")
	if len(k) != 6 {
		return nil, fmt.Errorf("unknown color %q; use a simple name or #RRGGBB", c)
	}
	v, err := strconv.ParseUint(k, 16, 32)
	if err != nil {
		return nil, fmt.Errorf("unknown color %q; use a simple name or #RRGGBB", c)
	}
	return []int{int(v >> 16 & 255), int(v >> 8 & 255), int(v & 255)}, nil
}

// cleanStyles checks format_cells input and turns it into plain values for
// the helper: ranges checked, colors as numbers.
func cleanStyles(in []cellStyle) ([]map[string]any, error) {
	if len(in) == 0 {
		return nil, errors.New("give at least one style with a range")
	}
	if len(in) > 40 {
		return nil, errors.New("that's too many styles for one step; split it up")
	}
	var out []map[string]any
	for _, s := range in {
		r := strings.ToUpper(strings.TrimSpace(s.Range))
		if !cellRangeRe.MatchString(r) {
			return nil, fmt.Errorf("%q isn't a cell range like A1:C10", s.Range)
		}
		m := map[string]any{"range": r}
		if s.Bold != nil {
			m["bold"] = *s.Bold
		}
		if s.Italic != nil {
			m["italic"] = *s.Italic
		}
		if f := strings.TrimSpace(s.Font); f != "" {
			m["font"] = clipText(f, 60)
		}
		if s.Size > 0 && s.Size <= 200 {
			m["size"] = s.Size
		}
		for k, c := range map[string]string{"color": s.Color, "fill": s.Fill} {
			if strings.TrimSpace(c) == "" {
				continue
			}
			rgb, err := rgbOf(c)
			if err != nil {
				return nil, err
			}
			m[k] = rgb
		}
		if f := strings.TrimSpace(s.NumberFormat); f != "" {
			m["numberFormat"] = clipText(f, 60)
		}
		switch a := strings.ToLower(strings.TrimSpace(s.Align)); a {
		case "left", "center", "right":
			m["align"] = a
		case "", "none":
		default:
			return nil, fmt.Errorf("align should be left, center or right")
		}
		if s.Wrap != nil {
			m["wrap"] = *s.Wrap
		}
		if s.Autofit {
			m["autofit"] = true
		}
		out = append(out, m)
	}
	return out, nil
}
