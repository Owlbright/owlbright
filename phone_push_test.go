package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64u.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8291, Appendix A.
func TestPushEncryptRFC8291(t *testing.T) {
	plain := mustB64(t, "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24")
	as, err := ecdh.P256().NewPrivateKey(mustB64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	ua := mustB64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcx aOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	auth := mustB64(t, "BTBZMqHH6r4Tts7J_aSIgg")
	salt := mustB64(t, "DGv6ra1nlYgDCS1FRnbzlw")
	got, err := pushEncrypt(plain, ua, auth, as, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z 9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml mlMoZIIgDll6e3vCYLocInmYWAmS6Tlz AC8wEqKK6PBru3jl7A8" +
		"8pfeW0KbunFT06SuDKoJH9Ql87S1QUrd irN6GcG7sFz1y1sqLgVi1VhjVkHsUoEs bI_0LpXMuGvnzQ"
	// The header (86 octets) is base64url on its own in the RFC, so compare the parts.
	head, ct := mustB64(t, want[:strings.Index(want, "8pfe")]), mustB64(t, want[strings.Index(want, "8pfe"):])
	if b64u.EncodeToString(got[:86]) != b64u.EncodeToString(head) || b64u.EncodeToString(got[86:]) != b64u.EncodeToString(ct) {
		t.Fatalf("got %s", b64u.EncodeToString(got))
	}
}

func TestVapidAuth(t *testing.T) {
	key, _ := ecdh.P256().NewPrivateKey(mustB64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	h, err := vapidAuth("https://web.push.apple.com/QGuQyavXutnMH", key, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimPrefix(strings.Split(h, ", k=")[0], "vapid t=")
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || strings.Split(h, ", k=")[1] != b64u.EncodeToString(key.PublicKey().Bytes()) {
		t.Fatalf("bad header %q", h)
	}
	var claims map[string]any
	_ = json.Unmarshal(mustB64(t, parts[1]), &claims)
	if claims["aud"] != "https://web.push.apple.com" || claims["sub"] != "https://owlbright.io" {
		t.Fatalf("claims %v", claims)
	}
	sig := mustB64(t, parts[2])
	pub := key.PublicKey().Bytes()
	x, y := new(big.Int).SetBytes(pub[1:33]), new(big.Int).SetBytes(pub[33:])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature doesn't verify")
	}
}

func TestPushEndpointOK(t *testing.T) {
	for _, u := range []string{"https://web.push.apple.com/abc", "https://fcm.googleapis.com/fcm/send/x", "https://updates.push.services.mozilla.com/wpush/v2/x", "https://wns2-par02p.notify.windows.com/w/?token=x"} {
		if !pushEndpointOK(u) {
			t.Errorf("should allow %s", u)
		}
	}
	for _, u := range []string{"http://web.push.apple.com/abc", "https://evil.com/web.push.apple.com", "https://web.push.apple.com.evil.com/x", "https://127.0.0.1/x", "https://fcm.googleapis.com:8443/x", "https://a@fcm.googleapis.com/x", "https://notify.windows.com.evil/x"} {
		if pushEndpointOK(u) {
			t.Errorf("should refuse %s", u)
		}
	}
}

// selfSigned makes a certificate for name, standing in for Tailscale's.
func selfSigned(t *testing.T, name string) (*tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// pushDecrypt is the phone's side of RFC 8291, to check what Owlbright sends.
func pushDecrypt(t *testing.T, body []byte, ua *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	salt, idlen := body[:16], int(body[20])
	asPubRaw := body[21 : 21+idlen]
	asPub, err := ecdh.P256().NewPublicKey(asPubRaw)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := ua.ECDH(asPub)
	info := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), asPubRaw...)
	ikm, _ := hkdf.Key(sha256.New, shared, auth, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	if err != nil {
		t.Fatal(err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatal("no padding delimiter")
	}
	return plain[:len(plain)-1]
}

func TestPhoneHTTPSPushAndVoice(t *testing.T) {
	a := newTestApp(t, Endpoint{ID: "a", Name: "A", BaseURL: "http://127.0.0.1:1/v1", Kind: "openai"})
	const name = "my-mac.tail1234.ts.net"
	cert, pool := selfSigned(t, name)
	oldA, oldN, oldC, oldP, oldH := tailscaleAddrs, tailscaleName, tailscaleCert, pushClient, phoneTranscribeHook
	tailscaleAddrs = func() []string { return []string{"127.0.0.1"} }
	tailscaleName = func() string { return name }
	certCalls := 0
	tailscaleCert = func(n string) (*tls.Certificate, error) {
		certCalls++
		if n != name {
			t.Errorf("cert for %q", n)
		}
		return cert, nil
	}
	defer func() {
		tailscaleAddrs, tailscaleName, tailscaleCert, pushClient, phoneTranscribeHook = oldA, oldN, oldC, oldP, oldH
	}()

	cfg := PhoneConfig{Enabled: true, Port: 18689, HTTPS: true}
	a.updateSettings(func(st *Settings) { st.Phone = cfg })
	a.applyPhone(cfg)
	defer a.applyPhone(PhoneConfig{})
	a.applyPhone(cfg) // unchanged settings don't restart or fetch again
	ps := a.PhoneStatus()
	if !ps.Running || !ps.HTTPS || ps.URL != "https://"+name+":18689" || ps.NameURL != "" || ps.HTTPSErr != "" || certCalls != 1 {
		t.Fatalf("%+v calls %d", ps, certCalls)
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: name},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18689")
		},
	}}
	origin := "https://" + name + ":18689"
	do := func(method, path string, body []byte, cookie string) (*http.Response, string) {
		req, _ := http.NewRequest(method, origin+path, bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		if method == "POST" {
			req.Header.Set("X-Owlbright", "1")
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "owlbright_device", Value: cookie})
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	// The page, service worker, manifest and icon are served without pairing.
	r, body := do("GET", "/", nil, "")
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Content-Security-Policy"), "worker-src 'self'") || !strings.Contains(body, "manifest.webmanifest") {
		t.Fatalf("page %d %q", r.StatusCode, r.Header.Get("Content-Security-Policy"))
	}
	for path, typ := range map[string]string{"/sw.js": "text/javascript", "/manifest.webmanifest": "application/manifest+json", "/icon-180.png": "image/png"} {
		if r, b := do("GET", path, nil, ""); r.StatusCode != 200 || r.Header.Get("Content-Type") != typ || len(b) < 100 {
			t.Errorf("%s: %d %s %d", path, r.StatusCode, r.Header.Get("Content-Type"), len(b))
		}
	}
	// A plain-HTTP origin is refused once the page is HTTPS.
	req, _ := http.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("Origin", "http://"+name+":18689")
	if r, err := client.Do(req); err != nil || r.StatusCode != 403 {
		t.Fatalf("http origin: %v %v", r, err)
	}
	code := a.StartPairing().PairCode
	r, _ = do("POST", "/api/pair", []byte(`{"code":"`+code+`","name":"Phone"}`), "")
	var tok string
	for _, c := range r.Cookies() {
		if c.Name == "owlbright_device" {
			tok = c.Value
			if !c.Secure {
				t.Error("cookie isn't Secure over HTTPS")
			}
		}
	}
	if r.StatusCode != 200 || tok == "" {
		t.Fatalf("pair %d", r.StatusCode)
	}

	// Voice: only WAV, transcribed on the Mac.
	phoneTranscribeHook = func(p string) (string, error) { return "open notes", nil }
	if r, _ := do("POST", "/api/transcribe", []byte("not audio at all, definitely not a wav file header"), tok); r.StatusCode != 400 {
		t.Errorf("bad audio %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/transcribe", fakeWAV(), ""); r.StatusCode != 401 {
		t.Errorf("unpaired transcribe %d", r.StatusCode)
	}
	if r, b := do("POST", "/api/transcribe", fakeWAV(), tok); r.StatusCode != 200 || !strings.Contains(b, "open notes") {
		t.Errorf("transcribe %d %s", r.StatusCode, b)
	}

	// Push: key, a refused endpoint, then a real-looking subscription.
	if r, b := do("GET", "/api/push/key", nil, tok); r.StatusCode != 200 || !strings.Contains(b, `"key"`) {
		t.Fatalf("key %d %s", r.StatusCode, b)
	}
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	sub := func(endpoint string) string {
		return `{"action":"subscribe","endpoint":"` + endpoint + `","keys":{"p256dh":"` + b64u.EncodeToString(ua.PublicKey().Bytes()) + `","auth":"` + b64u.EncodeToString(auth) + `"}}`
	}
	if r, _ := do("POST", "/api/push", []byte(sub("https://evil.example/x")), tok); r.StatusCode != 400 {
		t.Errorf("evil endpoint %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/push", []byte(sub("https://web.push.apple.com/QGuQ")), tok); r.StatusCode != 200 {
		t.Fatalf("subscribe %d", r.StatusCode)
	}
	if d := a.GetSettings().Phone.Devices; len(d) != 1 || d[0].Push == nil || d[0].Push.Endpoint != "https://web.push.apple.com/QGuQ" {
		t.Fatalf("devices %+v", d)
	}
	got := make(chan *http.Request, 4)
	bodies := make(chan []byte, 4)
	var status atomic.Int32
	status.Store(201)
	pushClient = &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		got <- r
		bodies <- b
		return &http.Response{StatusCode: int(status.Load()), Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})}
	a.phoneNotify("Pilot needs your OK", "Tap to see the step and answer.", "pilot-ask")
	select {
	case r := <-got:
		if r.URL.String() != "https://web.push.apple.com/QGuQ" || r.Header.Get("Content-Encoding") != "aes128gcm" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			t.Fatalf("push request %s %v", r.URL, r.Header)
		}
		var msg map[string]string
		if err := json.Unmarshal(pushDecrypt(t, <-bodies, ua, auth), &msg); err != nil || msg["title"] != "Pilot needs your OK" || msg["tag"] != "pilot-ask" {
			t.Fatalf("decrypted %v %v", msg, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no push sent")
	}
	// A subscription the push service says is gone is dropped.
	status.Store(410)
	a.phoneNotify("x", "y", "z")
	<-got
	<-bodies
	deadline := time.Now().Add(3 * time.Second)
	for a.GetSettings().Phone.Devices[0].Push != nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if a.GetSettings().Phone.Devices[0].Push != nil {
		t.Fatal("gone subscription kept")
	}

	// A failed certificate falls back to plain HTTP and says why.
	tailscaleCert = func(string) (*tls.Certificate, error) {
		return nil, errors.New("your tailnet does not support getting TLS certs")
	}
	a.applyPhone(PhoneConfig{Enabled: true, Port: 18689})
	a.applyPhone(cfg)
	ps = a.PhoneStatus()
	if !ps.Running || ps.HTTPS || !strings.HasPrefix(ps.URL, "http://") || !strings.Contains(ps.HTTPSErr, "HTTPS Certificates") {
		t.Fatalf("fallback %+v", ps)
	}
}

func fakeWAV() []byte {
	b := make([]byte, 2044)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	return b
}

func TestPilotNotifiesOnlyAwayTasks(t *testing.T) {
	if !pilotNotifies("phone") || !pilotNotifies("schedule") || pilotNotifies("") {
		t.Fatal("wrong sources")
	}
}

// TestPhoneTextComplete checks that every text the phone page shows, and
// every message the Mac sends it, is translated in all five languages.
func TestPhoneTextComplete(t *testing.T) {
	keys := map[string]bool{}
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`L\('((?:[^'\\]|\\.)*)'`), regexp.MustCompile(`L\("((?:[^"\\]|\\.)*)"`), phoneHolderRe} {
		for _, m := range re.FindAllStringSubmatch(mobileHTML, -1) {
			if m[1] != "LANG" && m[1] != "DICT" {
				keys[m[1]] = true
			}
		}
	}
	// What the Mac can answer with, and the notifications.
	for _, k := range []string{"That code is wrong or has expired. Get a new one on your Mac: Settings → Phone → Pair a phone.", "Pilot from the phone is off. Turn it on in Owlbright → Settings → Phone.",
		"Notifications are off on this phone.", "That push service isn't supported.", "The recording is too long.", "The recording was empty.", "Pairing failed", "Pilot is unavailable",
		"Notifications weren't allowed.", "Couldn't understand that", "Pilot needs your OK", "Tap to see the step and answer.", "Pilot has a question", "Tap to answer.",
		"Pilot couldn't finish", "Tap to see what happened.", "Pilot finished", "Tap to see the result.", "Notifications work.",
		"Coding agent needs your OK", "Tap to see what it wants to do.", "Coding agent has a question", "Coding agent ran into a problem", "Coding agent finished",
		"Coding agents are unavailable", "say what the agent should do", "add that folder to your projects on the Mac first (Settings → Coding)", "that session is gone", "that question was already answered", "this session has ended. Start a new one"} {
		keys[k] = true
	}
	if len(keys) < 50 {
		t.Fatalf("only found %d texts", len(keys))
	}
	for _, lang := range []string{"fr", "es", "pt", "it", "de"} {
		for k := range keys {
			if phoneText[lang][k] == "" {
				t.Errorf("%s: missing %q", lang, k)
			}
		}
	}
	// The messages the handlers send really are those keys.
	src, _ := os.ReadFile("phone.go")
	push, _ := os.ReadFile("phone_push.go")
	for _, m := range regexp.MustCompile(`"error": "([A-Z][^"]+)"`).FindAllStringSubmatch(string(src)+string(push), -1) {
		if phoneText["fr"][m[1]] == "" {
			t.Errorf("untranslated message from the Mac: %q", m[1])
		}
	}
}

func TestMobilePageLanguage(t *testing.T) {
	fr := mobilePage("fr")
	if !strings.Contains(fr, `<html lang="fr">`) || !strings.Contains(fr, `placeholder="Message"`) || !strings.Contains(fr, `aria-label="Nouvelle discussion"`) || !strings.Contains(fr, `"Jumeler ce téléphone"`) || strings.Contains(fr, "{{") {
		t.Fatal("French page not filled in")
	}
	en := mobilePage("zz")
	if !strings.Contains(en, `<html lang="en">`) || !strings.Contains(en, "var T={};") || strings.Contains(en, "{{") {
		t.Fatal("English page not filled in")
	}
}
