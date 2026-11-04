package handlers_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/handlers"
)

func TestLogSearchInvalidTimes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/logs", handlers.ListLogs)
	for _, query := range []string{
		"start_time=invalid",
		"end_time=2026-10-29",
		"start_time=2026-10-29T00:00:00",
		"start_time=2026-10-30T00:00:00Z&end_time=2026-10-29T00:00:00Z",
	} {
		t.Run(query, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/api/logs?"+query, nil))
			if w.Code != 400 {
				t.Fatalf("expected 400 before querying DB, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestLogSearchFilters(t *testing.T) {
	r := setupRouter(t)
	root := registerRoot(t, r, "gtest_logsearch")
	common := registerCommon(t, r)
	_, me := doJSON(t, r, "GET", "/api/auth/me", nil, common)
	userID := int(me["data"].(map[string]any)["id"].(float64))
	ctx := context.Background()
	model := fmt.Sprintf("logsearch-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = db.Pool.Exec(ctx, `DELETE FROM api_logs WHERE model = $1`, model)
	})
	start := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	rows := []struct {
		at                time.Time
		request, response any
		owner             any
	}{
		{start, `{"input":"中文 Hello 100%_path\\file's"}`, `{"output":"Accepted"}`, userID},
		{end.Add(-time.Microsecond), `{"input":"中文 Hello 100Xapath"}`, `{"output":"Rejected"}`, nil},
		{end, `{"input":"Accepted"}`, `{"output":"中文 Hello"}`, nil},
		{start.Add(-time.Microsecond), `{"input":"中文 Hello"}`, `{"output":"Accepted"}`, nil},
		{start.Add(time.Second), nil, nil, nil},
	}
	ids := make([]int, len(rows))
	for i, row := range rows {
		err := db.Pool.QueryRow(ctx, `INSERT INTO api_logs
			(model, created_at, request_data, response_data, user_id, protocol, status_code)
			VALUES ($1, $2, $3, $4, $5, 'openai', 200) RETURNING id`,
			model, row.at, row.request, row.response, row.owner).Scan(&ids[i])
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		params map[string]string
		want   []int
		total  int
		common bool
	}{
		{"no content filter includes null", nil, []int{4, 3, 2, 1, 0}, 5, false},
		{"request only", map[string]string{"request_search": "中文 hello"}, []int{3, 1, 0}, 3, false},
		{"response only", map[string]string{"response_search": "中文 hello"}, []int{2}, 1, false},
		{"both use AND", map[string]string{"request_search": "中文", "response_search": "accepted"}, []int{3, 0}, 2, false},
		{"literal percent and underscore", map[string]string{"request_search": "100%_path"}, []int{0}, 1, false},
		{"literal backslash and quote", map[string]string{"request_search": `path\\file's`}, []int{0}, 1, false},
		{"SQL text is literal", map[string]string{"response_search": `' OR 1=1 --`}, nil, 0, false},
		{"half-open time boundaries with microseconds", map[string]string{"start_time": start.Format(time.RFC3339Nano), "end_time": end.Format(time.RFC3339Nano)}, []int{4, 1, 0}, 3, false},
		{"start only", map[string]string{"start_time": end.Format(time.RFC3339Nano)}, []int{2}, 1, false},
		{"end only", map[string]string{"end_time": start.Format(time.RFC3339Nano)}, []int{3}, 1, false},
		{"timezone equivalent", map[string]string{"start_time": "2026-10-29T08:00:00+08:00", "end_time": "2026-10-29T08:00:01+08:00"}, []int{0}, 1, false},
		{"all filters", map[string]string{"start_time": start.Format(time.RFC3339Nano), "end_time": end.Format(time.RFC3339Nano), "request_search": "中文", "response_search": "accepted", "protocol": "openai", "status_code": "200"}, []int{0}, 1, false},
		{"pagination keeps total", map[string]string{"request_search": "中文", "limit": "1", "offset": "1"}, []int{1}, 3, false},
		{"common user list and count", map[string]string{"request_search": "中文"}, []int{0}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := url.Values{"model": {model}}
			for k, v := range tc.params {
				params.Set(k, v)
			}
			auth := root
			if tc.common {
				auth = common
			}
			w, body := doJSON(t, r, "GET", "/api/logs?"+params.Encode(), nil, auth)
			if w.Code != 200 {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			logs, _ := body["data"].([]any)
			if len(logs) != len(tc.want) || int(body["total"].(float64)) != tc.total {
				t.Fatalf("got %d rows, total %v; want %d rows, total %d: %s", len(logs), body["total"], len(tc.want), tc.total, w.Body.String())
			}
			for i, want := range tc.want {
				log := logs[i].(map[string]any)
				if int(log["id"].(float64)) != ids[want] {
					t.Errorf("row %d: got id %v, want %d", i, log["id"], ids[want])
				}
				if log["request_data"] != nil || log["response_data"] != nil {
					t.Error("list returned large JSON payloads")
				}
			}
		})
	}
}
