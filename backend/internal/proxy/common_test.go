package proxy

import (
	"strings"
	"testing"
)

func TestExtractLastMessagePreview(t *testing.T) {
	for _, tc := range []struct{ name, request, want string }{
		{"tool round", `{"input":[
			{"role":"user","content":"earlier"},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"检查"},{"type":"input_text","text":"日志"}]},
			{"type":"function_call","arguments":"hidden"},
			{"type":"function_call_output","output":"hidden"}]}`, "检查 日志"},
		{"assistant before non-text items", `{"input":[
			{"role":"user","content":"earlier"},
			{"role":"assistant","content":[{"type":"output_text","text":"latest\n  answer"}]},
			{"role":"user","content":[{"type":"input_image","image_url":"url"}]},
			{"role":"user","content":"  "},
			{"role":"developer","content":"hidden"},
			{"type":"reasoning","content":[{"text":"hidden"}]}]}`, "latest answer"},
		{"tools only", `{"input":[{"type":"function_call_output","output":"hidden"}]}`, ""},
		{"plain input", `{"input":"hello"}`, "hello"},
		{"messages", `{"messages":[{"role":"user","content":"hello"}]}`, "hello"},
		{"rune limit", `{"input":[{"role":"user","content":"` + strings.Repeat("好", 101) + `"},{"type":"function_call_output"}]}`, strings.Repeat("好", 99) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractLastMessagePreview([]byte(tc.request))
			if got == nil {
				if tc.want != "" {
					t.Fatalf("missing preview, want %q", tc.want)
				}
			} else if *got != tc.want || tc.want == "" {
				t.Fatalf("got %q, want %q", *got, tc.want)
			}
		})
	}
}
