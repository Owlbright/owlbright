package main

// Import chats from ChatGPT and Claude data exports. Both arrive as a zip:
// ChatGPT's holds conversations.json or conversations-000.json, -001... with
// a "mapping" tree per chat; Claude's holds conversations.json (or .jsonl)
// with a "chat_messages" list per chat.

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxImportFile = 512 << 20 // 512 MB per JSON file inside the export

// ParseChatExport reads a .zip, .json or .jsonl export and returns the chats.
func ParseChatExport(path string) ([]Conversation, string, error) {
	var blobs [][]byte
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip":
		zr, err := zip.OpenReader(path)
		if err != nil {
			return nil, "", fmt.Errorf("couldn't open the zip: %w", err)
		}
		defer zr.Close()
		var names []string
		files := map[string]*zip.File{}
		for _, f := range zr.File {
			base := strings.ToLower(filepath.Base(f.Name))
			if strings.HasPrefix(base, "conversations") && (strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".jsonl")) {
				names = append(names, f.Name)
				files[f.Name] = f
			}
		}
		sort.Strings(names)
		if len(names) == 0 {
			return nil, "", errors.New("no conversations.json found in that zip. Use the export zip from ChatGPT or Claude")
		}
		for _, n := range names {
			rc, err := files[n].Open()
			if err != nil {
				return nil, "", err
			}
			b, err := io.ReadAll(io.LimitReader(rc, maxImportFile))
			rc.Close()
			if err != nil {
				return nil, "", err
			}
			blobs = append(blobs, b)
		}
	default:
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, "", err
		}
		blobs = append(blobs, b)
	}

	var raws []json.RawMessage
	for _, b := range blobs {
		list, err := splitConversations(b)
		if err != nil {
			return nil, "", err
		}
		raws = append(raws, list...)
	}
	var out []Conversation
	source := ""
	for _, r := range raws {
		var probe map[string]json.RawMessage
		if json.Unmarshal(r, &probe) != nil {
			continue
		}
		var c *Conversation
		switch {
		case probe["mapping"] != nil:
			c = parseChatGPT(r)
			source = "ChatGPT"
		case probe["chat_messages"] != nil:
			c = parseClaude(r)
			source = "Claude"
		}
		if c != nil && len(c.Messages) > 0 {
			out = append(out, *c)
		}
	}
	if len(out) == 0 {
		return nil, "", errors.New("didn't find any ChatGPT or Claude conversations in that file")
	}
	return out, source, nil
}

// splitConversations accepts a JSON array, a single object, or JSON lines.
func splitConversations(b []byte) ([]json.RawMessage, error) {
	t := bytes.TrimSpace(b)
	if len(t) == 0 {
		return nil, nil
	}
	if t[0] == '[' {
		var list []json.RawMessage
		if err := json.Unmarshal(t, &list); err != nil {
			return nil, fmt.Errorf("not valid JSON: %w", err)
		}
		return list, nil
	}
	var list []json.RawMessage
	sc := bufio.NewScanner(bytes.NewReader(t))
	sc.Buffer(make([]byte, 1<<20), maxImportFile)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) > 0 {
			list = append(list, append(json.RawMessage{}, line...))
		}
	}
	if len(list) == 1 || sc.Err() != nil {
		var single json.RawMessage
		if json.Unmarshal(t, &single) == nil {
			return []json.RawMessage{single}, nil
		}
	}
	return list, sc.Err()
}

var unsafeID = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func importID(prefix, src string) string {
	id := unsafeID.ReplaceAllString(src, "")
	if id == "" {
		id = newID()
	}
	if len(id) > 64 {
		id = id[:64]
	}
	return prefix + "-" + id
}

// linkChain sets ParentID/LeafID for a linear list and merges back-to-back
// messages from the same role.
func linkChain(c *Conversation) {
	var merged []Message
	for _, m := range c.Messages {
		if strings.TrimSpace(m.Content) == "" && len(m.Attachments) == 0 {
			continue
		}
		if n := len(merged); n > 0 && merged[n-1].Role == m.Role {
			merged[n-1].Content += "\n\n" + m.Content
			merged[n-1].Attachments = append(merged[n-1].Attachments, m.Attachments...)
			continue
		}
		merged = append(merged, m)
	}
	for i := range merged {
		merged[i].ID = fmt.Sprintf("%s-m%d", c.ID, i)
		if i > 0 {
			merged[i].ParentID = merged[i-1].ID
		}
	}
	c.Messages = merged
	if len(merged) > 0 {
		c.LeafID = merged[len(merged)-1].ID
	}
}

func parseChatGPT(raw json.RawMessage) *Conversation {
	var src struct {
		ID             string  `json:"id"`
		ConversationID string  `json:"conversation_id"`
		Title          string  `json:"title"`
		CreateTime     float64 `json:"create_time"`
		UpdateTime     float64 `json:"update_time"`
		CurrentNode    string  `json:"current_node"`
		Model          string  `json:"default_model_slug"`
		Mapping        map[string]struct {
			Parent  string `json:"parent"`
			Message *struct {
				Author struct {
					Role string `json:"role"`
				} `json:"author"`
				CreateTime float64 `json:"create_time"`
				Content    struct {
					ContentType string            `json:"content_type"`
					Parts       []json.RawMessage `json:"parts"`
					Text        string            `json:"text"`
				} `json:"content"`
				Metadata struct {
					Hidden bool `json:"is_visually_hidden_from_conversation"`
				} `json:"metadata"`
			} `json:"message"`
		} `json:"mapping"`
	}
	if json.Unmarshal(raw, &src) != nil {
		return nil
	}
	id := src.ConversationID
	if id == "" {
		id = src.ID
	}
	c := &Conversation{ID: importID("chatgpt", id), Title: src.Title, Model: src.Model, CreatedAt: int64(src.CreateTime * 1000), UpdatedAt: int64(src.UpdateTime * 1000)}
	if c.Title == "" {
		c.Title = "Imported from ChatGPT"
	}
	// Walk the visible branch from the active leaf back to the root.
	var chain []string
	seen := map[string]bool{}
	for node := src.CurrentNode; node != "" && !seen[node]; node = src.Mapping[node].Parent {
		seen[node] = true
		chain = append(chain, node)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		n := src.Mapping[chain[i]]
		m := n.Message
		if m == nil || m.Metadata.Hidden {
			continue
		}
		role := m.Author.Role
		if role != "user" && role != "assistant" {
			continue
		}
		var text []string
		switch m.Content.ContentType {
		case "text", "multimodal_text", "":
			for _, p := range m.Content.Parts {
				var s string
				if json.Unmarshal(p, &s) == nil {
					text = append(text, s)
				} else if role == "user" {
					text = append(text, "[image]")
				}
			}
		case "code":
			if m.Content.Text != "" {
				text = append(text, "```\n"+m.Content.Text+"\n```")
			}
		default:
			continue // thoughts, tool output, browsing results...
		}
		body := strings.TrimSpace(strings.Join(text, "\n"))
		if body == "" {
			continue
		}
		c.Messages = append(c.Messages, Message{Role: role, Content: body, CreatedAt: int64(m.CreateTime * 1000), Model: map[bool]string{true: src.Model}[role == "assistant"]})
	}
	linkChain(c)
	return c
}

func parseISO(s string) int64 {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func parseClaude(raw json.RawMessage) *Conversation {
	var src struct {
		UUID         string `json:"uuid"`
		Name         string `json:"name"`
		CreatedAt    string `json:"created_at"`
		UpdatedAt    string `json:"updated_at"`
		ChatMessages []struct {
			Sender    string `json:"sender"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Attachments []struct {
				FileName         string `json:"file_name"`
				ExtractedContent string `json:"extracted_content"`
			} `json:"attachments"`
		} `json:"chat_messages"`
	}
	if json.Unmarshal(raw, &src) != nil {
		return nil
	}
	c := &Conversation{ID: importID("claude", src.UUID), Title: src.Name, CreatedAt: parseISO(src.CreatedAt), UpdatedAt: parseISO(src.UpdatedAt)}
	if c.Title == "" {
		c.Title = "Imported from Claude"
	}
	for _, m := range src.ChatMessages {
		role := "assistant"
		if m.Sender == "human" {
			role = "user"
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			var parts []string
			for _, p := range m.Content {
				if p.Type == "text" && p.Text != "" {
					parts = append(parts, p.Text)
				}
			}
			text = strings.TrimSpace(strings.Join(parts, "\n\n"))
		}
		msg := Message{Role: role, Content: text, CreatedAt: parseISO(m.CreatedAt)}
		for _, a := range m.Attachments {
			if a.ExtractedContent != "" {
				msg.Attachments = append(msg.Attachments, Attachment{Name: a.FileName, Content: a.ExtractedContent, Size: len(a.ExtractedContent)})
			}
		}
		c.Messages = append(c.Messages, msg)
	}
	linkChain(c)
	if c.UpdatedAt == 0 && len(c.Messages) > 0 {
		c.UpdatedAt = c.Messages[len(c.Messages)-1].CreatedAt
	}
	return c
}
