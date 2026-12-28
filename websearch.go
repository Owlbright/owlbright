package main

// Built-in web search through the Brave Search API, with the user's own key
// (Settings > Tools). Brave's terms allow using results in an app like this,
// including with AI, but not storing them beyond what the app needs to work,
// redistributing them or using them to train or evaluate models.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const toolWebSearch = "web_search"

// braveSearchURL is a variable so tests can point it at a fake server.
var braveSearchURL = "https://api.search.brave.com/res/v1/web/search"

func webSearchToolDef() ToolDef {
	params, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{"type": "string", "description": "What to search for, as you would type it into a search engine."},
			"count": map[string]any{"type": "integer", "description": "How many results, 1 to 10 (default 5)."},
			"freshness": map[string]any{"type": "string", "enum": []string{"day", "week", "month", "year"},
				"description": "Only results from the last day, week, month or year. Leave out for any time."},
		},
		"required": []string{"query"},
	})
	return ToolDef{
		Name: toolWebSearch,
		Description: "Search the web (Brave Search). Returns titles, links and short excerpts. " +
			"Use it for current events, facts you're unsure of, or to find a page; then fetch a page for its full text if needed.",
		Parameters: params,
	}
}

var braveFreshness = map[string]string{"day": "pd", "week": "pw", "month": "pm", "year": "py"}

type braveResult struct {
	Title         string   `json:"title"`
	URL           string   `json:"url"`
	Description   string   `json:"description"`
	Age           string   `json:"age"`
	ExtraSnippets []string `json:"extra_snippets"`
}

// braveSearch runs a search and returns the results as text for the model.
func braveSearch(ctx context.Context, key, args string) (string, error) {
	if strings.TrimSpace(key) == "" {
		return "", errors.New("web search needs a Brave Search API key (Settings > Tools)")
	}
	var a struct {
		Query     string `json:"query"`
		Count     int    `json:"count"`
		Freshness string `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return "", fmt.Errorf("couldn't read the search arguments: %w", err)
	}
	a.Query = strings.TrimSpace(a.Query)
	if a.Query == "" {
		return "", errors.New("the search query is empty")
	}
	if r := []rune(a.Query); len(r) > 400 {
		a.Query = string(r[:400])
	}
	if a.Count <= 0 {
		a.Count = 5
	}
	a.Count = min(a.Count, 10)

	q := url.Values{}
	q.Set("q", a.Query)
	q.Set("count", fmt.Sprint(a.Count))
	q.Set("text_decorations", "false")
	q.Set("result_filter", "web")
	if f, ok := braveFreshness[a.Freshness]; ok {
		q.Set("freshness", f)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, braveSearchURL+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("Brave Search didn't answer in time")
		}
		return "", fmt.Errorf("couldn't reach Brave Search: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", braveError(resp.StatusCode, body)
	}
	var out struct {
		Web struct {
			Results []braveResult `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("couldn't read Brave Search's answer: %w", err)
	}
	return formatBrave(a.Query, out.Web.Results, a.Count), nil
}

func braveError(status int, body []byte) error {
	var e struct {
		Error struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	switch {
	case e.Error.Code == "SUBSCRIPTION_TOKEN_INVALID" || status == 401 || status == 403:
		return errors.New("Brave Search refused the API key. Check it in Settings > Tools")
	case e.Error.Code == "SUBSCRIPTION_NOT_FOUND":
		return errors.New("this Brave Search API key has no plan. Choose one in the Brave Search API dashboard")
	case e.Error.Code == "RATE_LIMITED":
		return errors.New("Brave Search says too many searches at once. Wait a moment and try again")
	case e.Error.Code == "QUOTA_LIMITED" || e.Error.Code == "USAGE_LIMIT_EXCEEDED" || e.Error.Code == "CREDIT_EXHAUSTED":
		return errors.New("the Brave Search API key has used up its searches for now (plan limit or credit)")
	case status == 429:
		return errors.New("Brave Search says too many searches. Wait a moment and try again")
	}
	msg := e.Error.Detail
	if msg == "" {
		msg = http.StatusText(status)
	}
	return fmt.Errorf("Brave Search error %d: %s", status, clipText(msg, 200))
}

var tagRe = regexp.MustCompile(`<[^>]+>`)

func plainText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(s, ""))), " ")
}

func formatBrave(query string, results []braveResult, n int) string {
	if len(results) == 0 {
		return fmt.Sprintf("No web results for %q. Try other words.", query)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Web results for %q (Brave Search):\n", query)
	for i, r := range results {
		if i >= n {
			break
		}
		fmt.Fprintf(&b, "\n%d. %s\n   %s\n", i+1, clipText(plainText(r.Title), 150), r.URL)
		if r.Age != "" {
			fmt.Fprintf(&b, "   %s\n", plainText(r.Age))
		}
		if d := plainText(r.Description); d != "" {
			fmt.Fprintf(&b, "   %s\n", clipText(d, 400))
		}
		for j, x := range r.ExtraSnippets {
			if j >= 2 {
				break
			}
			if x = plainText(x); x != "" {
				fmt.Fprintf(&b, "   … %s\n", clipText(x, 300))
			}
		}
	}
	return b.String()
}

// TestBraveKey runs one small search to check a key, for the Settings screen.
func (a *App) TestBraveKey(key string) (string, error) {
	if strings.TrimSpace(key) == "" {
		key = a.GetSettings().Search.BraveKey
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := braveSearch(ctx, strings.TrimSpace(key), `{"query":"Brave Search","count":1}`); err != nil {
		return "", err
	}
	return "The key works.", nil
}

// Edition tells the Settings screen which optional parts this build has.
type Edition struct {
	Video      bool `json:"video"`
	DuckDuckGo bool `json:"duckDuckGo"`
}

func (a *App) Edition() Edition { return Edition{Video: videoEdition, DuckDuckGo: ddgEdition} }
