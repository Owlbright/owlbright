package main

// Notifications on paired phones (Web Push). The phone page subscribes
// through its service worker; Owlbright encrypts each message for that phone
// (RFC 8291) and signs the request with its own key (VAPID, RFC 8292), so the
// push service (Apple, Google, Mozilla) only passes on bytes it can't read.
// Messages stay generic ("Pilot needs your answer") so nothing private shows
// on a locked phone. Only tasks started from the phone or a schedule notify.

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
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// PushSub is a phone's Web Push subscription.
type PushSub struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"` // the phone's public key, base64url
	Auth     string `json:"auth"`   // the phone's auth secret, base64url
}

const pushKeyAccount = "phone-push-key"

var b64u = base64.RawURLEncoding

// pushKeys holds Owlbright's VAPID key, made once and kept in the Keychain.
var pushKeys struct {
	mu  sync.Mutex
	key *ecdh.PrivateKey
}

func (a *App) pushKey() (*ecdh.PrivateKey, error) {
	pushKeys.mu.Lock()
	defer pushKeys.mu.Unlock()
	if pushKeys.key != nil {
		return pushKeys.key, nil
	}
	var sec SecretStore
	if a.store != nil {
		sec = a.store.Secrets
	}
	if sec != nil {
		if s, err := sec.Get(pushKeyAccount); err == nil {
			if raw, err := b64u.DecodeString(s); err == nil {
				if k, err := ecdh.P256().NewPrivateKey(raw); err == nil {
					pushKeys.key = k
					return k, nil
				}
			}
		}
	}
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if sec != nil {
		if err := sec.Set(pushKeyAccount, b64u.EncodeToString(k.Bytes())); err != nil {
			return nil, err
		}
	}
	pushKeys.key = k
	return k, nil
}

// pushHosts are the push services a subscription may point at. A paired
// phone can't make the Mac send requests anywhere else.
var pushHosts = []string{"web.push.apple.com", "fcm.googleapis.com", "updates.push.services.mozilla.com", ".notify.windows.com", ".push.apple.com"}

func pushEndpointOK(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, ok := range pushHosts {
		if strings.HasPrefix(ok, ".") && strings.HasSuffix(h, ok) || h == ok {
			return true
		}
	}
	return false
}

// pushEncrypt encrypts one message for a phone (RFC 8291, aes128gcm).
// salt is 16 random bytes; tests pass fixed keys and salt.
func pushEncrypt(plain, uaPublic, authSecret []byte, as *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("bad phone key: %w", err)
	}
	if len(authSecret) != 16 || len(salt) != 16 {
		return nil, errors.New("bad auth secret or salt")
	}
	shared, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	keyInfo := append(append([]byte("WebPush: info\x00"), uaPublic...), asPub...)
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	const rs = 4096
	if len(plain)+1+16 > rs {
		return nil, errors.New("message too long")
	}
	// Header: salt, record size, key length, sender's public key.
	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(rs))
	out.WriteByte(byte(len(asPub)))
	out.Write(asPub)
	out.Write(gcm.Seal(nil, nonce, append(append([]byte{}, plain...), 0x02), nil))
	return out.Bytes(), nil
}

// vapidAuth is the Authorization header for one push service (RFC 8292).
func vapidAuth(endpoint string, key *ecdh.PrivateKey, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), key.Bytes())
	if err != nil {
		return "", err
	}
	head := b64u.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": "https://owlbright.io"})
	signing := head + "." + b64u.EncodeToString(claims)
	h := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, priv, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + b64u.EncodeToString(sig) + ", k=" + b64u.EncodeToString(key.PublicKey().Bytes()), nil
}

// pushClient sends to push services; tests replace it.
var pushClient = &http.Client{Timeout: 15 * time.Second}

// errPushGone means the phone dropped the subscription.
var errPushGone = errors.New("subscription gone")

func (a *App) pushSend(ctx context.Context, sub PushSub, msg map[string]string) error {
	if !pushEndpointOK(sub.Endpoint) {
		return errors.New("push service not allowed")
	}
	key, err := a.pushKey()
	if err != nil {
		return err
	}
	ua, err1 := b64u.DecodeString(strings.TrimRight(sub.P256dh, "="))
	auth, err2 := b64u.DecodeString(strings.TrimRight(sub.Auth, "="))
	if err1 != nil || err2 != nil {
		return errors.New("bad subscription keys")
	}
	plain, _ := json.Marshal(msg)
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	body, err := pushEncrypt(plain, ua, auth, key, salt)
	if err != nil {
		return err
	}
	authz, err := vapidAuth(sub.Endpoint, key, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", "3600")
	req.Header.Set("Urgency", "high")
	req.Header.Set("Authorization", authz)
	resp, err := pushClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode == 404 || resp.StatusCode == 410:
		return errPushGone
	case resp.StatusCode >= 300:
		return fmt.Errorf("push service answered %s", resp.Status)
	}
	return nil
}

// phoneNotify sends a notification to every phone that turned them on.
// It returns at once; sending happens in the background.
func (a *App) phoneNotify(title, body, tag string) {
	st := a.GetSettings()
	if !st.Phone.Enabled {
		return
	}
	lang := a.replyLanguage()
	title, body = phoneT(lang, title), phoneT(lang, body)
	for _, d := range st.Phone.Devices {
		if d.Push == nil {
			continue
		}
		go func(id string, sub PushSub) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := a.pushSend(ctx, sub, map[string]string{"title": title, "body": body, "tag": tag})
			if errors.Is(err, errPushGone) {
				a.setDevicePush(id, nil)
			}
		}(d.ID, *d.Push)
	}
}

func (a *App) setDevicePush(id string, sub *PushSub) {
	_, _ = a.updateSettings(func(st *Settings) {
		for i := range st.Phone.Devices {
			if st.Phone.Devices[i].ID == id {
				st.Phone.Devices[i].Push = sub
			}
		}
	})
}

// pilotNotifies reports whether a Pilot task from this source should reach
// the phone: tasks given from the phone or run by a schedule, when nobody is
// likely to be at the Mac.
func pilotNotifies(source string) bool { return source == "phone" || source == "schedule" }

// ---- HTTP ----

func (a *App) phonePushKey(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	key, err := a.pushKey()
	if err != nil {
		phoneJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	phoneJSON(w, 200, map[string]string{"key": b64u.EncodeToString(key.PublicKey().Bytes())})
}

func (a *App) phonePushSubscribe(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	if r.Method != http.MethodPost {
		phoneJSON(w, 405, map[string]string{"error": "use POST"})
		return
	}
	var in struct {
		Action   string `json:"action"` // subscribe | unsubscribe | test
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil {
		phoneJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	switch in.Action {
	case "unsubscribe":
		a.setDevicePush(dev.ID, nil)
	case "test":
		if dev.Push == nil {
			phoneJSON(w, 400, map[string]string{"error": "Notifications are off on this phone."})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := a.pushSend(ctx, *dev.Push, map[string]string{"title": "Owlbright", "body": phoneT(a.replyLanguage(), "Notifications work."), "tag": "test"}); err != nil {
			phoneJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
	default:
		sub := PushSub{Endpoint: in.Endpoint, P256dh: in.Keys.P256dh, Auth: in.Keys.Auth}
		if !pushEndpointOK(sub.Endpoint) {
			phoneJSON(w, 400, map[string]string{"error": "That push service isn't supported."})
			return
		}
		ua, err1 := b64u.DecodeString(strings.TrimRight(sub.P256dh, "="))
		auth, err2 := b64u.DecodeString(strings.TrimRight(sub.Auth, "="))
		if err1 != nil || err2 != nil || len(auth) != 16 {
			phoneJSON(w, 400, map[string]string{"error": "bad subscription keys"})
			return
		}
		if _, err := ecdh.P256().NewPublicKey(ua); err != nil {
			phoneJSON(w, 400, map[string]string{"error": "bad subscription keys"})
			return
		}
		a.setDevicePush(dev.ID, &sub)
	}
	phoneJSON(w, 200, map[string]bool{"ok": true})
}
