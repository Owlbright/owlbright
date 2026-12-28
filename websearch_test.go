package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeBrave(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	old := braveSearchURL
	braveSearchURL = srv.URL
	t.Cleanup(func() { braveSearchURL = old; srv.Close() })
}

func TestBraveSearchResultsAndRequest(t *testing.T) {
	var got *http.Request
	fakeBrave(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"web":{"results":[
			{"title":"Owlbright &amp; <strong>friends</strong>","url":"https://example.com/a","description":"A <strong>local</strong> AI app.","age":"2 days ago","extra_snippets":["More text.","Second.","Third."]},
			{"title":"Second","url":"https://example.com/b","description":"Another."}]}}`))
	})
	out, err := braveSearch(context.Background(), "key-123", `{"query":"owlbright app","count":50,"freshness":"week"}`)
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if got.Header.Get("X-Subscription-Token") != "key-123" || q.Get("q") != "owlbright app" || q.Get("count") != "10" || q.Get("freshness") != "pw" || q.Get("text_decorations") != "false" {
		t.Fatalf("request: %v %v", got.Header, q)
	}
	for _, want := range []string{`1. Owlbright & friends`, "https://example.com/a", "2 days ago", "A local AI app.", "… More text.", "2. Second"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Third.") {
		t.Fatal("at most two extra snippets")
	}
}

func TestBraveSearchErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   string
	}{
		"bad key": {422, `{"error":{"code":"SUBSCRIPTION_TOKEN_INVALID","detail":"The provided API key is invalid."}}`, "refused the API key"},
		"quota":   {429, `{"error":{"code":"QUOTA_LIMITED"}}`, "used up its searches"},
		"rate":    {429, `{"error":{"code":"RATE_LIMITED"}}`, "too many searches at once"},
		"other":   {500, `{"error":{"code":"INTERNAL","detail":"boom"}}`, "error 500: boom"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fakeBrave(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				w.Write([]byte(c.body))
			})
			_, err := braveSearch(context.Background(), "k", `{"query":"x"}`)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
	if _, err := braveSearch(context.Background(), "", `{"query":"x"}`); err == nil || !strings.Contains(err.Error(), "Settings > Tools") {
		t.Fatalf("no key: %v", err)
	}
	if _, err := braveSearch(context.Background(), "k", `{"query":"  "}`); err == nil {
		t.Fatal("empty query must fail")
	}
}

func TestBraveKeyLivesInTheKeychain(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	sec := &memSecrets{m: map[string]string{}}
	st.Secrets = sec
	set := DefaultSettings()
	set.Search.BraveKey = "brave-secret"
	saved, err := st.SaveSettings(set)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Search.BraveKey != "brave-secret" || !saved.Search.BraveKeyInKeychain || sec.m[apiKeyAccount(braveKeyID)] != "brave-secret" {
		t.Fatalf("saved %+v, keychain %v", saved.Search, sec.m)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Contains(string(raw), "brave-secret") {
		t.Fatal("key written to settings.json")
	}
	// A fresh start reads it back from the Keychain.
	st2, _ := NewStore(dir, nil)
	st2.Secrets = sec
	loaded, err := st2.LoadSettings()
	if err != nil || loaded.Search.BraveKey != "brave-secret" {
		t.Fatalf("loaded %+v %v", loaded.Search, err)
	}
	// Saving an endpoint key change keeps the Brave key; clearing it deletes it.
	loaded.Search.BraveKey = ""
	if _, err := st2.SaveSettings(loaded); err != nil {
		t.Fatal(err)
	}
	if _, ok := sec.m[apiKeyAccount(braveKeyID)]; ok {
		t.Fatal("cleared key still in the Keychain")
	}
}

func TestBuiltinsFollowTheEdition(t *testing.T) {
	list := addMissingBuiltins([]MCPServer{{ID: builtinSearchID, Name: "Web search"}})
	has := false
	for _, s := range list {
		if s.ID == builtinSearchID {
			has = true
		}
	}
	if has != ddgEdition {
		t.Fatalf("DuckDuckGo server present = %v, edition says %v", has, ddgEdition)
	}
}
