package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lys1313013/llm-gateway/backend/internal/auth"
	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
)

func TestTokenStatsAttribution(t *testing.T) {
	pool := securityDatabase(t)
	ctx := context.Background()
	team, _, owner, peer, foreign := securityFixture(t, pool)
	t.Setenv("DB_TIMEZONE", "Asia/Shanghai")
	config.Load()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	// Both keys have the same name. Exercise real authentication, forwarding
	// and asynchronous stream completion against a local upstream.
	var secrets [2]string
	var ids [2]int
	for i := range secrets {
		key, hash, prefix := auth.GenerateAPIKey()
		rec, err := db.CreateAPIKey(ctx, db.CreateAPIKeyInput{
			UserID: owner, Name: "same", KeyValue: &key, KeyHash: hash, KeyPrefix: prefix,
		})
		if err != nil {
			t.Fatal(err)
		}
		secrets[i], ids[i] = key, rec.ID
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/messages":
			fmt.Fprint(w, `{"usage":{"input_tokens":7,"output_tokens":3}}`)
		case "/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: response.completed\ndata: "+`{"response":{"usage":{"input_tokens":11,"output_tokens":4,"total_tokens":15}}}`+"\n\n")
		default:
			fmt.Fprint(w, `{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1,"total_tokens":5}}`)
		}
	}))
	defer upstream.Close()
	exec(`INSERT INTO provider(name,openai_base_url,anthropic_base_url,responses_base_url) VALUES('local',$1,$1,$1)`, upstream.URL)
	exec(`INSERT INTO model_route(model_pattern,route_type,provider_id,team_id) SELECT '*','openai',id,$1 FROM provider`, team)
	exec(`INSERT INTO exposed_model(model_id,team_id) VALUES('allowed',$1)`, team)
	r := gin.New()
	r.Use(middleware.RequireAuth())
	r.POST("/v1/chat/completions", ChatCompletions)
	r.POST("/v1/messages", AnthropicMessages)
	r.POST("/v1/responses", Responses)
	for i, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(fmt.Sprintf(`{"model":"allowed","stream":%t}`, i == 2)))
		req.Header.Set("Authorization", "Bearer "+secrets[0])
		if i == 1 {
			req.Header.Set("x-api-key", secrets[1])
		}
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	exec(`UPDATE api_logs SET created_at='2026-12-11 16:00:00+00'`)
	exec(`INSERT INTO api_logs(user_id,api_key_id,created_at,total_tokens) VALUES
		($1,NULL,'2026-12-12 15:59:59+00',4),
		($1,NULL,'2026-12-12 16:00:00+00',2),
		($2,101,'2026-12-12 00:00:00+00',30),
		($3,102,'2026-12-12 00:00:00+00',50)`, owner, peer, foreign)

	query := func(role int, end, filter string) db.TokenStats {
		t.Helper()
		status, out := securityRequest(t, DailyTokenStats, owner, role, team, "GET",
			"/api/stats/daily_tokens?start_date=2026-12-12&end_date="+end+filter, "", nil)
		raw, _ := json.Marshal(out["data"])
		var stats db.TokenStats
		if status != 200 || json.Unmarshal(raw, &stats) != nil || strings.Contains(string(raw), "key_hash") ||
			strings.Contains(string(raw), "key_value") || strings.Contains(string(raw), secrets[0]) {
			t.Fatalf("unexpected stats response, status %d", status)
		}
		return stats
	}
	const day = "2026-12-12"
	stats := query(3, day, "")
	if len(stats.APIKeys) != 3 || stats.APIKeys[0].TokenTotals != (db.TokenTotals{RequestCount: 2, PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}) ||
		*stats.APIKeys[0].APIKeyID != ids[0] || *stats.APIKeys[1].APIKeyID != ids[1] || *stats.APIKeys[0].KeyName != "same" ||
		*stats.APIKeys[0].KeyPrefix != secrets[0][:10]+"..." || stats.APIKeys[2].APIKeyID != nil ||
		len(stats.Hourly) != 24 || stats.Hourly[0].TotalTokens != 30 || stats.Hourly[23].TotalTokens != 4 {
		t.Fatalf("wrong totals: %+v", stats)
	}
	if len(query(2, day, "").APIKeys) != 4 || len(query(1, day, "").APIKeys) != 5 ||
		len(query(3, day, "&api_key_id=101").APIKeys) != 0 || len(query(2, day, "&api_key_id=102").APIKeys) != 0 {
		t.Fatal("key stats did not respect user or team scope")
	}
	exec("DELETE FROM api_keys WHERE id=$1", ids[1])
	stats = query(3, "2026-12-13", fmt.Sprintf("&api_key_id=%d", ids[1]))
	if len(stats.APIKeys) != 1 || stats.APIKeys[0].KeyName != nil || *stats.APIKeys[0].APIKeyID != ids[1] ||
		len(stats.Daily) != 1 || stats.Daily[0].TotalTokens != 10 || len(stats.Models) != 1 || stats.Models[0].TotalTokens != 10 {
		t.Fatalf("deleted key filter: %+v", stats)
	}
}

func TestTokenStatsInvalidKey(t *testing.T) {
	for _, raw := range []string{"", "0", "-1", "abc", "2147483648"} {
		status, _ := securityRequest(t, DailyTokenStats, 1, 3, 1, "GET", "/api/stats/daily_tokens?api_key_id="+raw, "", nil)
		if status != http.StatusBadRequest {
			t.Errorf("key %q returned %d", raw, status)
		}
	}
}
