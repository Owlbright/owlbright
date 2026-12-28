package main

// Model library: what's installed for ds4, LM Studio and Ollama, disk use,
// deleting (to the Trash), and downloading from Hugging Face or Ollama.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type InstalledModel struct {
	Source     string `json:"source"` // ds4 | lmstudio | ollama
	EndpointID string `json:"endpointId"`
	Name       string `json:"name"`
	ID         string `json:"id"`   // model id to chat with (LM Studio key, Ollama name)
	Path       string `json:"path"` // file or folder on disk, if known
	Bytes      int64  `json:"bytes"`
	Format     string `json:"format,omitempty"`
	Active     bool   `json:"active,omitempty"` // ds4: the file ds4flash.gguf points to
}

type LibraryInfo struct {
	Models    []InstalledModel `json:"models"`
	DiskFree  int64            `json:"diskFree"`
	DiskTotal int64            `json:"diskTotal"`
	Notes     []string         `json:"notes"`
	LMDir     string           `json:"lmDir"`
}

type HFRepo struct {
	ID        string `json:"id"`
	Downloads int    `json:"downloads"`
	Likes     int    `json:"likes"`
	Updated   string `json:"updated"`
}

type HFFile struct {
	Name  string   `json:"name"`  // display name (split files grouped)
	Files []string `json:"files"` // paths in the repo
	Bytes int64    `json:"bytes"`
	Quant string   `json:"quant,omitempty"`
}

type DownloadJob struct {
	ID      string `json:"id"`
	Target  string `json:"target"` // lmstudio | ollama | ds4
	Name    string `json:"name"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"` // -1 unknown
	Status  string `json:"status"` // downloading | done | error | cancelled
	Message string `json:"message,omitempty"`

	cancel context.CancelFunc
}

type library struct {
	mu   sync.Mutex
	jobs map[string]*DownloadJob
}

// lmModelsDir is where LM Studio keeps models.
func lmModelsDir() string {
	home, _ := os.UserHomeDir()
	for _, d := range []string{filepath.Join(home, ".lmstudio", "models"), filepath.Join(home, ".cache", "lm-studio", "models")} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return filepath.Join(home, ".lmstudio", "models")
}

func diskSpace(p string) (free, total int64) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(p, &s); err != nil {
		return 0, 0
	}
	return int64(s.Bavail) * int64(s.Bsize), int64(s.Blocks) * int64(s.Bsize)
}

func dirSize(root string) int64 {
	var n int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Library lists installed models.
func (a *App) Library() LibraryInfo {
	st := a.GetSettings()
	home, _ := os.UserHomeDir()
	info := LibraryInfo{Models: []InstalledModel{}, Notes: []string{}, LMDir: lmModelsDir()}
	info.DiskFree, info.DiskTotal = diskSpace(home)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, ep := range st.Endpoints {
		switch ep.Kind {
		case "ds4":
			info.Models = append(info.Models, ds4Models(st.Server.Ds4Dir, ep.ID)...)
		case "lmstudio":
			info.Models = append(info.Models, lmStudioInstalled(info.LMDir, ep.ID)...)
		case "ollama":
			models, err := ollamaList(ctx, ep, "/api/tags")
			if err != nil {
				info.Notes = append(info.Notes, "Ollama isn't running, so its models aren't listed.")
				continue
			}
			for _, m := range models {
				info.Models = append(info.Models, InstalledModel{Source: "ollama", EndpointID: ep.ID, Name: m.Name, ID: m.Name, Bytes: m.Size})
			}
		}
	}
	return info
}

func ds4Models(ds4Dir, epID string) []InstalledModel {
	dir := expandHome(ds4Dir)
	active := ""
	if p, err := filepath.EvalSymlinks(filepath.Join(dir, "ds4flash.gguf")); err == nil {
		active = p
	}
	out := []InstalledModel{}
	seen := map[string]bool{}
	for _, pattern := range []string{filepath.Join(dir, "*.gguf"), filepath.Join(dir, "gguf", "*.gguf")} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			fi, err := os.Lstat(m)
			if err != nil || fi.Mode()&os.ModeSymlink != 0 || seen[m] {
				continue
			}
			seen[m] = true
			real, _ := filepath.EvalSymlinks(m)
			out = append(out, InstalledModel{Source: "ds4", EndpointID: epID, Name: filepath.Base(m), ID: filepath.Base(m),
				Path: m, Bytes: fi.Size(), Format: "gguf", Active: real != "" && real == active})
		}
	}
	return out
}

// lmStudioInstalled reads LM Studio's models folder: publisher/repo/files.
func lmStudioInstalled(root, epID string) []InstalledModel {
	out := []InstalledModel{}
	pubs, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, pub := range pubs {
		if !pub.IsDir() || strings.HasPrefix(pub.Name(), ".") {
			continue
		}
		repos, _ := os.ReadDir(filepath.Join(root, pub.Name()))
		for _, repo := range repos {
			if !repo.IsDir() || strings.HasPrefix(repo.Name(), ".") {
				continue
			}
			p := filepath.Join(root, pub.Name(), repo.Name())
			format := "mlx"
			if g, _ := filepath.Glob(filepath.Join(p, "*.gguf")); len(g) > 0 {
				format = "gguf"
			}
			out = append(out, InstalledModel{Source: "lmstudio", EndpointID: epID, Name: pub.Name() + "/" + repo.Name(),
				ID: repo.Name(), Path: p, Bytes: dirSize(p), Format: format})
		}
	}
	return out
}

// moveToTrash moves a file or folder into ~/.Trash so it can be restored.
func moveToTrash(p string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	trash := filepath.Join(home, ".Trash")
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return err
	}
	dest := filepath.Join(trash, filepath.Base(p))
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = filepath.Join(trash, fmt.Sprintf("%s %d", filepath.Base(p), i))
	}
	return os.Rename(p, dest)
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// DeleteModel removes an installed model. Files go to the Trash; Ollama
// models are deleted through Ollama.
func (a *App) DeleteModel(m InstalledModel) error {
	st := a.GetSettings()
	switch m.Source {
	case "ds4":
		if !within(expandHome(st.Server.Ds4Dir), m.Path) || filepath.Ext(m.Path) != ".gguf" {
			return errors.New("that file isn't in the ds4 folder")
		}
		return moveToTrash(m.Path)
	case "lmstudio":
		if !within(lmModelsDir(), m.Path) {
			return errors.New("that folder isn't in LM Studio's models folder")
		}
		return moveToTrash(m.Path)
	case "ollama":
		ep, err := a.endpoint(m.EndpointID)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return postJSON(ctx, "DELETE", rootURL(ep)+"/api/delete", map[string]any{"model": m.ID}, nil)
	}
	return fmt.Errorf("unknown source %q", m.Source)
}

// RevealPath shows a file or folder in Finder.
func (a *App) RevealPath(p string) error {
	return exec.Command("open", "-R", expandHome(p)).Run()
}

// ---- Hugging Face ----

var hfClient = &http.Client{Timeout: 20 * time.Second}

func (a *App) SearchHF(query string) ([]HFRepo, error) {
	q := url.Values{"search": {strings.TrimSpace(query)}, "filter": {"gguf"}, "sort": {"downloads"}, "direction": {"-1"}, "limit": {"30"}}
	var raw []struct {
		ID           string `json:"id"`
		Downloads    int    `json:"downloads"`
		Likes        int    `json:"likes"`
		LastModified string `json:"lastModified"`
	}
	if err := hfGet("/api/models?"+q.Encode(), &raw); err != nil {
		return nil, err
	}
	out := make([]HFRepo, 0, len(raw))
	for _, r := range raw {
		out = append(out, HFRepo{ID: r.ID, Downloads: r.Downloads, Likes: r.Likes, Updated: r.LastModified})
	}
	return out, nil
}

func hfGet(path string, v any) error {
	resp, err := hfClient.Get(hfBase + path)
	if err != nil {
		return fmt.Errorf("can't reach Hugging Face: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Hugging Face: %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

var splitRe = regexp.MustCompile(`-(\d{5})-of-(\d{5})\.gguf$`)
var quantRe = regexp.MustCompile(`(?i)(IQ\d_[A-Z]+|Q\d_K_[A-Z]+|Q\d_K|Q\d_\d|Q\d|F16|BF16|F32|UD-[A-Z0-9_]+)`)

// HFFiles lists a repo's GGUF files, grouping split files into one entry.
func (a *App) HFFiles(repo string) ([]HFFile, error) {
	if !validRepo(repo) {
		return nil, errors.New("not a Hugging Face repo name")
	}
	var raw []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
		LFS  *struct {
			Size int64 `json:"size"`
		} `json:"lfs"`
	}
	if err := hfGet("/api/models/"+repo+"/tree/main?recursive=true", &raw); err != nil {
		return nil, err
	}
	groups := map[string]*HFFile{}
	for _, f := range raw {
		if f.Type != "file" || !strings.HasSuffix(strings.ToLower(f.Path), ".gguf") {
			continue
		}
		size := f.Size
		if f.LFS != nil && f.LFS.Size > 0 {
			size = f.LFS.Size
		}
		key := splitRe.ReplaceAllString(f.Path, ".gguf")
		g := groups[key]
		if g == nil {
			g = &HFFile{Name: key, Quant: quantRe.FindString(filepath.Base(key))}
			groups[key] = g
		}
		g.Files = append(g.Files, f.Path)
		g.Bytes += size
	}
	out := make([]HFFile, 0, len(groups))
	for _, g := range groups {
		sort.Strings(g.Files)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes < out[j].Bytes })
	return out, nil
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validRepo(r string) bool { return repoRe.MatchString(r) && !strings.Contains(r, "..") }

// ---- downloads ----

func (a *App) DownloadJobs() []DownloadJob {
	a.lib.mu.Lock()
	defer a.lib.mu.Unlock()
	out := []DownloadJob{}
	for _, j := range a.lib.jobs {
		out = append(out, *j)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (a *App) CancelDownload(id string) {
	a.lib.mu.Lock()
	j := a.lib.jobs[id]
	a.lib.mu.Unlock()
	if j != nil && j.cancel != nil {
		j.cancel()
	}
}

func (a *App) newJob(target, name string) (*DownloadJob, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &DownloadJob{ID: fmt.Sprintf("%d-%s", time.Now().UnixNano(), newID()[:6]), Target: target, Name: name, Total: -1, Status: "downloading", cancel: cancel}
	a.lib.mu.Lock()
	if a.lib.jobs == nil {
		a.lib.jobs = map[string]*DownloadJob{}
	}
	a.lib.jobs[j.ID] = j
	a.lib.mu.Unlock()
	a.emitJob(j)
	return j, ctx
}

func (a *App) emitJob(j *DownloadJob) {
	a.lib.mu.Lock()
	c := *j
	a.lib.mu.Unlock()
	a.emit("library:job", c)
}

func (a *App) updateJob(j *DownloadJob, fn func(j *DownloadJob)) {
	a.lib.mu.Lock()
	fn(j)
	a.lib.mu.Unlock()
	a.emitJob(j)
}

func (a *App) finishJob(j *DownloadJob, ctx context.Context, err error) {
	a.updateJob(j, func(j *DownloadJob) {
		switch {
		case ctx.Err() != nil:
			j.Status, j.Message = "cancelled", "Cancelled. Starting again resumes where it stopped."
		case err != nil:
			j.Status, j.Message = "error", err.Error()
		default:
			j.Status = "done"
			if j.Total > 0 {
				j.Done = j.Total
			}
		}
	})
}

// DownloadHF downloads a GGUF (all parts) into LM Studio's models folder.
func (a *App) DownloadHF(repo string, file HFFile) (string, error) {
	if !validRepo(repo) || len(file.Files) == 0 {
		return "", errors.New("pick a file to download")
	}
	root := filepath.Join(lmModelsDir(), repo)
	for _, f := range file.Files {
		if !within(root, filepath.Join(root, f)) || !strings.HasSuffix(strings.ToLower(f), ".gguf") {
			return "", errors.New("unexpected file name")
		}
	}
	free, _ := diskSpace(filepath.Dir(lmModelsDir()))
	if free > 0 && file.Bytes > free-(5<<30) {
		return "", fmt.Errorf("not enough disk space: %s needs %s, %s free", file.Name, gib(file.Bytes), gib(free))
	}
	j, ctx := a.newJob("lmstudio", repo+" · "+filepath.Base(file.Name))
	a.updateJob(j, func(j *DownloadJob) { j.Total = file.Bytes })
	go func() {
		var base int64
		var err error
		for _, f := range file.Files {
			dest := filepath.Join(root, f)
			if fi, e := os.Stat(dest); e == nil {
				base += fi.Size()
				continue
			}
			start := base
			err = downloadFile(ctx, fmt.Sprintf("%s/%s/resolve/main/%s", hfBase, repo, f), dest, func(done, _ int64) {
				a.updateJob(j, func(j *DownloadJob) { j.Done = start + done })
			})
			if err != nil {
				break
			}
			if fi, e := os.Stat(dest); e == nil {
				base += fi.Size()
			}
		}
		a.finishJob(j, ctx, err)
	}()
	return j.ID, nil
}

// PullOllama downloads a model with Ollama, starting Ollama if needed.
func (a *App) PullOllama(endpointID, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\n") {
		return "", errors.New("type a model name like qwen3:8b")
	}
	ep, err := a.endpoint(endpointID)
	if err != nil {
		return "", err
	}
	j, ctx := a.newJob("ollama", name)
	go func() {
		err := a.runtimes.Ensure(ctx, ep, func(t string) { a.updateJob(j, func(j *DownloadJob) { j.Message = t }) })
		if err == nil {
			err = a.ollamaPull(ctx, ep, name, j)
		}
		a.finishJob(j, ctx, err)
	}()
	return j.ID, nil
}

func (a *App) ollamaPull(ctx context.Context, ep Endpoint, name string, j *DownloadJob) error {
	b, _ := json.Marshal(map[string]any{"model": name, "stream": true})
	req, err := http.NewRequestWithContext(ctx, "POST", rootURL(ep)+"/api/pull", strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Ollama: %s", resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var ev struct {
			Status    string `json:"status"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return errors.New(ev.Error)
		}
		a.updateJob(j, func(j *DownloadJob) {
			j.Message = ev.Status
			if ev.Total > 0 {
				j.Total, j.Done = ev.Total, ev.Completed
			}
		})
	}
	return sc.Err()
}

var ds4VariantRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,40}$`)

// DownloadDs4 runs ds4's download_model.sh for a variant such as ds4f-q2.
func (a *App) DownloadDs4(variant string) (string, error) {
	variant = strings.TrimSpace(variant)
	if !ds4VariantRe.MatchString(variant) {
		return "", errors.New("type a variant name like ds4f-q2")
	}
	dir := expandHome(a.GetSettings().Server.Ds4Dir)
	script := filepath.Join(dir, "download_model.sh")
	if _, err := os.Stat(script); err != nil {
		return "", fmt.Errorf("download_model.sh isn't in %s", tildePath(dir))
	}
	j, ctx := a.newJob("ds4", variant)
	go func() {
		cmd := exec.CommandContext(ctx, "/bin/sh", script, variant)
		cmd.Dir = dir
		out, err := cmd.StdoutPipe()
		if err == nil {
			cmd.Stderr = cmd.Stdout
			err = cmd.Start()
		}
		if err == nil {
			sc := bufio.NewScanner(out)
			sc.Split(scanLinesOrCR)
			for sc.Scan() {
				if line := strings.TrimSpace(sc.Text()); line != "" {
					a.updateJob(j, func(j *DownloadJob) { j.Message = line })
				}
			}
			err = cmd.Wait()
		}
		a.finishJob(j, ctx, err)
	}()
	return j.ID, nil
}

// scanLinesOrCR splits on \n or \r so progress bars that redraw a line still
// produce updates.
func scanLinesOrCR(data []byte, atEOF bool) (int, []byte, error) {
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
