package main

// The Pilot study: saved screens (testdata/pilot-study/*.json) go through a
// real model, and only its first action is checked. Nothing on the Mac is
// touched: the screens are served by a fake helper. It is quick and gives
// the same conditions every run, so model and prompt changes can be compared.
//
//	OWLBRIGHT_STUDY=http://127.0.0.1:1234/v1 OWLBRIGHT_STUDY_MODEL=qwen/qwen4-35b-a3b \
//	  go test -run TestPilotStudy -v -timeout 60m .
//
// OWLBRIGHT_STUDY_KIND (default lmstudio), OWLBRIGHT_STUDY_RUNS (default 10)
// and OWLBRIGHT_STUDY_OUT (a CSV of every trial) are optional. Each screen
// gets 2 warm-up runs, then the runs, with the screen order reversed every
// other round. A hit is a first action that the screen accepts. Screens
// marked holdout are reported apart: they are not used to tune the prompt.

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type studyScreen struct {
	Name    string      `json:"name"`
	Task    string      `json:"task"`
	Holdout bool        `json:"holdout"`
	Tree    pilotTree   `json:"tree"`
	Accept  []studyWant `json:"accept"`
}

type studyWant struct {
	Tool string `json:"tool"`
	ID   *int   `json:"id"`
	Keys string `json:"keys"`
}

var errStudyDone = errors.New("first action seen")

func (s studyScreen) hit(c oaToolCall) bool {
	var a pilotArgs
	_ = json.Unmarshal([]byte(c.Function.Arguments), &a)
	for _, w := range s.Accept {
		if w.Tool != c.Function.Name {
			continue
		}
		if w.ID != nil && (a.ID == nil || *a.ID != *w.ID) {
			continue
		}
		if w.Keys != "" && !strings.EqualFold(strings.ReplaceAll(string(a.Keys), " ", ""), w.Keys) {
			continue
		}
		return true
	}
	return false
}

func loadStudy(t *testing.T) []studyScreen {
	files, _ := filepath.Glob("testdata/pilot-study/*.json")
	var out []studyScreen
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var s studyScreen
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, s)
	}
	return out
}

// The screens themselves must be valid even when no model is set.
func TestPilotStudyScreensLoad(t *testing.T) {
	screens := loadStudy(t)
	if len(screens) < 6 {
		t.Fatalf("only %d screens", len(screens))
	}
	for _, s := range screens {
		if s.Task == "" || len(s.Tree.Nodes) == 0 || len(s.Accept) == 0 {
			t.Fatalf("%s is incomplete", s.Name)
		}
	}
}

func TestPilotStudy(t *testing.T) {
	base := os.Getenv("OWLBRIGHT_STUDY")
	model := os.Getenv("OWLBRIGHT_STUDY_MODEL")
	if base == "" || model == "" {
		t.Skip("set OWLBRIGHT_STUDY and OWLBRIGHT_STUDY_MODEL to run the study against a real model")
	}
	kind := os.Getenv("OWLBRIGHT_STUDY_KIND")
	if kind == "" {
		kind = "lmstudio"
	}
	runs, _ := strconv.Atoi(os.Getenv("OWLBRIGHT_STUDY_RUNS"))
	if runs <= 0 {
		runs = 10
	}
	ep := Endpoint{ID: "study", Name: "study", Kind: kind, BaseURL: base, APIKey: os.Getenv("OWLBRIGHT_STUDY_KEY")}
	cfg := normalizePilot(PilotConfig{Thinking: "off", Screenshots: "never"})
	opt := pilotOptions(cfg, ep, model)
	chat := NewChatService(func(string, any) {})
	screens := loadStudy(t)

	type trial struct {
		screen string
		round  int
		tool   string
		args   string
		hit    bool
		ms     int64
		err    string
	}
	var trials []trial
	once := func(s studyScreen, round int) trial {
		io := &fakePilotIO{tree: s.Tree}
		var first oaToolCall
		var said string
		var ms int64
		g := &pilotAgent{
			io: io, cfg: cfg, shotPath: filepath.Join(t.TempDir(), "s.jpg"), settle: time.Millisecond, selfID: selfBundleID,
			approve: func(context.Context, string, string) (string, error) { return "skip", nil },
			askUser: func(context.Context, string) (string, error) { return "", errStudyDone },
		}
		// Quick open answers some tasks without the model: that counts as
		// the first action.
		g.openApp = func(name string) error {
			if first.Function.Name == "" {
				first = oaToolCall{Function: oaFunction{Name: "open_app", Arguments: fmt.Sprintf(`{"name":%q}`, name)}}
			}
			return errStudyDone
		}
		g.openURL = func(u string) error {
			if first.Function.Name == "" {
				first = oaToolCall{Function: oaFunction{Name: "open_url", Arguments: fmt.Sprintf(`{"url":%q}`, u)}}
			}
			return errStudyDone
		}
		g.model = func(ctx context.Context, msgs []oaMessage, tools []ToolDef, strong bool) (modelTurn, error) {
			if os.Getenv("OWLBRIGHT_STUDY_SHOW") == s.Name {
				t.Logf("%s sees:\n%s", s.Name, contentText(msgs[len(msgs)-1].Content))
			}
			t0 := time.Now()
			turn, err := chat.completeTools(ctx, ep, opt, msgs, tools)
			ms = time.Since(t0).Milliseconds()
			if err != nil {
				return turn, err
			}
			if c, ok := firstCall(turn); ok {
				first = c
			} else {
				said = stripThink(turn.Content)
			}
			return turn, errStudyDone
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_, err := g.Run(ctx, s.Task, "")
		tr := trial{screen: s.Name, round: round, tool: first.Function.Name, args: first.Function.Arguments, ms: ms}
		tr.hit = first.Function.Name != "" && s.hit(first)
		if first.Function.Name == "" {
			switch {
			case said != "":
				tr.err = "no tool call, said: " + clipText(said, 80)
			case err != nil && !errors.Is(err, errStudyDone):
				tr.err = err.Error()
			default:
				tr.err = "no tool call"
			}
		}
		return tr
	}
	for i := 0; i < 2; i++ { // warm-up, not counted
		for _, s := range screens {
			_ = once(s, -1)
		}
	}
	for r := 0; r < runs; r++ {
		order := slices.Clone(screens)
		if r%2 == 1 {
			slices.Reverse(order)
		}
		for _, s := range order {
			tr := once(s, r)
			trials = append(trials, tr)
			t.Logf("%-16s round %d: %s %s hit=%v %d ms %s", tr.screen, r, tr.tool, clipText(tr.args, 60), tr.hit, tr.ms, tr.err)
		}
	}
	if out := os.Getenv("OWLBRIGHT_STUDY_OUT"); out != "" {
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		w := csv.NewWriter(f)
		_ = w.Write([]string{"model", "screen", "round", "tool", "args", "hit", "ms", "error"})
		for _, tr := range trials {
			_ = w.Write([]string{model, tr.screen, strconv.Itoa(tr.round), tr.tool, tr.args, strconv.FormatBool(tr.hit), strconv.FormatInt(tr.ms, 10), tr.err})
		}
		w.Flush()
		f.Close()
	}
	// Summary: hits and the median time of correct trials, per screen.
	var hits, total, hHits, hTotal int
	for _, s := range screens {
		var n, h int
		var ok []int64
		for _, tr := range trials {
			if tr.screen != s.Name {
				continue
			}
			n++
			if tr.hit {
				h++
				ok = append(ok, tr.ms)
			}
		}
		sort.Slice(ok, func(i, j int) bool { return ok[i] < ok[j] })
		med := "-"
		if len(ok) > 0 {
			med = fmt.Sprintf("%d ms", ok[len(ok)/2])
		}
		tag := ""
		if s.Holdout {
			tag = " (held out)"
			hHits, hTotal = hHits+h, hTotal+n
		} else {
			hits, total = hits+h, total+n
		}
		t.Logf("%-16s %d/%d, median %s%s", s.Name, h, n, med, tag)
	}
	t.Logf("%s: %d/%d on tuned screens, %d/%d held out", model, hits, total, hHits, hTotal)
}
