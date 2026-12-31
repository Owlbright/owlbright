package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// optionalFields are request fields a server can do without. Local servers
// differ in what they accept (reasoning_effort, response_format, logprobs,
// seed...); one that rejects such a field with a 400 or 422 naming it gets
// the request again without it, instead of the whole call failing.
var optionalFields = []string{"reasoning_effort", "response_format", "logprobs", "top_logprobs", "seed", "parallel_tool_calls", "chat_template_kwargs", "stream_options", "top_k", "min_p", "repeat_penalty"}

// rejectedField names the optional field a 400/422 answer complains about.
func rejectedField(msg string, body map[string]any) string {
	lower := strings.ToLower(msg)
	for _, f := range optionalFields {
		if _, ok := body[f]; ok && (strings.Contains(lower, f) || strings.Contains(lower, strings.ReplaceAll(f, "_", " "))) {
			return f
		}
	}
	return ""
}

// postChat sends body to the endpoint's /chat/completions, dropping optional
// fields the server rejects (at most three times). The caller closes the
// response body.
func postChat(ctx context.Context, client *http.Client, ep Endpoint, body map[string]any, stream bool) (*http.Response, error) {
	for tries := 0; ; tries++ {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(ep.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if ep.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+ep.APIKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if (resp.StatusCode != 400 && resp.StatusCode != 422) || tries >= 3 {
			return resp, nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if f := rejectedField(string(b), body); f != "" {
			delete(body, f)
			continue
		}
		resp.Body = io.NopCloser(bytes.NewReader(b))
		return resp, nil
	}
}
