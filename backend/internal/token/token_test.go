package token

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeUsageCacheAccounting(t *testing.T) {
	tests := []struct {
		name                                  string
		raw                                   string
		input, output, total, cached, written int
	}{
		{
			name:  "Responses hit already included in input",
			raw:   `{"input_tokens":23053,"input_tokens_details":{"cached_tokens":22765},"output_tokens":83,"total_tokens":23136}`,
			input: 23053, output: 83, total: 23136, cached: 22765,
		},
		{
			name:  "Responses explicit miss",
			raw:   `{"input_tokens":6358,"input_tokens_details":{"cached_tokens":0},"output_tokens":4}`,
			input: 6358, output: 4, total: 6362,
		},
		{
			name:  "Responses without details uses reported total",
			raw:   `{"input_tokens":10,"output_tokens":3,"total_tokens":15}`,
			input: 10, output: 3, total: 15,
		},
		{
			name:  "Chat Completions hit already included in prompt",
			raw:   `{"prompt_tokens":1500,"prompt_tokens_details":{"cached_tokens":1024},"completion_tokens":8}`,
			input: 1500, output: 8, total: 1508, cached: 1024,
		},
		{
			name:  "Anthropic cache reads and writes are additional input",
			raw:   `{"input_tokens":10,"cache_creation_input_tokens":20,"cache_read_input_tokens":200,"output_tokens":5}`,
			input: 230, output: 5, total: 235, cached: 200, written: 20,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeUsage([]byte(tt.raw))
			if got == nil {
				t.Fatal("usage missing")
			}
			if got.PromptTokens != tt.input || got.CompletionTokens != tt.output || got.TotalTokens != tt.total ||
				got.CacheReadInputTokens != tt.cached || got.CacheCreationInputTokens != tt.written {
				t.Errorf("input=%d output=%d total=%d cached=%d written=%d", got.PromptTokens, got.CompletionTokens,
					got.TotalTokens, got.CacheReadInputTokens, got.CacheCreationInputTokens)
			}
		})
	}
}

type rejectNetwork struct{ t *testing.T }

func (r rejectNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	r.t.Error("token estimation must not download a vocabulary")
	return nil, errors.New("network disabled")
}

func offlineCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TIKTOKEN_CACHE_DIR", dir)
	original := http.DefaultTransport
	http.DefaultTransport = rejectNetwork{t}
	encoders.Clear()
	t.Cleanup(func() {
		http.DefaultTransport = original
		encoders.Clear()
	})
	return dir
}

func TestOfflineEncoding(t *testing.T) {
	dir := offlineCache(t)
	const source = "https://openaipublic.blob.core.windows.net/encodings/cl100k_base.tiktoken"
	path := filepath.Join(dir, fmt.Sprintf("%x", sha1.Sum([]byte(source))))
	const text = "hello hello"
	if got := EstimateTokens(text, "gpt-4o-mini"); got != len(text)/3 {
		t.Fatalf("empty cache estimate = %d", got)
	}
	if err := os.WriteFile(path, []byte("YQ==\n"), 0600); err != nil {
		t.Fatal(err)
	}
	encoders.Clear()
	if got := EstimateTokens(text, "unknown"); got != len(text)/3 {
		t.Fatalf("invalid cache estimate = %d", got)
	}

	// A tiny local byte vocabulary with one extra word, no remote files.
	var data strings.Builder
	for i := range 256 {
		fmt.Fprintf(&data, "%s %d\n", base64.StdEncoding.EncodeToString([]byte{byte(i)}), i)
	}
	data.WriteString("aGVsbG8= 256\n")
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	// Exercise the loader directly so tiktoken's global encoding cache
	// does not retain the synthetic vocabulary across tests.
	ranks, err := (localBPELoader{}).LoadTiktokenBpe(source)
	if err != nil || len(ranks) != 257 || ranks["hello"] != 256 {
		t.Fatalf("local vocabulary unavailable: tokens=%d error=%v", len(ranks), err)
	}
}

func TestUsageEstimationWithoutUpstreamUsage(t *testing.T) {
	offlineCache(t)
	for _, tc := range []struct {
		name, request, response, prompt, completion string
		anthropic                                   bool
	}{
		{
			name:       "Responses plain input and instructions",
			request:    `{"instructions":"保持简洁","input":"hello world"}`,
			response:   `{"output":[{"type":"message","content":[{"type":"output_text","text":"Hi!"}]}]}`,
			prompt:     "保持简洁\nhello world",
			completion: "Hi!",
		},
		{
			name: "Responses previous calls and multimodal outputs",
			request: `{"input":[{"role":"user","content":[{"type":"input_text","text":"question"},{"type":"input_image","image_url":"data:ignore"}]},
				{"type":"function_call","name":"search","arguments":"{}"},
				{"type":"function_call_output","output":[{"type":"input_text","text":"search results"},{"type":"input_file","file_data":"ignore"}]},
				{"type":"custom_tool_call_output","output":"final result"}]}`,
			response:   `{"output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"reason"}]},{"type":"message","content":[{"type":"refusal","refusal":"refused"}]}]}`,
			prompt:     "question\n<input_image>\n" + `{"arguments":"{}","name":"search","type":"function_call"}` + "\nsearch results\n<input_file>\nfinal result",
			completion: "reason\nrefused",
		},
		{
			name:       "Chat history, tools and multiple choices",
			request:    `{"messages":[{"role":"assistant","tool_calls":[{"id":"tool"}]},{"role":"tool","content":"answer"}],"tools":[{"name":"search"}]}`,
			response:   `{"choices":[{"message":{"content":"first"}},{"message":{"content":[{"type":"text","text":"second"}]}}]}`,
			prompt:     `[{"id":"tool"}]` + "\nanswer\n" + `[{"name":"search"}]`,
			completion: "first\nsecond",
		},
		{
			name:       "OpenAI aggregate from deltas",
			request:    `{"input":"call tool"}`,
			response:   `{"content":"result","tool_calls":[{"id":"call"}]}`,
			prompt:     "call tool",
			completion: "result\n" + `[{"id":"call"}]`,
		},
		{
			name: "Anthropic nested tool results",
			request: `{"system":[{"type":"text","text":"system"}],"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"find","input":{"city":"北京"}}]},
				{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"sunny"},{"type":"image","source":{"data":"ignore"}}]}]}]}`,
			response:   `{"content":[{"type":"thinking","thinking":"thinking"},{"type":"text","text":"sunny"}]}`,
			prompt:     "system\nfind\n" + `{"city":"北京"}` + "\nsunny\n<image>",
			completion: "thinking\nsunny",
			anthropic:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req, resp map[string]any
			if err := json.Unmarshal([]byte(tc.request), &req); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.response), &resp); err != nil {
				t.Fatal(err)
			}
			estimate := CalculateOpenAIUsage
			if tc.anthropic {
				estimate = CalculateAnthropicUsage
			} else {
				if got := flattenOpenAIPrompt(req); got != tc.prompt {
					t.Errorf("prompt=%q want %q", got, tc.prompt)
				}
				if got := flattenOpenAICompletion(resp); got != tc.completion {
					t.Errorf("completion=%q want %q", got, tc.completion)
				}
			}
			got := estimate(req, resp)
			in, out := EstimateTokens(tc.prompt, ""), EstimateTokens(tc.completion, "")
			if got.PromptTokens != in || got.CompletionTokens != out || got.TotalTokens != in+out || got.Raw != nil {
				t.Errorf("usage=%+v, want input=%d output=%d", got, in, out)
			}
		})
	}
}
