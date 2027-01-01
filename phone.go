package main

// Phone access: a small web app served only on this Mac's Tailscale address.
// Phones pair once with a 6-digit code shown on the Mac and get their own
// token (kept in a cookie). Chats started on the phone are saved in the app.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type PhoneStatus struct {
	Running  bool           `json:"running"`
	URL      string         `json:"url"`
	NameURL  string         `json:"nameUrl,omitempty"` // MagicDNS address
	Error    string         `json:"error,omitempty"`
	Devices  []PairedDevice `json:"devices"`
	PairCode string         `json:"pairCode,omitempty"`
	PairEnds int64          `json:"pairEnds,omitempty"`
	HTTPS    bool           `json:"https,omitempty"`      // served with a Tailscale certificate
	HTTPSErr string         `json:"httpsError,omitempty"` // why HTTPS is off although asked for
}

//go:embed phoneweb/sw.js phoneweb/manifest.webmanifest phoneweb/icon-180.png phoneweb/icon-512.png
var phoneWeb embed.FS

type phoneServer struct {
	mu       sync.Mutex
	srv      *http.Server
	ln       net.Listener
	ip       string
	dnsName  string
	port     int
	err      string
	code     string
	codeEnds time.Time
	tries    int
	lastSeen map[string]time.Time
	// HTTPS with a Tailscale certificate.
	wantTLS  bool
	tls      bool
	cert     *tls.Certificate
	httpsErr string
	stop     chan struct{}
}

// tailscaleAddrs finds this Mac's Tailscale IPv4 address (100.64.0.0/10).
// Tests replace it.
var tailscaleAddrs = func() []string {
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	var out []string
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip4 := n.IP.To4(); ip4 != nil && cgnat.Contains(ip4) {
					out = append(out, ip4.String())
				}
			}
		}
	}
	return out
}

func tailscaleBin() string {
	bin := firstExisting("/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale")
	if p, err := exec.LookPath("tailscale"); err == nil {
		bin = p
	}
	return bin
}

// tailscaleCert gets this Mac's certificate for its MagicDNS name from
// Tailscale, into memory only (no key file on disk). It needs HTTPS
// certificates turned on for the tailnet. Tests replace it.
var tailscaleCert = func(name string) (*tls.Certificate, error) {
	bin := tailscaleBin()
	if bin == "" {
		return nil, errors.New("the Tailscale command wasn't found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var out, errb strings.Builder
	cmd := exec.CommandContext(ctx, bin, "cert", "--cert-file", "-", "--key-file", "-", name)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s", lastLine(errb.String(), err))
	}
	// The output holds the key and the certificate chain; each parser
	// skips the other's blocks.
	c, err := tls.X509KeyPair([]byte(out.String()), []byte(out.String()))
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// httpsHelp explains a failed certificate request.
func httpsHelp(err error) string {
	return "HTTPS isn't available, so the phone page uses plain HTTP inside Tailscale (notifications and the microphone need HTTPS). In the Tailscale admin console, open DNS, turn on MagicDNS and HTTPS Certificates, then turn HTTPS off and on here. Tailscale said: " + err.Error()
}

// tailscaleName asks the Tailscale CLI for this Mac's MagicDNS name.
var tailscaleName = func() string {
	bin := tailscaleBin()
	if bin == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "status", "--json").Output()
	if err != nil {
		return ""
	}
	var st struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if json.Unmarshal(out, &st) != nil {
		return ""
	}
	return strings.TrimSuffix(st.Self.DNSName, ".")
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// applyPhone starts or stops the phone server to match settings.
func (a *App) applyPhone(cfg PhoneConfig) {
	p := &a.phone
	p.mu.Lock()
	if p.srv != nil && cfg.Enabled && cfg.Port == p.port && cfg.HTTPS == p.wantTLS {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	// Look up the name and certificate before taking the lock: both call
	// Tailscale, and getting a certificate can take a while.
	var name string
	var cert *tls.Certificate
	var certErr error
	if cfg.Enabled {
		name = tailscaleName()
		if cfg.HTTPS {
			if name == "" {
				certErr = errors.New("this Mac has no MagicDNS name")
			} else {
				cert, certErr = tailscaleCert(name)
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.srv.Shutdown(ctx)
		cancel()
		// Shutdown misses a listener Serve hasn't picked up yet, which then
		// keeps the port busy for a moment; close it here too.
		_ = p.ln.Close()
		p.srv, p.ln = nil, nil
	}
	if p.stop != nil {
		close(p.stop)
		p.stop = nil
	}
	p.err, p.httpsErr, p.tls, p.cert, p.wantTLS = "", "", false, nil, cfg.HTTPS
	if !cfg.Enabled {
		return
	}
	addrs := tailscaleAddrs()
	if len(addrs) == 0 {
		p.err = "Tailscale isn't connected on this Mac. Open Tailscale, sign in, then turn this on again."
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(addrs[0], fmt.Sprint(cfg.Port)))
	if err != nil {
		p.err = "Can't listen on the Tailscale address: " + err.Error()
		return
	}
	p.ip, p.port = addrs[0], cfg.Port
	p.dnsName = name
	if p.lastSeen == nil {
		p.lastSeen = map[string]time.Time{}
	}
	if cfg.HTTPS {
		if certErr != nil {
			p.httpsErr = httpsHelp(certErr)
		} else {
			p.tls, p.cert = true, cert
			ln = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				p.mu.Lock()
				defer p.mu.Unlock()
				return p.cert, nil
			}})
			p.stop = make(chan struct{})
			go a.renewPhoneCert(name, p.stop)
		}
	}
	p.srv, p.ln = &http.Server{Handler: a.phoneHandler(), ReadHeaderTimeout: 10 * time.Second}, ln
	go func(s *http.Server) { _ = s.Serve(ln) }(p.srv)
}

// renewPhoneCert asks Tailscale for the certificate again twice a day;
// Tailscale hands back the same one until it's due for renewal.
func (a *App) renewPhoneCert(name string, stop chan struct{}) {
	t := time.NewTicker(12 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			c, err := tailscaleCert(name)
			if err != nil {
				continue // keep the current one; it's valid for weeks
			}
			a.phone.mu.Lock()
			if a.phone.stop == stop {
				a.phone.cert = c
			}
			a.phone.mu.Unlock()
		}
	}
}

func (a *App) PhoneStatus() PhoneStatus {
	st := a.GetSettings()
	p := &a.phone
	p.mu.Lock()
	defer p.mu.Unlock()
	ps := PhoneStatus{Running: p.srv != nil, Error: p.err, Devices: st.Phone.Devices, HTTPS: p.tls, HTTPSErr: p.httpsErr}
	if p.srv != nil {
		if p.tls {
			// The certificate only covers the name.
			ps.URL = fmt.Sprintf("https://%s:%d", p.dnsName, p.port)
		} else {
			ps.URL = fmt.Sprintf("http://%s:%d", p.ip, p.port)
			if p.dnsName != "" {
				ps.NameURL = fmt.Sprintf("http://%s:%d", p.dnsName, p.port)
			}
		}
	}
	if p.code != "" && time.Now().Before(p.codeEnds) {
		ps.PairCode, ps.PairEnds = p.code, p.codeEnds.UnixMilli()
	}
	return ps
}

// StartPairing shows a new 6-digit code, valid for 5 minutes.
func (a *App) StartPairing() PhoneStatus {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	a.phone.mu.Lock()
	a.phone.code = fmt.Sprintf("%06d", n.Int64())
	a.phone.codeEnds = time.Now().Add(5 * time.Minute)
	a.phone.tries = 0
	a.phone.mu.Unlock()
	return a.PhoneStatus()
}

// RemoveDevice signs a phone out.
func (a *App) RemoveDevice(id string) (Settings, error) {
	return a.updateSettings(func(st *Settings) {
		out := []PairedDevice{}
		for _, d := range st.Phone.Devices {
			if d.ID != id {
				out = append(out, d)
			}
		}
		st.Phone.Devices = out
	})
}

// ---- HTTP ----

func (a *App) phoneHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; worker-src 'self'; manifest-src 'self'")
		w.Header().Set("Permissions-Policy", "microphone=(self)")
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = io.WriteString(w, mobilePage(a.replyLanguage()))
	})
	for path, typ := range map[string]string{"/sw.js": "text/javascript", "/manifest.webmanifest": "application/manifest+json", "/icon-180.png": "image/png", "/icon-512.png": "image/png"} {
		data, _ := phoneWeb.ReadFile("phoneweb" + path)
		typ := typ
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", typ)
			_, _ = w.Write(data)
		})
	}
	mux.HandleFunc("/api/push/key", a.phoneAuth(a.phonePushKey))
	mux.HandleFunc("/api/push", a.phoneAuth(a.phonePushSubscribe))
	mux.HandleFunc("/api/transcribe", a.phoneAuth(a.phoneTranscribe))
	mux.HandleFunc("/api/pair", a.phonePair)
	mux.HandleFunc("/api/state", a.phoneAuth(a.phoneState))
	mux.HandleFunc("/api/chats", a.phoneAuth(a.phoneChats))
	mux.HandleFunc("/api/chat", a.phoneAuth(a.phoneChat))
	mux.HandleFunc("/api/send", a.phoneAuth(a.phoneSend))
	mux.HandleFunc("/api/pilot", a.phoneAuth(a.phonePilot))
	mux.HandleFunc("/api/coding", a.phoneAuth(a.phoneCoding))
	mux.HandleFunc("/api/signout", a.phoneAuth(a.phoneSignOut))
	return a.phoneGuard(mux)
}

// phoneGuard only answers requests addressed to the Tailscale name or IP,
// and needs a custom header on POSTs so other sites can't send them.
func (a *App) phoneGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.phone.mu.Lock()
		ip, name, port, scheme := a.phone.ip, a.phone.dnsName, a.phone.port, "http"
		if a.phone.tls {
			scheme = "https"
		}
		a.phone.mu.Unlock()
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}
		if host != ip && (name == "" || !strings.EqualFold(host, name)) {
			http.Error(w, "wrong address", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != fmt.Sprintf("%s://%s:%d", scheme, ip, port) && (name == "" || !strings.EqualFold(o, fmt.Sprintf("%s://%s:%d", scheme, name, port))) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Owlbright") != "1" {
			http.Error(w, "missing header", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func phoneJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) phonePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		phoneJSON(w, 405, map[string]string{"error": "use POST"})
		return
	}
	var in struct{ Code, Name string }
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil {
		phoneJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	p := &a.phone
	p.mu.Lock()
	ok := p.code != "" && time.Now().Before(p.codeEnds) && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Code)), []byte(p.code)) == 1
	if !ok {
		p.tries++
		if p.tries >= 5 {
			p.code = "" // too many wrong tries: show a new code on the Mac
		}
		p.mu.Unlock()
		phoneJSON(w, 403, map[string]string{"error": "That code is wrong or has expired. Get a new one on your Mac: Settings → Phone → Pair a phone."})
		return
	}
	p.code = ""
	p.mu.Unlock()
	tok := make([]byte, 32)
	_, _ = rand.Read(tok)
	token := hex.EncodeToString(tok)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Phone"
	}
	dev := PairedDevice{ID: "dev-" + newID(), Name: truncate(name, 40), TokenHash: hashToken(token), CreatedAt: time.Now().UnixMilli(), LastSeen: time.Now().UnixMilli()}
	if _, err := a.updateSettings(func(st *Settings) { st.Phone.Devices = append(st.Phone.Devices, dev) }); err != nil {
		phoneJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "owlbright_device", Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
	phoneJSON(w, 200, map[string]any{"ok": true, "name": dev.Name})
}

type phoneCtxKey struct{}

func (a *App) phoneAuth(next func(http.ResponseWriter, *http.Request, PairedDevice)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("owlbright_device")
		if err != nil || c.Value == "" {
			phoneJSON(w, 401, map[string]string{"error": "not paired"})
			return
		}
		h := hashToken(c.Value)
		var dev *PairedDevice
		for _, d := range a.GetSettings().Phone.Devices {
			if subtle.ConstantTimeCompare([]byte(d.TokenHash), []byte(h)) == 1 {
				d := d
				dev = &d
			}
		}
		if dev == nil {
			phoneJSON(w, 401, map[string]string{"error": "not paired"})
			return
		}
		a.touchDevice(dev.ID)
		next(w, r, *dev)
	}
}

// touchDevice records when a phone was last used, at most every 10 minutes.
func (a *App) touchDevice(id string) {
	a.phone.mu.Lock()
	if a.phone.lastSeen == nil {
		a.phone.lastSeen = map[string]time.Time{}
	}
	if time.Since(a.phone.lastSeen[id]) < 10*time.Minute {
		a.phone.mu.Unlock()
		return
	}
	a.phone.lastSeen[id] = time.Now()
	a.phone.mu.Unlock()
	_, _ = a.updateSettings(func(st *Settings) {
		for i := range st.Phone.Devices {
			if st.Phone.Devices[i].ID == id {
				st.Phone.Devices[i].LastSeen = time.Now().UnixMilli()
			}
		}
	})
}

func (a *App) phoneSignOut(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	_, _ = a.RemoveDevice(dev.ID)
	http.SetCookie(w, &http.Cookie{Name: "owlbright_device", Value: "", Path: "/", MaxAge: -1})
	phoneJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) phoneState(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	st := a.GetSettings()
	type ep struct {
		ID, Name, Model string
	}
	eps := []ep{}
	for _, e := range st.Endpoints {
		eps = append(eps, ep{e.ID, e.Name, e.Model})
	}
	phoneJSON(w, 200, map[string]any{"device": dev.Name, "endpoints": eps, "activeEndpoint": st.ActiveEndpoint, "activeModel": st.ActiveModel,
		"pilot": st.Phone.AllowPilot && st.Pilot.Enabled, "coding": st.Phone.AllowCoding})
}

func (a *App) phoneChats(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	list, err := a.store.ListConversations(r.URL.Query().Get("q"), "")
	if err != nil {
		phoneJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if len(list) > 80 {
		list = list[:80]
	}
	phoneJSON(w, 200, list)
}

type phoneMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Model   string `json:"model,omitempty"`
	Error   string `json:"error,omitempty"`
}

// branch returns the messages on the conversation's current branch.
func branch(c *Conversation) []Message {
	byID := map[string]Message{}
	for _, m := range c.Messages {
		byID[m.ID] = m
	}
	leaf := c.LeafID
	if _, ok := byID[leaf]; !ok && len(c.Messages) > 0 {
		leaf = c.Messages[len(c.Messages)-1].ID
	}
	var out []Message
	for id := leaf; id != ""; {
		m, ok := byID[id]
		if !ok {
			break
		}
		out = append([]Message{m}, out...)
		id = m.ParentID
		if len(out) > len(c.Messages) {
			break // broken links; avoid looping
		}
	}
	// chats saved before branching existed have no parent links
	if len(out) <= 1 && len(c.Messages) > 1 && c.Messages[1].ParentID == "" {
		return c.Messages
	}
	return out
}

func (a *App) phoneChat(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	c, err := a.store.GetConversation(r.URL.Query().Get("id"))
	if err != nil {
		phoneJSON(w, 404, map[string]string{"error": "chat not found"})
		return
	}
	msgs := []phoneMsg{}
	for _, m := range branch(c) {
		msgs = append(msgs, phoneMsg{Role: m.Role, Content: answerText(m), Model: m.Model, Error: m.Error})
	}
	phoneJSON(w, 200, map[string]any{"id": c.ID, "title": c.Title, "messages": msgs})
}

func answerText(m Message) string {
	if m.Content != "" || len(m.Segments) == 0 {
		return m.Content
	}
	var parts []string
	for _, s := range m.Segments {
		if t := strings.TrimSpace(s.Content); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

// phoneSend streams an answer as server-sent events and saves the chat.
func (a *App) phoneSend(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	if r.Method != http.MethodPost {
		phoneJSON(w, 405, map[string]string{"error": "use POST"})
		return
	}
	var in struct {
		ChatID     string `json:"chatId"`
		Text       string `json:"text"`
		EndpointID string `json:"endpointId"`
		Model      string `json:"model"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in) != nil || strings.TrimSpace(in.Text) == "" {
		phoneJSON(w, 400, map[string]string{"error": "type a message"})
		return
	}
	st := a.GetSettings()
	now := time.Now().UnixMilli()
	var conv *Conversation
	if in.ChatID != "" {
		c, err := a.store.GetConversation(in.ChatID)
		if err != nil {
			phoneJSON(w, 404, map[string]string{"error": "chat not found"})
			return
		}
		conv = c
	} else {
		conv = &Conversation{ID: newID(), Title: truncate(strings.Join(strings.Fields(in.Text), " "), 60), CreatedAt: now, Messages: []Message{}}
	}
	epID := in.EndpointID
	if epID == "" {
		epID = conv.EndpointID
	}
	if epID == "" {
		epID = st.ActiveEndpoint
	}
	ep, err := a.endpoint(epID)
	if err != nil {
		phoneJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	model := in.Model
	if model == "" && epID == st.ActiveEndpoint {
		model = st.ActiveModel
	}
	if model == "" {
		model = ep.Model
	}
	history := branch(conv)
	user := Message{ID: newID(), Role: "user", Content: strings.TrimSpace(in.Text), CreatedAt: now}
	if len(history) > 0 {
		user.ParentID = history[len(history)-1].ID
	}
	reply := Message{ID: newID(), Role: "assistant", ParentID: user.ID, Model: model, CreatedAt: now}
	conv.Messages = append(conv.Messages, user)
	conv.EndpointID, conv.Model = ep.ID, model

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	fl, _ := w.(http.Flusher)
	var wmu sync.Mutex
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		fmt.Fprintf(w, "data: %s\n\n", b)
		if fl != nil {
			fl.Flush()
		}
		wmu.Unlock()
	}
	send(map[string]any{"type": "chat", "id": conv.ID, "title": conv.Title})

	ctx := r.Context()
	release, err := a.prepareEndpoint(ctx, ep, func(s string) { send(map[string]any{"type": "status", "text": s}) })
	if err == nil {
		p := a.resolveParams(ep, model, conv.Params)
		opt := chatOptions{Model: model, System: st.SystemPrompt, Temperature: p.Temperature, MaxTokens: p.MaxTokens, Thinking: p.Thinking, Kind: ep.Kind, ContextTokens: ep.ContextTokens}
		if conv.ProjectID != "" {
			if pr, err := a.store.GetProject(conv.ProjectID); err == nil {
				opt.System = strings.TrimSpace(opt.System + "\n\n" + projectContext(pr))
			}
		}
		col := &collector{onText: func(t string) { send(map[string]any{"type": "delta", "text": t}) }}
		send(map[string]any{"type": "status", "text": ""})
		done := NewChatService(col.emit).run(ctx, ep, opt, buildMessages(withLanguage(withToday(opt.System, time.Now()), a.replyLanguage()), append(history, user)), "phone")
		release()
		reply.Content, reply.Stats, reply.Error = col.text(), done.Stats, done.Error
		if done.Model != "" {
			reply.Model = done.Model
		}
		if ctx.Err() != nil && reply.Error == "" {
			reply.Error = ""
		}
	} else {
		reply.Error = err.Error()
	}
	reply.Segments = []Segment{{Content: reply.Content}}
	conv.Messages = append(conv.Messages, reply)
	conv.LeafID = reply.ID
	conv.UpdatedAt = time.Now().UnixMilli()
	saveErr := a.store.SaveConversation(*conv)
	a.emit("conversations:changed", conv.ID)
	ev := map[string]any{"type": "done"}
	if reply.Error != "" {
		ev["error"] = reply.Error
	} else if saveErr != nil {
		ev["error"] = "answered, but couldn't save the chat: " + saveErr.Error()
	}
	send(ev)
	if len(history) == 0 && reply.Error == "" && st.AutoTitle {
		go a.autoTitle(conv.ID)
	}
}

// updateSettings changes settings under the lock, saves them and tells the UI.
func (a *App) updateSettings(fn func(st *Settings)) (Settings, error) {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	st := a.GetSettings()
	st.Phone.Devices = append([]PairedDevice{}, st.Phone.Devices...)
	st.Schedules = append([]Schedule{}, st.Schedules...)
	fn(&st)
	saved, err := a.store.SaveSettings(st)
	if err != nil {
		return Settings{}, err
	}
	a.mu.Lock()
	a.settings = saved
	a.mu.Unlock()
	a.emit("settings:changed", saved)
	return saved, nil
}

var errNotPaired = errors.New("not paired")

// phonePilot gives Pilot a task from the phone, answers its question or
// approval, or stops it. Only when the user allowed Pilot from the phone.
func (a *App) phonePilot(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	st := a.GetSettings()
	if !st.Phone.AllowPilot || !st.Pilot.Enabled {
		phoneJSON(w, 403, map[string]string{"error": "Pilot from the phone is off. Turn it on in Owlbright → Settings → Phone."})
		return
	}
	if r.Method == http.MethodPost {
		var in struct {
			Action string `json:"action"` // run | answer | stop
			Text   string `json:"text"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in) != nil {
			phoneJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		switch in.Action {
		case "run":
			if strings.TrimSpace(in.Text) == "" {
				phoneJSON(w, 400, map[string]string{"error": "say what Pilot should do"})
				return
			}
			if err := a.startPilotFrom(strings.TrimSpace(in.Text), "phone", false, false); err != nil {
				phoneJSON(w, 409, map[string]string{"error": err.Error()})
				return
			}
		case "answer":
			a.PilotAnswer(strings.TrimSpace(in.Text))
		case "stop":
			a.PilotStop()
		default:
			phoneJSON(w, 400, map[string]string{"error": "unknown action"})
			return
		}
	}
	ps := a.pilotState()
	tail := ps.Log
	if len(tail) > 30 {
		tail = tail[len(tail)-30:]
	}
	phoneJSON(w, 200, map[string]any{"running": ps.Running, "task": ps.Task, "waiting": ps.Waiting, "prompt": ps.Prompt, "app": ps.AskApp, "log": tail})
}

// phoneTranscribe turns a recording from the phone (16 kHz mono WAV, made by
// the page) into text with the Mac's whisper. The audio never leaves the Mac.
func (a *App) phoneTranscribe(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	if r.Method != http.MethodPost {
		phoneJSON(w, 405, map[string]string{"error": "use POST"})
		return
	}
	// 10 MB is about 5 minutes of 16 kHz speech.
	data, err := io.ReadAll(io.LimitReader(r.Body, 10<<20+1))
	if err != nil || len(data) > 10<<20 {
		phoneJSON(w, 413, map[string]string{"error": "The recording is too long."})
		return
	}
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		phoneJSON(w, 400, map[string]string{"error": "The recording was empty."})
		return
	}
	f, err := os.CreateTemp("", "owlbright-phone-*.wav")
	if err != nil {
		phoneJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	f.Close()
	if err != nil {
		phoneJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	text, err := a.phoneTranscribeFile(f.Name())
	if err != nil {
		phoneJSON(w, 422, map[string]string{"error": err.Error()})
		return
	}
	phoneJSON(w, 200, map[string]string{"text": text})
}

// phoneTranscribeFile is transcribeFile; tests replace it.
var phoneTranscribeHook func(string) (string, error)

func (a *App) phoneTranscribeFile(path string) (string, error) {
	if phoneTranscribeHook != nil {
		return phoneTranscribeHook(path)
	}
	return a.transcribeFile(path)
}

// phoneCoding lists coding agent sessions, shows one, starts one in a
// project folder chosen on the Mac, sends a follow-up, answers a question or
// stops. Only when the user allowed coding agents from the phone.
func (a *App) phoneCoding(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	st := a.GetSettings()
	if !st.Phone.AllowCoding {
		phoneJSON(w, 403, map[string]string{"error": "Coding agents from the phone are off. Turn them on in Owlbright → Settings → Coding."})
		return
	}
	if r.Method == http.MethodPost {
		var in struct {
			Action   string `json:"action"` // start | send | answer | stop | end
			ID       string `json:"id"`
			Agent    string `json:"agent"`
			Folder   string `json:"folder"`
			Text     string `json:"text"`
			AskID    string `json:"askId"`
			Decision string `json:"decision"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in) != nil {
			phoneJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		var err error
		switch in.Action {
		case "start":
			var s CodingSession
			s, err = a.startCodingFrom(in.Agent, in.Folder, in.Text, "phone")
			in.ID = s.ID
		case "send":
			err = a.CodingSend(in.ID, in.Text)
		case "answer":
			err = a.CodingAnswer(in.ID, in.AskID, in.Decision, strings.TrimSpace(in.Text))
		case "stop":
			err = a.CodingStop(in.ID)
		case "end":
			err = a.CodingEnd(in.ID)
		default:
			phoneJSON(w, 400, map[string]string{"error": "unknown action"})
			return
		}
		if err != nil {
			phoneJSON(w, 409, map[string]string{"error": err.Error(), "id": in.ID})
			return
		}
		if in.ID != "" {
			if s, err := a.CodingSession(in.ID); err == nil {
				phoneJSON(w, 200, s)
				return
			}
		}
	}
	if id := r.URL.Query().Get("id"); id != "" {
		s, err := a.CodingSession(id)
		if err != nil {
			phoneJSON(w, 404, map[string]string{"error": err.Error()})
			return
		}
		phoneJSON(w, 200, s)
		return
	}
	folders := []string{}
	for _, f := range st.Coding.Folders {
		folders = append(folders, f)
	}
	phoneJSON(w, 200, map[string]any{"agents": a.CodingAgents(), "folders": folders, "sessions": a.CodingSessions()})
}
