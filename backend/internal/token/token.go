// Package token provides token estimation, mirroring token_utils.py
// in the Python backend.
//
// Uses github.com/pkoukk/tiktoken-go for BPE-compatible encoding.
package token

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	tiktoken "github.com/pkoukk/tiktoken-go"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

// The library's default loader downloads missing vocabularies synchronously.
// Only use pre-populated local cache files, even on the first request.
type localBPELoader struct{}

func init() {
	tiktoken.SetBpeLoader(localBPELoader{})
}

func (localBPELoader) LoadTiktokenBpe(source string) (map[string]int, error) {
	dir := strings.TrimSpace(os.Getenv("TIKTOKEN_CACHE_DIR"))
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("DATA_GYM_CACHE_DIR"))
	}
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "data-gym-cache")
	}
	// SHA-1 is the cache filename convention used by tiktoken-go.
	path := filepath.Join(dir, fmt.Sprintf("%x", sha1.Sum([]byte(source))))
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, errors.New("invalid tiktoken cache file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	ranks := make(map[string]int)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		key, value, _ := strings.Cut(line, " ")
		token, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(token) == 0 {
			return nil, errors.New("invalid cached BPE token")
		}
		rank, err := strconv.Atoi(value)
		if err != nil || rank < 0 {
			return nil, errors.New("invalid cached BPE rank")
		}
		ranks[string(token)] = rank
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for i := range 256 {
		if _, ok := ranks[string([]byte{byte(i)})]; !ok {
			return nil, errors.New("incomplete cached BPE vocabulary")
		}
	}
	return ranks, nil
}

// Cache both hits and misses per encoding, not per arbitrary model alias.
// A process restart picks up any vocabularies installed after first use.
var encoders sync.Map

func cachedEncoder(name string) *tiktoken.Tiktoken {
	load, ok := encoders.Load(name)
	if !ok {
		load, _ = encoders.LoadOrStore(name, sync.OnceValue(func() *tiktoken.Tiktoken {
			enc, _ := tiktoken.GetEncoding(name)
			return enc
		}))
	}
	return load.(func() *tiktoken.Tiktoken)()
}

func getEncoder(model string) *tiktoken.Tiktoken {
	name := tiktoken.MODEL_TO_ENCODING[model]
	if name == "" {
		for prefix, encoding := range tiktoken.MODEL_PREFIX_TO_ENCODING {
			if strings.HasPrefix(model, prefix) {
				name = encoding
				break
			}
		}
	}
	if name != "" && name != tiktoken.MODEL_CL100K_BASE {
		if enc := cachedEncoder(name); enc != nil {
			return enc
		}
	}
	return cachedEncoder(tiktoken.MODEL_CL100K_BASE)
}

// EstimateTokens returns the BPE token count for text under the given model.
// Falls back to cl100k_base if the model is unknown, and to a length-based
// heuristic if even that fails.
func EstimateTokens(text, model string) int {
	if text == "" {
		return 0
	}
	enc := getEncoder(model)
	if enc == nil {
		return max(1, len(text)/3)
	}
	return len(enc.EncodeOrdinary(text))
}

// EstimateAnthropicTokens uses cl100k_base as an approximation (the Python
// backend does the same).
func EstimateAnthropicTokens(text string) int {
	return EstimateTokens(text, "cl100k_base")
}

// ---------------------------------------------------------------------------
// Normalize usage — convert upstream usage payloads into the canonical
// {prompt, completion, total, cache_*, raw} shape used in api_logs.
// ---------------------------------------------------------------------------

// NormalizeUsage returns nil if the payload is empty or unrecognized.
func NormalizeUsage(raw json.RawMessage) *models.NormalizedUsage {
	if len(raw) == 0 {
		return nil
	}
	var u map[string]any
	if err := json.Unmarshal(raw, &u); err != nil {
		return nil
	}
	out := &models.NormalizedUsage{Raw: raw}
	if v, ok := u["input_tokens"]; ok {
		out.PromptTokens = asInt(v)
		out.CompletionTokens = asInt(u["output_tokens"])
		if details, ok := u["input_tokens_details"].(map[string]any); ok {
			// Responses includes cached reads in input_tokens.
			out.CacheReadInputTokens = asInt(details["cached_tokens"])
		} else {
			// Anthropic reports cache writes and reads separately from input_tokens.
			out.CacheCreationInputTokens = asInt(u["cache_creation_input_tokens"])
			out.CacheReadInputTokens = asInt(u["cache_read_input_tokens"])
			out.PromptTokens += out.CacheCreationInputTokens + out.CacheReadInputTokens
		}
	} else if v, ok := u["prompt_tokens"]; ok {
		// Chat Completions also includes cached reads in prompt_tokens.
		out.PromptTokens = asInt(v)
		out.CompletionTokens = asInt(u["completion_tokens"])
		if pd, ok := u["prompt_tokens_details"].(map[string]any); ok {
			out.CacheReadInputTokens = asInt(pd["cached_tokens"])
		}
	} else {
		return nil
	}
	if total, ok := u["total_tokens"].(float64); ok {
		out.TotalTokens = int(total)
	} else {
		out.TotalTokens = out.PromptTokens + out.CompletionTokens
	}
	return out
}

func asInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	}
	return 0
}

// ---------------------------------------------------------------------------
// Estimate from request/response when the upstream omits usage
// ---------------------------------------------------------------------------

// CalculateOpenAIUsage estimates Chat Completions and Responses usage.
func CalculateOpenAIUsage(requestData, responseData any) models.NormalizedUsage {
	req, _ := requestData.(map[string]any)
	model, _ := req["model"].(string)
	return estimateUsage(model, flattenOpenAIPrompt(req), flattenOpenAICompletion(responseData))
}

func estimateUsage(model, prompt, completion string) models.NormalizedUsage {
	in := EstimateTokens(prompt, model)
	out := EstimateTokens(completion, model)
	return models.NormalizedUsage{
		PromptTokens:     in,
		CompletionTokens: out,
		TotalTokens:      in + out,
	}
}

// tokenText collects visible text and tool payloads across all three APIs.
// Separate adjacent parts so a word cannot merge across message boundaries.
type tokenText struct{ strings.Builder }

func (b *tokenText) text(value any) {
	if s, ok := value.(string); ok && s != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
}

func (b *tokenText) json(value any) {
	if value != nil {
		data, _ := json.Marshal(value)
		b.text(string(data))
	}
}

func (b *tokenText) content(value any) {
	switch v := value.(type) {
	case string:
		b.text(v)
	case []any:
		for _, part := range v {
			b.content(part)
		}
	case map[string]any:
		typ, _ := v["type"].(string)
		switch typ {
		case "image", "image_url", "input_image", "input_audio", "audio", "file", "input_file", "document":
			// Media cost depends on the upstream model. Count a placeholder
			// instead of treating a URL or base64 data as natural language.
			b.text("<" + typ + ">")
		case "function_call", "custom_tool_call":
			b.json(v)
		case "function_call_output", "custom_tool_call_output":
			b.content(v["output"])
		case "tool_use", "server_tool_use":
			b.text(v["name"])
			b.json(v["input"])
		case "reasoning":
			b.content(v["summary"])
			b.content(v["content"])
		default:
			// Messages, text/refusal/thinking blocks and nested tool results.
			b.text(v["text"])
			b.text(v["refusal"])
			b.text(v["thinking"])
			b.text(v["reasoning_content"])
			b.content(v["content"])
			b.json(v["tool_calls"])
			b.json(v["function_call"])
		}
	}
}

func flattenOpenAIPrompt(req any) string {
	m, _ := req.(map[string]any)
	var b tokenText
	b.content(m["instructions"])
	b.content(m["input"])
	b.content(m["messages"])
	b.json(m["tools"])
	b.json(m["functions"])
	return b.String()
}

func flattenOpenAICompletion(resp any) string {
	m, _ := resp.(map[string]any)
	var b tokenText
	if output, ok := m["output"].([]any); ok && len(output) > 0 {
		b.content(output)
	} else if choices, ok := m["choices"].([]any); ok && len(choices) > 0 {
		for _, raw := range choices {
			choice, _ := raw.(map[string]any)
			if msg, ok := choice["message"].(map[string]any); ok {
				b.content(msg)
			} else {
				b.text(choice["text"])
			}
		}
	} else {
		// Stream aggregated from deltas, without a terminal response object.
		b.content(m)
	}
	return b.String()
}

// CalculateAnthropicUsage estimates Messages usage, including nested tool results.
func CalculateAnthropicUsage(requestData, responseData any) models.NormalizedUsage {
	req, _ := requestData.(map[string]any)
	var prompt, completion tokenText
	prompt.content(req["system"])
	prompt.content(req["messages"])
	prompt.json(req["tools"])
	completion.content(responseData)
	return estimateUsage(tiktoken.MODEL_CL100K_BASE, prompt.String(), completion.String())
}
