package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// SecretStore keeps API keys for cloud models (Claude, OpenAI) out of
// settings.json.
type SecretStore interface {
	Get(account string) (string, error)
	Set(account, value string) error
	Delete(account string) error
}

// MacSecrets stores each secret as a generic password in the login Keychain,
// under the app's Keychain service.
type MacSecrets struct{ Service string }

func (k MacSecrets) Get(account string) (string, error) {
	out, err := exec.Command("security", "find-generic-password", "-s", k.Service, "-a", account, "-w").Output()
	if err != nil {
		return "", errors.New("not in the Keychain")
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func (k MacSecrets) Set(account, value string) error {
	if strings.ContainsAny(value, "\n\r\"\\") || strings.ContainsAny(account, "\n\r\" ") {
		return errors.New("the key has characters the Keychain helper can't take")
	}
	// Pass the secret on stdin ("security -i") so it never shows up in the
	// process list.
	cmd := exec.Command("security", "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %s -a %s -w \"%s\"\n", k.Service, account, value))
	_ = cmd.Run()
	if got, err := k.Get(account); err != nil || got != value {
		return errors.New("couldn't save the key to the Keychain")
	}
	return nil
}

func (k MacSecrets) Delete(account string) error {
	_ = exec.Command("security", "delete-generic-password", "-s", k.Service, "-a", account).Run()
	return nil
}

func apiKeyAccount(endpointID string) string { return "apikey:" + endpointID }

// braveKeyID is the Brave Search key's id in the Keychain and key cache.
const braveKeyID = "brave-search"

// fillKeys puts keys saved in the Keychain back into the endpoints.
// Called with s.mu held.
func (s *Store) fillKeys(st *Settings) {
	if s.Secrets == nil {
		return
	}
	if s.keyCache == nil {
		s.keyCache = map[string]string{}
	}
	if st.Search.BraveKeyInKeychain && st.Search.BraveKey == "" {
		if v, ok := s.keyCache[braveKeyID]; ok {
			st.Search.BraveKey = v
		} else if v, err := s.Secrets.Get(apiKeyAccount(braveKeyID)); err == nil {
			st.Search.BraveKey = v
			s.keyCache[braveKeyID] = v
		}
	}
	for i := range st.Endpoints {
		e := &st.Endpoints[i]
		if !e.KeyInKeychain || e.APIKey != "" {
			continue
		}
		if v, ok := s.keyCache[e.ID]; ok {
			e.APIKey = v
			continue
		}
		if v, err := s.Secrets.Get(apiKeyAccount(e.ID)); err == nil {
			e.APIKey = v
			s.keyCache[e.ID] = v
		}
	}
}

// stripKeys moves API keys into the Keychain and returns a copy of the
// settings without them, ready to write to disk. A key the Keychain won't
// take stays in settings.json, which is encrypted by default. Called with
// s.mu held.
func (s *Store) stripKeys(st Settings) Settings {
	if s.Secrets == nil {
		return st
	}
	if s.keyCache == nil {
		s.keyCache = map[string]string{}
	}
	eps := make([]Endpoint, len(st.Endpoints))
	copy(eps, st.Endpoints)
	seen := map[string]bool{}
	for i := range eps {
		e := &eps[i]
		if e.Managed {
			continue
		}
		seen[e.ID] = true
		switch {
		case e.APIKey != "":
			if old, ok := s.keyCache[e.ID]; !ok || old != e.APIKey {
				if err := s.Secrets.Set(apiKeyAccount(e.ID), e.APIKey); err != nil {
					e.KeyInKeychain = false
					continue
				}
				s.keyCache[e.ID] = e.APIKey
			}
			e.APIKey, e.KeyInKeychain = "", true
		case e.KeyInKeychain:
			// Empty key: removed by the user, if we had it. If the Keychain
			// couldn't be read at launch, keep the entry and the flag.
			if _, ok := s.keyCache[e.ID]; ok {
				_ = s.Secrets.Delete(apiKeyAccount(e.ID))
				delete(s.keyCache, e.ID)
				e.KeyInKeychain = false
			}
		}
	}
	seen[braveKeyID] = true
	sc := &st.Search
	switch {
	case sc.BraveKey != "":
		if old, ok := s.keyCache[braveKeyID]; ok && old == sc.BraveKey {
			sc.BraveKey, sc.BraveKeyInKeychain = "", true
		} else if err := s.Secrets.Set(apiKeyAccount(braveKeyID), sc.BraveKey); err == nil {
			s.keyCache[braveKeyID] = sc.BraveKey
			sc.BraveKey, sc.BraveKeyInKeychain = "", true
		} else {
			sc.BraveKeyInKeychain = false
		}
	case sc.BraveKeyInKeychain:
		if _, ok := s.keyCache[braveKeyID]; ok {
			_ = s.Secrets.Delete(apiKeyAccount(braveKeyID))
			delete(s.keyCache, braveKeyID)
			sc.BraveKeyInKeychain = false
		}
	}
	for id := range s.keyCache {
		if !seen[id] {
			_ = s.Secrets.Delete(apiKeyAccount(id))
			delete(s.keyCache, id)
		}
	}
	st.Endpoints = eps
	return st
}
