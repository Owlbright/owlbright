package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Image and video generation, run locally through uvx:
//   - images: mflux (Z-Image Turbo to create, FLUX.2 Klein 4B to edit)
//   - video:  ltx-2-mlx with the 8-bit LTX-2.3 model (text or image to video)
//
// The chat model calls these as tools. Results are saved in the data folder
// under media/ and shown in the chat.

const (
	mfluxPkg     = "mflux==0.25.0"
	ltxCommit    = "fb838fbdde30b8f93b6bdf27099528946181c524"
	ltxRepo      = "git+https://github.com/dgrauet/ltx-2-mlx@" + ltxCommit
	ltxModel     = "dgrauet/ltx-2.3-mlx-q8"
	mediaPython  = "3.12"
	toolNewImage = "create_image"
	toolEdit     = "edit_image"
	toolVideo    = "create_video"
)

// MediaFile is an image or video a tool produced, shown under the tool call.
type MediaFile struct {
	Kind string `json:"kind"` // image | video
	Name string `json:"name"` // file name in the media folder
}

func isMediaTool(name string) bool {
	return name == toolNewImage || name == toolEdit || (name == toolVideo && videoEdition)
}

func mediaToolDefs() []ToolDef {
	defs := allMediaToolDefs()
	if !videoEdition {
		defs = defs[:len(defs)-1] // the video tool is last
	}
	return defs
}

func allMediaToolDefs() []ToolDef {
	imageRef := `"image": {"type": "string", "description": "Which image to use: a number for an image the user attached in this chat (1 = first, -1 = most recent), or the file name of an image created earlier in this chat. Defaults to the most recent image."}`
	return []ToolDef{
		{
			Name:        toolNewImage,
			Description: "Create an image from a text description, on this Mac. Takes about 10 to 60 seconds. Write a detailed visual prompt in English. The image is shown to the user automatically, so don't repeat its file name unless asked.",
			Parameters: json.RawMessage(`{"type": "object", "properties": {
				"prompt": {"type": "string", "description": "Detailed description of the image"},
				"aspect": {"type": "string", "enum": ["square", "landscape", "portrait", "wide"], "description": "Shape of the image. Default square."},
				"seed": {"type": "integer", "description": "Optional seed to repeat a result"}
			}, "required": ["prompt"]}`),
		},
		{
			Name:        toolEdit,
			Description: "Edit an image the user attached, or one created earlier, following an instruction (for example: make it night, remove the car, change the style to watercolor). Runs on this Mac and takes about 20 to 90 seconds.",
			Parameters: json.RawMessage(`{"type": "object", "properties": {
				"instruction": {"type": "string", "description": "What to change, in plain words"},
				` + imageRef + `,
				"seed": {"type": "integer", "description": "Optional seed"}
			}, "required": ["instruction"]}`),
		},
		{
			Name:        toolVideo,
			Description: "Create a short video (about 4 seconds, with sound) from a text description, or animate an image. Runs on this Mac and takes several minutes; the chat model is unloaded while it runs and reloaded after. Use only when the user asks for a video.",
			Parameters: json.RawMessage(`{"type": "object", "properties": {
				"prompt": {"type": "string", "description": "Detailed description of the scene, motion and sound"},
				"animate_image": {"type": "boolean", "description": "true to start the video from an image (the user's attached image or one created earlier)"},
				` + imageRef + `,
				"aspect": {"type": "string", "enum": ["landscape", "portrait", "square"], "description": "Default landscape"},
				"seconds": {"type": "integer", "enum": [2, 4, 5], "description": "Length. Default 4."},
				"seed": {"type": "integer"}
			}, "required": ["prompt"]}`),
		},
	}
}

func (a *App) mediaDir() string { return filepath.Join(a.store.Dir(), "media") }

// mediaJob holds what a media tool needs from the chat it runs in.
type mediaJob struct {
	a        *App
	inputs   []string // images the user attached in this chat, oldest first
	ep       Endpoint
	model    string
	progress func(string)
}

var mediaMu sync.Mutex // one generation at a time: they each need a lot of memory

func (j mediaJob) run(ctx context.Context, name, rawArgs string) (string, []MediaFile, error) {
	if _, err := resolveCommand("uvx"); err != nil {
		return "", nil, errors.New("image and video generation need uv. Install it in Settings → Tools (Install uv), or run: brew install uv")
	}
	var args struct {
		Prompt       string `json:"prompt"`
		Instruction  string `json:"instruction"`
		Aspect       string `json:"aspect"`
		Image        any    `json:"image"`
		AnimateImage bool   `json:"animate_image"`
		Seconds      int    `json:"seconds"`
		Seed         *int64 `json:"seed"`
	}
	if strings.TrimSpace(rawArgs) != "" {
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return "", nil, fmt.Errorf("the tool arguments aren't valid JSON: %v", err)
		}
	}
	if err := os.MkdirAll(j.a.mediaDir(), 0o755); err != nil {
		return "", nil, err
	}
	seed := time.Now().UnixNano() % 1_000_000_000
	if args.Seed != nil {
		seed = *args.Seed
	}
	j.progress("Waiting for another generation to finish…")
	mediaMu.Lock()
	defer mediaMu.Unlock()

	switch name {
	case toolNewImage:
		if strings.TrimSpace(args.Prompt) == "" {
			return "", nil, errors.New("prompt is empty")
		}
		w, h := imageSize(args.Aspect)
		out := filepath.Join(j.a.mediaDir(), "img-"+newID()+".png")
		cmd := []string{"--python", mediaPython, "--from", mfluxPkg, "mflux-generate-z-image-turbo",
			"-q", "8", "--prompt", args.Prompt, "--width", strconv.Itoa(w), "--height", strconv.Itoa(h),
			"--seed", strconv.FormatInt(seed, 10), "--output", out}
		if err := j.uvx(ctx, cmd, "Creating the image"); err != nil {
			return "", nil, err
		}
		if err := mustExist(out); err != nil {
			return "", nil, err
		}
		f := filepath.Base(out)
		return fmt.Sprintf("Created the image %s (%dx%d, seed %d). It is shown to the user.", f, w, h, seed), []MediaFile{{Kind: "image", Name: f}}, nil

	case toolEdit:
		instr := strings.TrimSpace(args.Instruction)
		if instr == "" {
			instr = strings.TrimSpace(args.Prompt)
		}
		if instr == "" {
			return "", nil, errors.New("instruction is empty")
		}
		src, err := j.pickImage(args.Image)
		if err != nil {
			return "", nil, err
		}
		out := filepath.Join(j.a.mediaDir(), "img-"+newID()+".png")
		cmd := []string{"--python", mediaPython, "--from", mfluxPkg, "mflux-generate-flux2-edit",
			"-q", "8", "--image-paths", src, "--prompt", instr,
			"--seed", strconv.FormatInt(seed, 10), "--output", out}
		if err := j.uvx(ctx, cmd, "Editing the image"); err != nil {
			return "", nil, err
		}
		if err := mustExist(out); err != nil {
			return "", nil, err
		}
		f := filepath.Base(out)
		return fmt.Sprintf("Edited the image and saved it as %s (seed %d). It is shown to the user.", f, seed), []MediaFile{{Kind: "image", Name: f}}, nil

	case toolVideo:
		if strings.TrimSpace(args.Prompt) == "" {
			return "", nil, errors.New("prompt is empty")
		}
		w, h := videoSize(args.Aspect)
		frames := videoFrames(args.Seconds)
		out := filepath.Join(j.a.mediaDir(), "vid-"+newID()+".mp4")
		cmd := []string{"--python", mediaPython,
			"--from", "ltx-pipelines-mlx @ " + ltxRepo + "#subdirectory=packages/ltx-pipelines-mlx",
			"--with", "ltx-core-mlx @ " + ltxRepo + "#subdirectory=packages/ltx-core-mlx",
			"ltx-2-mlx", "generate", "--distilled", "--model", ltxModel,
			"-p", args.Prompt, "-o", out, "-W", strconv.Itoa(w), "-H", strconv.Itoa(h),
			"-f", strconv.Itoa(frames), "--frame-rate", "24", "-s", strconv.FormatInt(seed, 10)}
		if args.AnimateImage || args.Image != nil {
			src, err := j.pickImage(args.Image)
			if err != nil {
				return "", nil, err
			}
			cmd = append(cmd, "--image", src)
		}
		restore := j.freeMemory(ctx)
		err := j.uvx(ctx, cmd, "Creating the video")
		restore()
		if err != nil {
			return "", nil, err
		}
		if err := mustExist(out); err != nil {
			return "", nil, err
		}
		f := filepath.Base(out)
		return fmt.Sprintf("Created the video %s (%dx%d, %d frames at 24 fps, seed %d). It is shown to the user.", f, w, h, frames, seed), []MediaFile{{Kind: "video", Name: f}}, nil
	}
	return "", nil, fmt.Errorf("unknown media tool %q", name)
}

func imageSize(aspect string) (int, int) {
	switch aspect {
	case "landscape":
		return 1216, 832
	case "portrait":
		return 832, 1216
	case "wide":
		return 1344, 768
	}
	return 1024, 1024
}

// Sizes are multiples of 64, as the distilled two-stage pipeline needs.
func videoSize(aspect string) (int, int) {
	switch aspect {
	case "portrait":
		return 512, 768
	case "square":
		return 640, 640
	}
	return 768, 512
}

// Frame counts are 8k+1 at 24 fps.
func videoFrames(seconds int) int {
	switch seconds {
	case 2:
		return 49
	case 5:
		return 121
	}
	return 97
}

func mustExist(p string) error {
	if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
		return errors.New("the generator finished but didn't write a file. Check the log in Settings → Tools → Image and video")
	}
	return nil
}

// pickImage resolves the "image" argument to a file path.
func (j mediaJob) pickImage(v any) (string, error) {
	var s string
	switch x := v.(type) {
	case nil:
	case float64:
		s = strconv.Itoa(int(x))
	case string:
		s = strings.TrimSpace(x)
	}
	if s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			if len(j.inputs) == 0 {
				return "", errors.New("no image is attached in this chat. Ask the user to attach one")
			}
			i := n - 1
			if n < 0 {
				i = len(j.inputs) + n
			}
			if i < 0 || i >= len(j.inputs) {
				return "", fmt.Errorf("there are %d attached images; image %d doesn't exist", len(j.inputs), n)
			}
			return j.inputs[i], nil
		}
		name := filepath.Base(s)
		p := filepath.Join(j.a.mediaDir(), name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("can't find an image called %s", name)
	}
	if len(j.inputs) > 0 {
		return j.inputs[len(j.inputs)-1], nil
	}
	return "", errors.New("no image is attached in this chat. Ask the user to attach one, or create one first")
}

// freeMemory unloads the chat model before a video run and returns a
// function that loads it again.
func (j mediaJob) freeMemory(ctx context.Context) func() {
	a := j.a
	ds4Was := a.server.Status().State == "ready"
	if ds4Was {
		j.progress("Unloading the chat model to make room…")
		if err := a.server.Stop(); err != nil {
			ds4Was = false
		}
	}
	if !j.ep.Managed && j.model != "" {
		a.unloadEndpointModel(j.ep, j.model)
	}
	return func() {
		if !ds4Was {
			return
		}
		j.progress("Loading the chat model again…")
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_ = a.server.EnsureReady(rctx, j.progress)
	}
}

// uvx runs one generator and streams its progress lines.
func (j mediaJob) uvx(ctx context.Context, args []string, what string) error {
	uvx, err := resolveCommand("uvx")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	logPath := filepath.Join(j.a.mediaDir(), "generate.log")
	logf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()
	fmt.Fprintf(logf, "$ uvx %s\n", strings.Join(args, " "))

	cmd := exec.Command(uvx, args...)
	cmd.Env = append(os.Environ(), "PATH="+pathWithExtras(), "PYTHONUNBUFFERED=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	j.progress(what + ": getting ready (the first run downloads the model)…")
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	var lastLines []string
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		sc.Split(splitCRLF)
		var last time.Time
		for sc.Scan() {
			line := cleanProgress(sc.Text())
			if line == "" {
				continue
			}
			fmt.Fprintln(logf, line)
			lastLines = append(lastLines, line)
			if len(lastLines) > 8 {
				lastLines = lastLines[1:]
			}
			if time.Since(last) > 700*time.Millisecond {
				last = time.Now()
				j.progress(what + ": " + truncate(line, 140))
			}
		}
	}()
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait(); pw.Close() }()
	select {
	case err = <-waitErr:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-waitErr:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waitErr
		}
		<-done
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("generation took longer than 90 minutes and was stopped")
		}
		return ctx.Err()
	}
	<-done
	if err != nil {
		tail := strings.Join(lastLines, "\n")
		if tail == "" {
			tail = err.Error()
		}
		return fmt.Errorf("generation failed:\n%s", truncate(tail, 1200))
	}
	return nil
}

// splitCRLF splits on \n and \r so tqdm progress bars become separate lines.
func splitCRLF(data []byte, atEOF bool) (int, []byte, error) {
	for i, b := range data {
		if b == '\n' || b == '\r' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func cleanProgress(s string) string {
	return strings.TrimSpace(ansiRE.ReplaceAllString(s, ""))
}

// saveInputImages writes the images attached in a chat to media/inputs so the
// generators can read them, and returns their paths, oldest first.
func (a *App) saveInputImages(msgs []Message) []string {
	var out []string
	dir := filepath.Join(a.mediaDir(), "inputs")
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, at := range m.Attachments {
			if at.Kind != "image" || !strings.HasPrefix(at.Content, "data:") {
				continue
			}
			comma := strings.IndexByte(at.Content, ',')
			if comma < 0 || !strings.Contains(at.Content[:comma], ";base64") {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(at.Content[comma+1:])
			if err != nil {
				continue
			}
			ext := ".png"
			switch {
			case strings.Contains(at.Content[:comma], "jpeg"), strings.Contains(at.Content[:comma], "jpg"):
				ext = ".jpg"
			case strings.Contains(at.Content[:comma], "webp"):
				ext = ".webp"
			}
			sum := sha256.Sum256(raw)
			p := filepath.Join(dir, hex.EncodeToString(sum[:8])+ext)
			if _, err := os.Stat(p); err != nil {
				if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(p, raw, 0o644) != nil {
					continue
				}
			}
			out = append(out, p)
		}
	}
	return out
}

// MediaLog returns the output of the last generation.
func (a *App) MediaLog() string {
	b, err := os.ReadFile(filepath.Join(a.mediaDir(), "generate.log"))
	if err != nil {
		return ""
	}
	if len(b) > 20000 {
		b = b[len(b)-20000:]
	}
	return string(b)
}

// RevealMedia shows a generated file in Finder.
func (a *App) RevealMedia(name string) error {
	p := filepath.Join(a.mediaDir(), filepath.Base(name))
	if _, err := os.Stat(p); err != nil {
		return err
	}
	return exec.Command("open", "-R", p).Run()
}
