package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

func TestBodyLimits(t *testing.T) {
	for _, protocol := range []string{"", "openai", "anthropic", "responses"} {
		for _, length := range []int64{-1, 5} {
			c, w := securityContext(t, 1, 3, 1)
			c.Request = httptest.NewRequest("POST", "/", strings.NewReader("12345"))
			c.Request.ContentLength = length
			if _, ok := readBody(c, protocol, 4); ok || w.Code != 413 || !json.Valid(w.Body.Bytes()) {
				t.Fatalf("protocol=%s length=%d status=%d", protocol, length, w.Code)
			}
		}
	}
	c, _ := securityContext(t, 1, 3, 1)
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader("1234"))
	if body, ok := readBody(c, "openai", 4); !ok || string(body) != "1234" {
		t.Fatal("valid body was rejected")
	}
}

func TestRouteSelection(t *testing.T) {
	url := "http://example.invalid/v1/"
	routes := []models.ModelRoute{
		{ID: 1, ModelPattern: "other", OpenAIBaseURL: &url},
		{ID: 2, ModelPattern: "org*", AnthropicBaseURL: &url},
		{ID: 3, ModelPattern: "org/?", OpenAIBaseURL: &url},
		{ID: 4, ModelPattern: "*", OpenAIBaseURL: &url, ResponsesBaseURL: &url},
	}
	for protocol, id := range map[string]int{"openai": 3, "anthropic": 2, "responses": 4} {
		if r, _ := selectRoute(routes, "org/x", protocol); r == nil || r.ID != id {
			t.Errorf("%s returned wrong route", protocol)
		}
	}
	if r, _ := selectRoute(routes[:2], "org/x", "openai"); r != nil {
		t.Error("matched different protocol")
	}
}

func TestForwardLoggingAndUsage(t *testing.T) {
	pool := securityDatabase(t)
	ctx := t.Context()
	team, _, owner, _, _ := securityFixture(t, pool)
	t.Setenv("SESSION_ID_HEADERS", "X-Test-Session")
	config.Load()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), `"model":"upstream"`) || !strings.Contains(string(body), "9007199254740993") || strings.Contains(string(body), "team_id") {
			t.Error("unexpected upstream payload")
		}
		switch r.URL.Path {
		case "/v1/messages":
			w.Header().Set("Content-Length", "500")
			fmt.Fprint(w, `{"incomplete":`)
		case "/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: response.failed\ndata: "+`{"response":{"status":"failed","error":{"message":"failure"},"usage":{"input_tokens":7,"output_tokens":4}}}`+"\n\n")
		default:
			fmt.Fprint(w, `{"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
		}
	}))
	defer upstream.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO provider(name,openai_base_url,anthropic_base_url,responses_base_url) VALUES('local',$1,$1,$1)`, upstream.URL)
	exec(`INSERT INTO model_route(model_pattern,route_type,provider_id,team_id,target_model,log_requests,log_responses)
        SELECT '*','openai',id,$1,'upstream',false,false FROM provider`, team)
	exec(`INSERT INTO exposed_model(model_id,team_id) VALUES('model',$1)`, team)
	for _, tc := range []struct {
		handler            gin.HandlerFunc
		status             int
		stream, management bool
	}{
		{ChatCompletions, 200, false, false}, {AnthropicMessages, 502, false, false}, {Responses, 200, true, false}, {TestChat, 200, false, true},
	} {
		c, w := securityContext(t, owner, 3, team)
		body := fmt.Sprintf(`{"model":"model","stream":%t,"input":[9007199254740993]}`, tc.stream)
		if tc.management {
			body = fmt.Sprintf(`{"team_id":%d,`, team) + body[1:]
		}
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(body))
		c.Request.Header.Set("X-Test-Session", strings.Repeat("a", 160))
		tc.handler(c)
		if w.Code != tc.status {
			t.Fatalf("status %d want %d", w.Code, tc.status)
		}
	}
	var rows, errors, contents, sessions, tokens int
	err := pool.QueryRow(ctx, `SELECT count(*),count(error_message),count(*) FILTER (WHERE request_data IS NOT NULL OR response_data IS NOT NULL OR request_headers IS NOT NULL OR response_headers IS NOT NULL OR last_message_preview IS NOT NULL),count(*) FILTER (WHERE session_id LIKE 'sha256:%'),sum(total_tokens) FROM api_logs`).Scan(&rows, &errors, &contents, &sessions, &tokens)
	if err != nil || rows != 4 || errors != 2 || contents != 0 || sessions != 3 || tokens != 25 {
		t.Fatalf("rows %d errors %d contents %d sessions %d tokens %d err=%v", rows, errors, contents, sessions, tokens, err)
	}
	c, w := securityContext(t, owner, 3, team)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	c.Request = c.Request.WithContext(cancelled)
	forwardRequest(c, nil, "model", "openai", team, false, false)
	if w.Code != 503 {
		t.Fatalf("failed route lookup reported %d", w.Code)
	}
}
