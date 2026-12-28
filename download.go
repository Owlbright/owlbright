package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// downloadFile fetches url into dest, resuming a partial .part file. progress
// is called about twice a second.
func downloadFile(ctx context.Context, url, dest string, progress func(done, total int64)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Owlbright")
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		have = 0
		flags |= os.O_TRUNC
	case http.StatusRequestedRangeNotSatisfiable:
		return os.Rename(part, dest) // already complete
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("download failed: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	total := int64(-1)
	if resp.ContentLength >= 0 {
		total = have + resp.ContentLength
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	done := have
	last := time.Time{}
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			done += int64(n)
			if progress != nil && time.Since(last) > 500*time.Millisecond {
				progress(done, total)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if total > 0 && done != total {
		return fmt.Errorf("download incomplete (%d of %d bytes)", done, total)
	}
	if progress != nil {
		progress(done, done)
	}
	return os.Rename(part, dest)
}

// ---- built-in embedding model ----

// The small model used to index folders. It runs in the web view with
// transformers.js; the app downloads the files once and serves them locally.
const embedModelID = "Xenova/all-MiniLM-L6-v2"

var embedFiles = []string{"config.json", "tokenizer.json", "tokenizer_config.json", "onnx/model_quantized.onnx"}

// hfBase is where models are downloaded from. Tests point it elsewhere.
var hfBase = "https://huggingface.co"

type EmbedderStatus struct {
	Ready       bool   `json:"ready"`
	Model       string `json:"model"`
	Downloading bool   `json:"downloading"`
	Done        int64  `json:"done"`
	Total       int64  `json:"total"`
	Error       string `json:"error,omitempty"`
}

type embedder struct {
	mu sync.Mutex
	st EmbedderStatus
}

func (a *App) modelsDir() string { return filepath.Join(a.store.Dir(), "models") }

func (a *App) embedReady() bool {
	for _, f := range embedFiles {
		if _, err := os.Stat(filepath.Join(a.modelsDir(), embedModelID, f)); err != nil {
			return false
		}
	}
	return true
}

func (a *App) EmbedderStatus() EmbedderStatus {
	a.emb.mu.Lock()
	defer a.emb.mu.Unlock()
	st := a.emb.st
	st.Model = embedModelID
	st.Ready = !st.Downloading && a.embedReady()
	return st
}

// DownloadEmbedder fetches the embedding model in the background and reports
// progress with "embedder:progress" events.
func (a *App) DownloadEmbedder() error {
	a.emb.mu.Lock()
	if a.emb.st.Downloading {
		a.emb.mu.Unlock()
		return nil
	}
	a.emb.st = EmbedderStatus{Downloading: true, Model: embedModelID}
	a.emb.mu.Unlock()
	go func() {
		err := a.fetchEmbedder()
		a.emb.mu.Lock()
		a.emb.st.Downloading = false
		if err != nil {
			a.emb.st.Error = err.Error()
		}
		a.emb.mu.Unlock()
		a.emit("embedder:progress", a.EmbedderStatus())
	}()
	return nil
}

func (a *App) fetchEmbedder() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	var base int64
	for _, f := range embedFiles {
		dest := filepath.Join(a.modelsDir(), embedModelID, f)
		if fi, err := os.Stat(dest); err == nil {
			base += fi.Size()
			continue
		}
		url := fmt.Sprintf("%s/%s/resolve/main/%s", hfBase, embedModelID, f)
		start := base
		err := downloadFile(ctx, url, dest, func(done, total int64) {
			a.emb.mu.Lock()
			a.emb.st.Done = start + done
			if total > 0 {
				a.emb.st.Total = start + total
			}
			st := a.emb.st
			a.emb.mu.Unlock()
			a.emit("embedder:progress", st)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if fi, err := os.Stat(dest); err == nil {
			base += fi.Size()
		}
	}
	return nil
}

// modelFiles serves downloaded model files to the web view under
// /local-models/. Wails sends it every request its bundled assets don't have.
type modelFiles struct{ a *App }

func (m modelFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const prefix = "/local-models/"
	if m.a.store != nil && strings.HasPrefix(r.URL.Path, "/media/") {
		name := filepath.Base(r.URL.Path)
		p := filepath.Join(m.a.mediaDir(), name)
		if name == "." || name == "/" || strings.HasPrefix(name, ".") {
			http.NotFound(w, r)
			return
		}
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, p)
		return
	}
	if m.a.store == nil || !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rel := filepath.Clean(strings.TrimPrefix(r.URL.Path, prefix))
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(m.a.modelsDir(), rel)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, p)
}

var errCancelled = errors.New("cancelled")
