package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// The click finder: a small vision model that, given a screenshot and a
// description ("the blue Export button"), answers with the point to click.
// The main model then doesn't have to place clicks itself, which it does
// poorly on crowded screens. The point goes through the same checks as
// click_at.

func init() { pilotActions["click_described"] = true }

func clickDescribedDef() ToolDef {
	return ToolDef{Name: "click_described",
		Description: "Click something that isn't in the element list by describing it (\"the red Record button\", \"the search icon at the top right\"). A small vision model finds it on the screen. Prefer element numbers when the thing is listed.",
		Parameters:  pilotObj(`"description":{"type":"string"},"double":{"type":"boolean"},"right":{"type":"boolean"}`, "description")}
}

const groundPrompt = `This is a screenshot, %d by %d pixels. Find this on it: %s

Answer with only the point to click, as click(x, y) on a 0 to 1000 grid over the image: 0,0 is the top left corner, 1000,1000 the bottom right. If it isn't on the screenshot, answer none.`

// resolveDescribed finds the described target and turns the call into a
// click_at on the 0 to 1000 grid. It returns a message for the model when
// it can't.
func (g *pilotAgent) resolveDescribed(ctx context.Context, rawArgs string, a *pilotArgs) string {
	if g.ground == nil {
		return "click_described isn't available: no click finder model is set. Use element numbers, or look and click_at."
	}
	var d struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &d)
	desc := strings.TrimSpace(d.Description)
	if desc == "" {
		return "Say what to click in description."
	}
	if g.cfg.Screenshots == "never" {
		return "Screenshots are off in Pilot's settings, so the click finder can't see the screen. Use element numbers."
	}
	args := g.privacyArgs(map[string]any{"maxWidth": 1280})
	if g.shotPath != "" {
		args["path"] = g.shotPath
	}
	raw, err := g.io.Call(ctx, "screenshot", args)
	var s pilotShot
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	var img []byte
	if err == nil {
		img, err = os.ReadFile(s.Path)
	}
	if err != nil {
		return "Couldn't take a screenshot for the click finder: " + err.Error()
	}
	g.shot = &s
	out, err := g.ground(ctx, img, s.Width, s.Height, desc)
	if err != nil {
		if ctx.Err() != nil {
			return "Stopped."
		}
		return "The click finder model didn't answer: " + err.Error() + ". Use look and click_at instead."
	}
	x, y, ok := parseGroundPoint(out, s.Width, s.Height)
	if !ok {
		return fmt.Sprintf("The click finder couldn't find %q on the screen. Use look to check the screen, or describe it another way.", clipText(desc, 60))
	}
	if rx, ry, ok := g.zoomRefine(ctx, desc, x, y); ok {
		x, y = rx, ry
	}
	a.X, a.Y = x, y
	return ""
}

var (
	groundNum    = `(-?\d+(?:\.\d+)?)`
	groundBoxRe  = regexp.MustCompile(`<\|box_start\|>\s*\(\s*` + groundNum + `\s*,\s*` + groundNum + `\s*\)\s*,\s*\(\s*` + groundNum + `\s*,\s*` + groundNum + `\s*\)`)
	groundBBoxRe = regexp.MustCompile(`"(?:bbox_2d|bbox|box)"\s*:\s*\[\s*` + groundNum + `\s*,\s*` + groundNum + `\s*,\s*` + groundNum + `\s*,\s*` + groundNum + `\s*\]`)
	groundPairRe = regexp.MustCompile(`"(?:point_2d|point|coordinate|coordinates|click|position)"\s*:\s*\[\s*` + groundNum + `\s*,\s*` + groundNum + `\s*\]`)
	groundXYRe   = regexp.MustCompile(`"x"\s*:\s*` + groundNum + `\s*,\s*"y"\s*:\s*` + groundNum)
	groundTagRe  = regexp.MustCompile(`<point>\s*\(?\s*` + groundNum + `\s*[, ]\s*` + groundNum + `\s*\)?\s*</point>`)
	groundAttrRe = regexp.MustCompile(`x\d?\s*=\s*"?` + groundNum + `"?\s*,?\s*y\d?\s*=\s*"?` + groundNum)
	groundCallRe = regexp.MustCompile(`(?i)(?:click|tap|point)\s*\(\s*(?:x\s*=\s*)?` + groundNum + `\s*,\s*(?:y\s*=\s*)?` + groundNum)
	groundAnyRe  = regexp.MustCompile(groundNum + `\s*,\s*` + groundNum)
	groundNoneRe = regexp.MustCompile(`(?i)^\W*(none|not found|no\b|n/a|null)`)
)

// parseGroundPoint reads a point from a grounding model's answer in any of
// the usual shapes: click(x, y), x,y, {"x":..,"y":..}, {"point_2d":[x,y]},
// {"bbox_2d":[x1,y1,x2,y2]}, <point>x y</point>, <|box_start|>(x1,y1),(x2,y2).
// It returns a point on the 0 to 1000 grid. Answers in image pixels (a
// value over 1000) are scaled by the image size; fractions (both at most 1)
// are scaled to the grid.
func parseGroundPoint(s string, w, h int) (float64, float64, bool) {
	s = strings.TrimSpace(stripThink(s))
	if s == "" || groundNoneRe.MatchString(s) {
		return 0, 0, false
	}
	f := func(v string) float64 { n, _ := strconv.ParseFloat(v, 64); return n }
	var x, y float64
	found := false
	if m := groundBoxRe.FindStringSubmatch(s); m != nil {
		x, y, found = (f(m[1])+f(m[3]))/2, (f(m[2])+f(m[4]))/2, true
	} else if m := groundBBoxRe.FindStringSubmatch(s); m != nil {
		x, y, found = (f(m[1])+f(m[3]))/2, (f(m[2])+f(m[4]))/2, true
	} else {
		for _, re := range []*regexp.Regexp{groundPairRe, groundXYRe, groundTagRe, groundAttrRe, groundCallRe, groundAnyRe} {
			if m := re.FindStringSubmatch(s); m != nil {
				x, y, found = f(m[1]), f(m[2]), true
				break
			}
		}
	}
	if !found || x < 0 || y < 0 {
		return 0, 0, false
	}
	switch {
	case x <= 1 && y <= 1 && (strings.Contains(s, ".") || (x == 0 && y == 0)):
		x, y = x*1000, y*1000
	case (x > 1000 || y > 1000) && w > 0 && h > 0:
		x, y = x*1000/float64(w), y*1000/float64(h)
	}
	if x > 1000 || y > 1000 {
		return 0, 0, false
	}
	return x, y, true
}
