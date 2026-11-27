package proxy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestAggregateResponsesStreamPreservesTerminalOutput(t *testing.T) {
	// Some upstreams provide the text and tool calls only in the terminal
	// event. Large output items can put that event over the old scanner limit.
	responseJSON := `{"id":"resp_1","status":"completed","output":[` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` +
		strings.Repeat("a", 1024*1024) + `"}]},` +
		`{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"}],` +
		`"usage":{"input_tokens":5,"output_tokens":10}}`
	stream := responsesStreamer{pending: []byte("event: response.completed\r\n" +
		`data: {"response":` + responseJSON + "}\r\n\r\n")}
	var want map[string]any
	if err := json.Unmarshal([]byte(responseJSON), &want); err != nil {
		t.Fatal(err)
	}
	if got := aggregateResponsesStream(stream.collectEvents()); !reflect.DeepEqual(got, want) {
		t.Fatalf("terminal response was not preserved: id = %v, status = %v", got["id"], got["status"])
	}
}

func TestAggregateResponsesStreamFallsBackToDeltas(t *testing.T) {
	stream := responsesStreamer{pending: []byte(`data: {"type":"response.output_text.delta","delta":"partial "}

data: {"type":"response.output_text.delta","delta":"reply"}

data: {"type":"response.incomplete","response":{"output":[],"usage":{"output_tokens":2}}}

`)}
	want := map[string]any{
		"role":    "assistant",
		"content": "partial reply",
		"usage":   map[string]any{"output_tokens": float64(2)},
	}
	if got := aggregateResponsesStream(stream.collectEvents()); !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %#v, want %#v", got, want)
	}
}
