package main

// "Chat with your folders": project folders are split into chunks, indexed
// for keyword search (BM25), and embedded by a small model that runs in the
// app's web view. Searches combine both rankings.

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	chunkChars      = 1500
	chunkOverlap    = 200
	maxIndexFiles   = 5000
	maxIndexFileLen = 1 << 20
)

var skipIndexDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true, "target": true,
	"__pycache__": true, ".venv": true, "venv": true, ".next": true, ".cache": true, "Pods": true, "DerivedData": true,
}

var skipIndexExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".pdf": true, ".zip": true,
	".gz": true, ".tar": true, ".mp3": true, ".mp4": true, ".mov": true, ".wav": true, ".bin": true, ".gguf": true,
	".onnx": true, ".so": true, ".dylib": true, ".exe": true, ".class": true, ".jar": true, ".woff": true, ".woff2": true,
	".ttf": true, ".otf": true, ".lock": true, ".sqlite": true, ".db": true, ".DS_Store": true, ".pyc": true, ".o": true, ".a": true,
}

type IndexChunk struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Start int    `json:"start"` // first line, 1-based
	End   int    `json:"end"`
	Text  string `json:"text"`
	Vec   string `json:"vec,omitempty"` // base64 little-endian float32
}

type indexFile struct {
	Size   int64    `json:"size"`
	Mod    int64    `json:"mod"`
	Chunks []string `json:"chunks"`
}

type folderIndex struct {
	EmbedModel string                 `json:"embedModel"`
	Files      map[string]*indexFile  `json:"files"`
	Chunks     map[string]*IndexChunk `json:"chunks"`
	UpdatedAt  int64                  `json:"updatedAt"`

	// derived, rebuilt on load
	df     map[string]int
	tokens map[string]map[string]int
	lens   map[string]int
	avgLen float64
	vecs   map[string][]float32
}

type IndexStatus struct {
	Files     int    `json:"files"`
	Chunks    int    `json:"chunks"`
	Embedded  int    `json:"embedded"`
	Skipped   int    `json:"skipped"`
	Truncated bool   `json:"truncated"`
	UpdatedAt int64  `json:"updatedAt"`
	Error     string `json:"error,omitempty"`
}

type ChunkText struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type ChunkVector struct {
	ID     string    `json:"id"`
	Vector []float32 `json:"vector"`
}

// IndexManager keeps one index per project in memory and on disk.
type IndexManager struct {
	store *Store
	mu    sync.Mutex
	cache map[string]*folderIndex
}

func NewIndexManager(store *Store) *IndexManager {
	return &IndexManager{store: store, cache: map[string]*folderIndex{}}
}

func (m *IndexManager) path(pid string) (string, error) {
	if pid == "" || strings.ContainsAny(pid, `/\.`) {
		return "", errors.New("bad project id")
	}
	return filepath.Join(m.store.Dir(), "index", pid+".json"), nil
}

func (m *IndexManager) load(pid string) (*folderIndex, error) {
	if ix := m.cache[pid]; ix != nil {
		return ix, nil
	}
	p, err := m.path(pid)
	if err != nil {
		return nil, err
	}
	ix := &folderIndex{Files: map[string]*indexFile{}, Chunks: map[string]*IndexChunk{}}
	if b, err := m.store.ReadData(p); err == nil {
		if err := json.Unmarshal(b, ix); err != nil {
			ix = &folderIndex{Files: map[string]*indexFile{}, Chunks: map[string]*IndexChunk{}}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if ix.Files == nil {
		ix.Files = map[string]*indexFile{}
	}
	if ix.Chunks == nil {
		ix.Chunks = map[string]*IndexChunk{}
	}
	ix.rebuild()
	m.cache[pid] = ix
	return ix, nil
}

func (m *IndexManager) save(pid string, ix *folderIndex) error {
	p, err := m.path(pid)
	if err != nil {
		return err
	}
	ix.UpdatedAt = time.Now().UnixMilli()
	return m.store.WriteData(p, ix)
}

// Drop forgets a project's index.
func (m *IndexManager) Drop(pid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.cache, pid)
	if p, err := m.path(pid); err == nil {
		_ = os.Remove(p)
	}
}

func (ix *folderIndex) status() IndexStatus {
	st := IndexStatus{Files: len(ix.Files), Chunks: len(ix.Chunks), UpdatedAt: ix.UpdatedAt}
	for _, c := range ix.Chunks {
		if c.Vec != "" {
			st.Embedded++
		}
	}
	return st
}

func (m *IndexManager) Status(pid string) IndexStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := m.load(pid)
	if err != nil {
		return IndexStatus{Error: err.Error()}
	}
	return ix.status()
}

// Scan brings the index up to date with the folders: new and changed files
// are chunked again, deleted ones removed.
func (m *IndexManager) Scan(pid string, folders []string) (IndexStatus, error) {
	type found struct {
		size, mod int64
	}
	seen := map[string]found{}
	skipped, truncated := 0, false
	for _, f := range folders {
		root := expandHome(f)
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			return IndexStatus{}, fmt.Errorf("folder not found: %s", f)
		}
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && (strings.HasPrefix(name, ".") || skipIndexDirs[name]) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(name, ".") || skipIndexExt[strings.ToLower(filepath.Ext(name))] || !d.Type().IsRegular() {
				return nil
			}
			if len(seen) >= maxIndexFiles {
				truncated = true
				return filepath.SkipAll
			}
			fi, err := d.Info()
			if err != nil || fi.Size() > maxIndexFileLen || fi.Size() == 0 {
				skipped++
				return nil
			}
			seen[p] = found{fi.Size(), fi.ModTime().UnixNano()}
			return nil
		})
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := m.load(pid)
	if err != nil {
		return IndexStatus{}, err
	}
	changed := false
	for p, f := range ix.Files {
		if g, ok := seen[p]; !ok || g.size != f.Size || g.mod != f.Mod {
			for _, id := range f.Chunks {
				delete(ix.Chunks, id)
			}
			delete(ix.Files, p)
			changed = true
		}
	}
	for p, f := range seen {
		if ix.Files[p] != nil {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil || !looksText(b) {
			skipped++
			continue
		}
		entry := &indexFile{Size: f.size, Mod: f.mod, Chunks: []string{}}
		for i, c := range chunkText(string(b)) {
			id := fmt.Sprintf("%x-%d", hashString(p), i)
			ix.Chunks[id] = &IndexChunk{ID: id, Path: p, Start: c.start, End: c.end, Text: c.text}
			entry.Chunks = append(entry.Chunks, id)
		}
		ix.Files[p] = entry
		changed = true
	}
	if changed || ix.UpdatedAt == 0 {
		ix.rebuild()
		if err := m.save(pid, ix); err != nil {
			return IndexStatus{}, err
		}
	}
	st := ix.status()
	st.Skipped, st.Truncated = skipped, truncated
	return st, nil
}

// Pending lists chunks that still need an embedding for model.
func (m *IndexManager) Pending(pid, model string, max int) ([]ChunkText, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := m.load(pid)
	if err != nil {
		return nil, err
	}
	if ix.EmbedModel != model {
		for _, c := range ix.Chunks {
			c.Vec = ""
		}
		ix.EmbedModel = model
		ix.vecs = map[string][]float32{}
	}
	ids := make([]string, 0)
	for id, c := range ix.Chunks {
		if c.Vec == "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if max > 0 && len(ids) > max {
		ids = ids[:max]
	}
	out := make([]ChunkText, 0, len(ids))
	for _, id := range ids {
		c := ix.Chunks[id]
		out = append(out, ChunkText{ID: id, Text: filepath.Base(c.Path) + "\n" + c.Text})
	}
	return out, nil
}

// StoreVectors saves embeddings. It writes to disk every call so progress
// survives a quit.
func (m *IndexManager) StoreVectors(pid, model string, vecs []ChunkVector) (IndexStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := m.load(pid)
	if err != nil {
		return IndexStatus{}, err
	}
	if ix.EmbedModel != model {
		return ix.status(), errors.New("embedding model changed; scan again")
	}
	for _, v := range vecs {
		c := ix.Chunks[v.ID]
		if c == nil || len(v.Vector) == 0 {
			continue
		}
		c.Vec = encodeVec(v.Vector)
		ix.vecs[v.ID] = normalize(v.Vector)
	}
	return ix.status(), m.save(pid, ix)
}

// Search returns the best chunks for a query. qvec may be nil (keywords only).
func (m *IndexManager) Search(pid, query string, qvec []float32, k int) ([]Source, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ix, err := m.load(pid)
	if err != nil {
		return nil, err
	}
	if len(ix.Chunks) == 0 {
		return []Source{}, nil
	}
	if k <= 0 {
		k = 6
	}
	fused := map[string]float64{}
	const rrfK = 60.0
	for rank, id := range ix.bm25(query, 50) {
		fused[id] += 1 / (rrfK + float64(rank+1))
	}
	if len(qvec) > 0 && len(ix.vecs) > 0 {
		q := normalize(qvec)
		type sc struct {
			id string
			s  float64
		}
		var all []sc
		for id, v := range ix.vecs {
			if len(v) == len(q) {
				all = append(all, sc{id, dot(q, v)})
			}
		}
		sort.Slice(all, func(i, j int) bool { return all[i].s > all[j].s })
		for rank, s := range all {
			if rank >= 50 {
				break
			}
			fused[s.id] += 1 / (rrfK + float64(rank+1))
		}
	}
	ids := make([]string, 0, len(fused))
	for id := range fused {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if fused[ids[i]] != fused[ids[j]] {
			return fused[ids[i]] > fused[ids[j]]
		}
		return ids[i] < ids[j]
	})
	out := []Source{}
	for _, id := range ids {
		if len(out) >= k {
			break
		}
		c := ix.Chunks[id]
		out = append(out, Source{Path: c.Path, Name: filepath.Base(c.Path), StartLine: c.Start, EndLine: c.End, Text: c.Text, Score: fused[id]})
	}
	return out, nil
}

// ---- BM25 ----

func (ix *folderIndex) rebuild() {
	ix.df = map[string]int{}
	ix.tokens = map[string]map[string]int{}
	ix.lens = map[string]int{}
	ix.vecs = map[string][]float32{}
	total := 0
	for id, c := range ix.Chunks {
		tf := map[string]int{}
		toks := tokenize(filepath.Base(c.Path) + " " + c.Text)
		for _, t := range toks {
			tf[t]++
		}
		for t := range tf {
			ix.df[t]++
		}
		ix.tokens[id] = tf
		ix.lens[id] = len(toks)
		total += len(toks)
		if c.Vec != "" {
			if v := decodeVec(c.Vec); v != nil {
				ix.vecs[id] = normalize(v)
			}
		}
	}
	if len(ix.Chunks) > 0 {
		ix.avgLen = float64(total) / float64(len(ix.Chunks))
	}
}

func (ix *folderIndex) bm25(query string, k int) []string {
	const k1, b = 1.2, 0.75
	n := float64(len(ix.Chunks))
	q := tokenize(query)
	scores := map[string]float64{}
	for _, t := range uniq(q) {
		df := ix.df[t]
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (n-float64(df)+0.5)/(float64(df)+0.5))
		for id, tf := range ix.tokens {
			f := float64(tf[t])
			if f == 0 {
				continue
			}
			l := float64(ix.lens[id])
			scores[id] += idf * f * (k1 + 1) / (f + k1*(1-b+b*l/ix.avgLen))
		}
	}
	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if scores[ids[i]] != scores[ids[j]] {
			return scores[ids[i]] > scores[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > k {
		ids = ids[:k]
	}
	return ids
}

var stopWords = map[string]bool{"the": true, "a": true, "an": true, "and": true, "or": true, "of": true, "to": true, "in": true,
	"is": true, "it": true, "for": true, "on": true, "with": true, "what": true, "how": true, "does": true, "do": true, "this": true,
	"that": true, "are": true, "be": true, "my": true, "me": true, "i": true, "where": true, "which": true, "can": true, "you": true}

// tokenize lowercases, splits on punctuation and camelCase, and drops stop words.
func tokenize(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 1 {
			w := string(cur)
			if !stopWords[w] {
				out = append(out, w)
			}
		}
		cur = cur[:0]
	}
	var prev rune
	for _, r := range s {
		switch {
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, unicode.ToLower(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur = append(cur, unicode.ToLower(r))
		default:
			flush()
		}
		prev = r
	}
	flush()
	return out
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---- chunking ----

type textChunk struct {
	start, end int
	text       string
}

// chunkText splits text on line boundaries into ~chunkChars pieces that
// overlap a little, so a match near an edge keeps its context.
func chunkText(s string) []textChunk {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []textChunk
	start := 0
	for start < len(lines) {
		size, end := 0, start
		for end < len(lines) && (size == 0 || size+len(lines[end])+1 <= chunkChars) {
			size += len(lines[end]) + 1
			end++
		}
		text := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
		if text != "" {
			if len(text) > chunkChars*2 {
				text = text[:chunkChars*2]
			}
			out = append(out, textChunk{start: start + 1, end: end, text: text})
		}
		if end >= len(lines) {
			break
		}
		// step back for overlap
		back, next := 0, end
		for next > start+1 && back < chunkOverlap {
			next--
			back += len(lines[next]) + 1
		}
		start = next
	}
	return out
}

func looksText(b []byte) bool {
	n := len(b)
	if n > 8192 {
		n = 8192
	}
	for _, c := range b[:n] {
		if c == 0 {
			return false
		}
	}
	return true
}

func hashString(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

// ---- vectors ----

func encodeVec(v []float32) string {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func decodeVec(s string) []float32 {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b)%4 != 0 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v
}

func normalize(v []float32) []float32 {
	var s float64
	for _, f := range v {
		s += float64(f) * float64(f)
	}
	if s == 0 {
		return v
	}
	n := float32(1 / math.Sqrt(s))
	out := make([]float32, len(v))
	for i, f := range v {
		out[i] = f * n
	}
	return out
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

// sourcesContext formats search results for the system prompt.
func sourcesContext(srcs []Source) string {
	if len(srcs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Excerpts from the project's folders\nThese were found by searching the user's files for this question. Use them if they help, and name the file when you do. They may be incomplete.\n\n")
	for _, s := range srcs {
		fmt.Fprintf(&b, "<excerpt path=%q lines=\"%d-%d\">\n%s\n</excerpt>\n\n", s.Path, s.StartLine, s.EndLine, s.Text)
	}
	return strings.TrimSpace(b.String())
}
