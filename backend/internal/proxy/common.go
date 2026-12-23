package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// timeoutFromConfig converts the user-facing timeout config (seconds; -1 =
// no timeout) into a net/http timeout value.
func timeoutFromConfig(seconds int) time.Duration {
	if seconds == -1 {
		return 0 // no timeout
	}
	if seconds <= 0 {
		return 60 * time.Second
	}
	return time.Duration(seconds) * time.Second
}

// Reuse upstream connections across requests and avoid compressed SSE payloads.
var streamingTransport = &http.Transport{
	DisableCompression:  true,
	MaxIdleConns:        100,
	MaxIdleConnsPerHost: 20,
	TLSHandshakeTimeout: 10 * time.Second,
	IdleConnTimeout:     90 * time.Second,
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

// intPtrOrNil returns nil for zero values so the DB stores NULL rather than 0.
func intPtrOrNil(i int) *int {
	if i <= 0 {
		return nil
	}
	return &i
}

// strPtrOrNil returns nil for empty strings so the DB stores NULL rather
// than an empty string for "no provider" cases.
func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// lastMessagePreviewLen is the max number of runes captured from the last
// user/assistant message for the api_logs.last_message_preview column.
const lastMessagePreviewLen = 100

// extractLastMessagePreview pulls a short text preview from the last
// conversational message in an LLM request body. Returns nil when no text
// can be extracted. The result is capped at lastMessagePreviewLen runes.
//
// Supports the shapes used across OpenAI, Anthropic and Responses APIs:
//   - messages[] with string or content-block array content
//   - input[] (Responses API) with string or content-block array content
//   - input as a plain string
func extractLastMessagePreview(requestData []byte) *string {
	if len(requestData) == 0 {
		return nil
	}
	var body map[string]any
	if err := json.Unmarshal(requestData, &body); err != nil {
		return nil
	}

	return lastMessagePreview(body)
}

func lastMessagePreview(body object) *string {
	if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
		return strPtrOrNil(truncateRunes(extractTextFromMessage(msgs[len(msgs)-1]), lastMessagePreviewLen))
	}
	if s, ok := body["input"].(string); ok {
		return strPtrOrNil(truncateRunes(s, lastMessagePreviewLen))
	}

	// Responses tool rounds often end with several calls, results or reasoning
	// items. Only conversational messages can supply the preview.
	inputs, _ := body["input"].([]any)
	for i := len(inputs) - 1; i >= 0; i-- {
		msg, _ := inputs[i].(map[string]any)
		if msg["role"] != "user" && msg["role"] != "assistant" {
			continue
		}
		if text := truncateRunes(extractTextFromMessage(msg), lastMessagePreviewLen); text != "" {
			return &text
		}
	}
	return nil
}

// extractTextFromMessage pulls the first textual representation out of a
// single message object. Returns "" for tool-role messages without content.
func extractTextFromMessage(msg any) string {
	m, ok := msg.(map[string]any)
	if !ok {
		return ""
	}
	content, ok := m["content"]
	if !ok {
		return ""
	}
	switch c := content.(type) {
	case string:
		return c
	case []any:
		// Multi-part content (OpenAI multimodal / Anthropic content blocks)
		var parts []string
		for _, part := range c {
			p, ok := part.(map[string]any)
			if !ok {
				continue
			}
			// Anthropic / OpenAI text blocks use "text"
			if t, ok := p["text"].(string); ok && t != "" {
				parts = append(parts, t)
				continue
			}
			// Some payloads use "content" directly
			if t, ok := p["content"].(string); ok && t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// truncateRunes returns s trimmed to at most maxRunes runes. When the
// string is longer it is trimmed and "…" is appended, so callers always
// get an indication that truncation happened.
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	// Stop as soon as the preview fills, even for a multi-megabyte prompt.
	runes := make([]rune, 0, maxRunes+1)
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = len(runes) > 0
			continue
		}
		if space {
			runes = append(runes, ' ')
			space = false
		}
		runes = append(runes, r)
		if len(runes) > maxRunes {
			return string(runes[:maxRunes-1]) + "…"
		}
	}
	return string(runes)
}
