package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Text recognition for apps whose accessibility tree says little: canvas
// apps, games, some Electron and Java apps. The helper reads the text in the
// front window's image (Apple Vision, on the Mac) and Pilot adds each piece
// to the element list as a clickable item that is clicked at its center.

// ocrIDBase numbers recognized text apart from accessibility elements, so
// the two never share a number.
const ocrIDBase = 1000

// ocrNote follows an element list that has recognized text in it.
const ocrNote = "(Items numbered 1000 and up are text read from the screen image, for parts the app doesn't describe. click or type_text on one clicks at its center.)\n"

// ocrMax caps how many recognized pieces go into the list.
const ocrMax = 60

type ocrItem struct {
	Text  string  `json:"text"`
	Frame []int   `json:"frame"` // x, y, w, h in screen points
	Conf  float64 `json:"conf"`
}

// actionableRoles are short roles a user can act on.
var actionableRoles = map[string]bool{"button": true, "password field": true, "link": true, "text field": true, "search field": true, "text area": true,
	"combo box": true, "check box": true, "radio button": true, "pop up button": true, "menu button": true, "menu item": true,
	"tab": true, "slider": true, "switch": true, "toggle": true, "cell": true, "row": true, "segmented control": true,
	"disclosure triangle": true, "incrementor": true, "date field": true, "color well": true}

// treeIsThin reports whether the accessibility tree says too little to work
// with, so text recognition is worth its half second.
func treeIsThin(t *pilotTree) bool {
	if t == nil || t.Hidden {
		return false
	}
	if len(t.Nodes) < 8 {
		return true
	}
	if webLikeApps[t.BundleID] && canvasAppRe.MatchString(t.Window) {
		return true // the document is drawn, not described
	}
	labelled := 0
	for _, n := range t.Nodes {
		if n.OCR {
			continue
		}
		if actionableRoles[n.Role] && (n.Label != "" || n.Placeholder != "" || n.Help != "") {
			labelled++
		}
	}
	return labelled < 4
}

// mergeOCR adds recognized text to the tree, leaving out pieces the tree
// already has (same text, or inside an element whose label holds it).
func mergeOCR(t *pilotTree, items []ocrItem) int {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	added := 0
	for _, it := range items {
		if added >= ocrMax {
			break
		}
		text := strings.TrimSpace(it.Text)
		if len([]rune(text)) < 2 || len(it.Frame) != 4 || it.Frame[2] <= 0 || it.Frame[3] <= 0 {
			continue
		}
		if it.Conf > 0 && it.Conf < 0.3 {
			continue
		}
		key := norm(text)
		cx, cy := it.Frame[0]+it.Frame[2]/2, it.Frame[1]+it.Frame[3]/2
		dup := false
		for _, n := range t.Nodes {
			if n.OCR {
				if norm(n.Label) == key && len(n.Frame) == 4 && iabs(n.Frame[0]-it.Frame[0]) < 6 && iabs(n.Frame[1]-it.Frame[1]) < 6 {
					dup = true
					break
				}
				continue
			}
			for _, s := range []string{n.Label, n.Value, n.Placeholder} {
				if s == "" {
					continue
				}
				ns := norm(s)
				if ns == key {
					dup = true
					break
				}
				if len(n.Frame) == 4 && n.Frame[2] > 0 && strings.Contains(ns, key) &&
					cx >= n.Frame[0] && cx <= n.Frame[0]+n.Frame[2] && cy >= n.Frame[1] && cy <= n.Frame[1]+n.Frame[3] {
					dup = true
					break
				}
			}
			if dup {
				break
			}
		}
		if dup {
			continue
		}
		t.Nodes = append(t.Nodes, pilotNode{ID: ocrIDBase + added, Role: "text", Label: clipText(text, 80), Frame: append([]int{}, it.Frame...), OCR: true})
		added++
	}
	return added
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// addOCR reads the front window's text and merges it into the tree when
// the tree is thin. Failures (no Screen Recording permission, an old helper)
// just leave the tree as it is.
func (g *pilotAgent) addOCR(ctx context.Context, t *pilotTree) int {
	if !treeIsThin(t) || g.cfg.Screenshots == "never" {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	raw, err := g.io.Call(cctx, "ocr", g.privacyArgs(map[string]any{"window": true}))
	if err != nil {
		return 0
	}
	var v struct {
		Items []ocrItem `json:"items"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return 0
	}
	return mergeOCR(t, v.Items)
}

// doOCR runs click, type_text and scroll on a recognized piece of text:
// there is no element to press, so it is clicked at its center.
func (g *pilotAgent) doOCR(ctx context.Context, name string, a pilotArgs) (string, bool, error) {
	if a.ID == nil || *a.ID < ocrIDBase {
		return "", false, nil
	}
	n, ok := g.node(*a.ID)
	if !ok || !n.OCR {
		return "", false, nil
	}
	if len(n.Frame) != 4 {
		return "", true, errors.New("that text has no position on screen; look again")
	}
	x, y := float64(n.Frame[0])+float64(n.Frame[2])/2, float64(n.Frame[1])+float64(n.Frame[3])/2
	switch name {
	case "click":
		_, err := g.io.Call(ctx, "click", map[string]any{"x": x, "y": y})
		return "", true, err
	case "type_text":
		if _, err := g.io.Call(ctx, "click", map[string]any{"x": x, "y": y}); err != nil {
			return "", true, err
		}
		_ = sleepCtx(ctx, 150*time.Millisecond)
		if _, err := g.io.Call(ctx, "type", map[string]any{"text": a.Text}); err != nil {
			return "", true, err
		}
		if a.Submit {
			_ = sleepCtx(ctx, 120*time.Millisecond)
			_, err := g.io.Call(ctx, "key", map[string]any{"keys": "return"})
			return "", true, err
		}
		return g.checkTyped(ctx, a.Text), true, nil
	case "scroll":
		amt := a.Amount
		if amt <= 0 {
			amt = 5
		}
		args := map[string]any{"x": x, "y": y}
		switch a.Direction {
		case "up":
			args["dy"] = amt
		case "down":
			args["dy"] = -amt
		case "left":
			args["dx"] = amt
		case "right":
			args["dx"] = -amt
		}
		_, err := g.io.Call(ctx, "scroll", args)
		return "", true, err
	}
	return "", false, nil
}
