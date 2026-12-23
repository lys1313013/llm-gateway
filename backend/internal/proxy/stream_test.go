package proxy

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParallelResponsesTools(t *testing.T) {
	c := newCapture("responses")
	c.decoder.feed([]byte(`data:{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"itemB","call_id":"callB","name":"b"}}

data:{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"itemA","call_id":"callA","name":"a"}}

data:{"type":"response.function_call_arguments.delta","item_id":"itemB","delta":"b"}

data:{"type":"response.function_call_arguments.delta","output_index":1,"delta":"a"}

data:{"type":"response.function_call_arguments.done","item_id":"itemB","arguments":"bb"}

data:{"type":"response.function_call_arguments.delta","item_id":"itemA","delta":"a"}

data:{"type":"response.incomplete","response":{"status":"incomplete","output":[],"usage":{"input_tokens":1,"output_tokens":2}}}

`))
	out, problem := c.finish()
	if problem == "" || out["usage"] == nil || out["status"] != "incomplete" {
		t.Fatal(out, problem)
	}
	checkCalls(t, out)
}

func checkCalls(t *testing.T, out object) {
	t.Helper()
	calls := out["tool_calls"].([]any)
	if len(calls) != 2 {
		t.Fatal(out)
	}
	for i, want := range []string{"a", "b"} {
		call := calls[i].(object)
		fn := call["function"].(object)
		if call["id"] != "call"+strings.ToUpper(want) || fn["name"] != want || fn["arguments"] != want+want {
			t.Fatal(out)
		}
	}
}

func TestParallelChatTools(t *testing.T) {
	c := newCapture("openai")
	c.decoder.feed([]byte(`data:{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"callB","function":{"name":"b","arguments":"b"}},{"index":0,"id":"callA","function":{"name":"a","arguments":"a"}}]}}]}

data:{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"a"}},{"index":1,"function":{"arguments":"b"}}]}}]}

data:[DONE]`))
	out, problem := c.finish()
	if problem != "" {
		t.Fatal(problem)
	}
	checkCalls(t, out)
}

func TestTerminalErrors(t *testing.T) {
	for _, tc := range []struct{ protocol, wire string }{
		{"anthropic", "event: error\ndata:{\"message\":\"failed\"}\n\n"},
		{"anthropic", "event: message_start\ndata:{}\n\n"},
		{"responses", "data:{\"type\":\"response.failed\",\"response\":{\"status\":\"failed\"}}\n\n"},
		{"responses", "data:{\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"},
		{"openai", "data:{\"error\":{\"message\":\"oops\"}}\n\ndata:[DONE]\n\n"},
		{"openai", "data:{\"choices\":[]}\n\n"},
		{"openai", "data:invalid\n\ndata:[DONE]\n\n"},
	} {
		c := newCapture(tc.protocol)
		c.decoder.feed([]byte(tc.wire))
		if _, problem := c.finish(); problem == "" {
			t.Fatal("missed error", tc)
		}
	}
}

func TestCaptureLimitsKeepSubsequentUsage(t *testing.T) {
	c := newCapture("openai")
	c.remaining = 5
	c.decoder.feed([]byte("data:{\"choices\":[{\"delta\":{\"content\":\"long text\"}}]}\n\n"))
	c.decoder.feed([]byte("data: " + strings.Repeat("x", maxEventBytes) + "\n\n"))
	c.decoder.feed([]byte("data:{\"usage\":\ndata:{\"prompt_tokens\":7}}\n\ndata:[DONE]\n\n"))
	out, problem := c.finish()
	if problem == "" || out["log_truncated"] != true || out["content"] != "" || number(out["usage"].(object)["prompt_tokens"]) != 7 {
		t.Fatal(out, problem)
	}
}

func BenchmarkResponsesAggregation(b *testing.B) {
	for _, n := range []int{4000, 8000, 16000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			ev := object{"delta": "abcd"}
			for b.Loop() {
				c := newCapture("responses")
				for i := 0; i < n; i++ {
					c.responses.event(c, "response.output_text.delta", ev, 4)
				}
				out, _ := c.finish()
				if len(out["content"].(string)) != 4*n {
					b.Fatal("length mismatch")
				}
			}
		})
	}
}

func TestAnthropicInterleavedBlocksAndUsage(t *testing.T) {
	c := newCapture("anthropic")
	c.decoder.feed([]byte(`event: message_start
data: {"message":{"usage":{"input_tokens":10,"cache_read_input_tokens":3}}}

data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","input":{}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"[1"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"thought"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"2]"}}

data: {"type":"message_delta","usage":{"output_tokens":4}}

data: {"type":"message_stop"}

`))
	out, problem := c.finish()
	usage := out["usage"].(object)
	if problem != "" || number(usage["cache_read_input_tokens"]) != 3 || number(usage["output_tokens"]) != 4 {
		t.Fatal(out, problem)
	}
	blocks := out["content"].([]any)
	if len(blocks) != 2 || blocks[0].(object)["thinking"] != "thought" || string(blocks[1].(object)["input"].(json.RawMessage)) != "[12]" {
		t.Fatal(blocks)
	}
}
