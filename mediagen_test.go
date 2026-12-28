package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeUVX puts a uvx script first on PATH. It prints progress, records its
// arguments and writes a file at the --output / -o path.
func fakeUVX(t *testing.T, fail bool) string {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	body := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
printf 'Downloading 10%%\r50%%\r100%%\n'
`
	if fail {
		body += "echo 'RuntimeError: out of memory' >&2\nexit 3\n"
	} else {
		body += `out=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--output" ] || [ "$prev" = "-o" ]; then out="$a"; fi
  prev="$a"
done
echo data > "$out"
`
	}
	if err := os.WriteFile(filepath.Join(dir, "uvx"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func readArgs(t *testing.T, p string) []string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func has(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		ok := true
		for k, s := range seq {
			if args[i+k] != s {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestMediaToolDefsAreValidJSON(t *testing.T) {
	for _, d := range mediaToolDefs() {
		var v map[string]any
		if err := json.Unmarshal(d.Parameters, &v); err != nil {
			t.Fatalf("%s: %v", d.Name, err)
		}
	}
}

func TestVideoSizesAndFrames(t *testing.T) {
	for _, a := range []string{"", "landscape", "portrait", "square"} {
		w, h := videoSize(a)
		if w%64 != 0 || h%64 != 0 {
			t.Fatalf("%s: %dx%d not multiples of 64", a, w, h)
		}
	}
	for _, s := range []int{0, 2, 4, 5, 9} {
		if f := videoFrames(s); f%8 != 1 {
			t.Fatalf("%d seconds gives %d frames, not 8k+1", s, f)
		}
	}
}

func TestCreateImageRunsMflux(t *testing.T) {
	argsFile := fakeUVX(t, false)
	a := newTestApp(t)
	var progress []string
	tb := toolBridge{a: a, job: &mediaJob{a: a}}
	text, media, handled, err := tb.CallMedia(context.Background(), toolNewImage, `{"prompt":"a red fox","aspect":"portrait","seed":7}`, func(p string) { progress = append(progress, p) })
	if err != nil || !handled {
		t.Fatalf("err=%v handled=%v", err, handled)
	}
	if len(media) != 1 || media[0].Kind != "image" || !strings.Contains(text, media[0].Name) {
		t.Fatalf("bad result: %q %+v", text, media)
	}
	if _, err := os.Stat(filepath.Join(a.mediaDir(), media[0].Name)); err != nil {
		t.Fatal("output file missing")
	}
	args := readArgs(t, argsFile)
	for _, seq := range [][]string{
		{"--python", "3.12"}, {"--from", mfluxPkg}, {"mflux-generate-z-image-turbo"},
		{"-q", "8"}, {"--prompt", "a red fox"}, {"--width", "832"}, {"--height", "1216"}, {"--seed", "7"},
	} {
		if !has(args, seq...) {
			t.Fatalf("missing %v in %v", seq, args)
		}
	}
	if len(progress) == 0 {
		t.Fatal("no progress reported")
	}
}

func TestEditUsesAttachedImage(t *testing.T) {
	argsFile := fakeUVX(t, false)
	a := newTestApp(t)
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG fake"))
	jpg := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte("jpeg fake"))
	inputs := a.saveInputImages([]Message{
		{Role: "user", Attachments: []Attachment{{Kind: "image", Content: png}}},
		{Role: "assistant"},
		{Role: "user", Attachments: []Attachment{{Kind: "image", Content: jpg}, {Kind: "", Content: "text file"}}},
	})
	if len(inputs) != 2 || !strings.HasSuffix(inputs[1], ".jpg") {
		t.Fatalf("inputs: %v", inputs)
	}
	tb := toolBridge{a: a, job: &mediaJob{a: a, inputs: inputs}}
	_, media, _, err := tb.CallMedia(context.Background(), toolEdit, `{"instruction":"make it night","image":1}`, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	args := readArgs(t, argsFile)
	if !has(args, "mflux-generate-flux2-edit") || !has(args, "--image-paths", inputs[0]) || !has(args, "--prompt", "make it night") {
		t.Fatalf("args: %v", args)
	}
	// Editing the image just made, by file name.
	_, _, _, err = tb.CallMedia(context.Background(), toolEdit, `{"instruction":"add snow","image":"`+media[0].Name+`"}`, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if !has(readArgs(t, argsFile), "--image-paths", filepath.Join(a.mediaDir(), media[0].Name)) {
		t.Fatal("didn't use the earlier result")
	}
	// No attachment and no earlier image: a clear error.
	tb2 := toolBridge{a: a, job: &mediaJob{a: a}}
	if _, _, _, err := tb2.CallMedia(context.Background(), toolEdit, `{"instruction":"x"}`, func(string) {}); err == nil || !strings.Contains(err.Error(), "attach") {
		t.Fatalf("expected an attach error, got %v", err)
	}
}

func TestVideoAnimatesImage(t *testing.T) {
	if !videoEdition {
		t.Skip("this build has no video tool")
	}
	argsFile := fakeUVX(t, false)
	a := newTestApp(t)
	img := filepath.Join(t.TempDir(), "in.png")
	os.WriteFile(img, []byte("x"), 0o644)
	tb := toolBridge{a: a, job: &mediaJob{a: a, inputs: []string{img}}}
	_, media, _, err := tb.CallMedia(context.Background(), toolVideo, `{"prompt":"waves","animate_image":true,"seconds":5,"aspect":"portrait"}`, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(media) != 1 || media[0].Kind != "video" || !strings.HasSuffix(media[0].Name, ".mp4") {
		t.Fatalf("media: %+v", media)
	}
	args := readArgs(t, argsFile)
	for _, seq := range [][]string{
		{"ltx-2-mlx", "generate", "--distilled", "--model", ltxModel},
		{"-W", "512"}, {"-H", "768"}, {"-f", "121"}, {"--frame-rate", "24"}, {"--image", img},
		{"--from", "ltx-pipelines-mlx @ " + ltxRepo + "#subdirectory=packages/ltx-pipelines-mlx"},
		{"--with", "ltx-core-mlx @ " + ltxRepo + "#subdirectory=packages/ltx-core-mlx"},
	} {
		if !has(args, seq...) {
			t.Fatalf("missing %v in %v", seq, args)
		}
	}
}

func TestGenerationFailureShowsOutput(t *testing.T) {
	fakeUVX(t, true)
	a := newTestApp(t)
	tb := toolBridge{a: a, job: &mediaJob{a: a}}
	_, _, _, err := tb.CallMedia(context.Background(), toolNewImage, `{"prompt":"x"}`, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("expected the tool's error text, got %v", err)
	}
	if !strings.Contains(a.MediaLog(), "out of memory") {
		t.Fatal("log should keep the output")
	}
}

func TestMediaToolsFollowSetting(t *testing.T) {
	a := newTestApp(t)
	tb := toolBridge{a: a, job: &mediaJob{a: a}}
	count := func() int {
		n := 0
		for _, d := range tb.ToolDefs() {
			if isMediaTool(d.Name) {
				n++
			}
		}
		return n
	}
	if count() != len(mediaToolDefs()) || count() < 2 {
		t.Fatal("media tools should be on by default")
	}
	if tb.NeedsApproval(toolNewImage) {
		t.Fatal("local generation shouldn't need approval")
	}
	a.mu.Lock()
	a.settings.MediaEnabled = false
	a.mu.Unlock()
	if count() != 0 {
		t.Fatal("media tools should be hidden when turned off")
	}
	// API callers never get them.
	api := apiTools{toolBridge{a: a}}
	for _, d := range api.ToolDefs() {
		if isMediaTool(d.Name) {
			t.Fatal("API tools must not include media tools")
		}
	}
	// Upgrading from v3 turns them on once.
	old := DefaultSettings()
	old.Version = 3
	old.MediaEnabled = false
	if !normalizeSettings(old).MediaEnabled {
		t.Fatal("v3 → v4 should enable media")
	}
	cur := normalizeSettings(DefaultSettings())
	cur.MediaEnabled = false
	if normalizeSettings(cur).MediaEnabled {
		t.Fatal("turning it off must stick")
	}
}

func TestMediaFileServing(t *testing.T) {
	a := newTestApp(t)
	os.MkdirAll(a.mediaDir(), 0o755)
	os.WriteFile(filepath.Join(a.mediaDir(), "img-1.png"), []byte("png"), 0o644)
	os.WriteFile(filepath.Join(a.store.Dir(), "settings.json.secret"), []byte("no"), 0o644)
	h := modelFiles{a}
	for path, want := range map[string]int{
		"/media/img-1.png":                   200,
		"/media/../settings.json":            404,
		"/media/%2e%2e/settings.json.secret": 404,
		"/media/missing.png":                 404,
		"/media/":                            404,
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != want {
			t.Fatalf("%s: got %d, want %d", path, rr.Code, want)
		}
	}
}

func TestNoUVGivesHelpfulError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if _, lookErr := resolveCommand("uvx"); lookErr == nil {
		t.Skip("uvx is installed in a system folder on this machine")
	}
	a := newTestApp(t)
	tb := toolBridge{a: a, job: &mediaJob{a: a}}
	_, _, _, err := tb.CallMedia(context.Background(), toolNewImage, `{"prompt":"x"}`, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "Install uv") {
		t.Fatalf("got %v", err)
	}
}
