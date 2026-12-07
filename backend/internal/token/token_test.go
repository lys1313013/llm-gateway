package token

import "testing"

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
