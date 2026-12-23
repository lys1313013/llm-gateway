package db

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestHistoricalResponsesPreview(t *testing.T) {
	setupScratch(t)
	ctx := context.Background()
	if err := Migrate(ctx, MigrateOptions{AppVersion: "test"}); err != nil {
		t.Fatal(err)
	}
	protocol, session, saved := "responses", "history", "stored preview"
	cases := []struct {
		request string
		stored  *string
		want    string
	}{
		{`{"input":[{"role":"user","content":"earlier"},
			{"role":"assistant","content":[{"type":"output_text","text":"hello\n"},{"text":" 世界"}]},
			{"role":"user","content":[{"type":"input_image"}]},
			{"role":"developer","content":"hidden"},
			{"type":"function_call_output","output":"hidden"}]}`, nil, "hello 世界"},
		{`{"input":[{"role":"user","content":"` + strings.Repeat("好", 101) + `"},{"type":"function_call_output"}]}`, nil, strings.Repeat("好", 99) + "…"},
		{`{"input":[{"type":"function_call_output","output":"hidden"}]}`, nil, ""},
		{`{"input":[{"role":"user","content":"different"}]}`, &saved, saved},
	}
	for _, tc := range cases {
		if err := InsertLog(ctx, InsertLogInput{Protocol: &protocol, SessionID: &session, RequestData: []byte(tc.request), LastMessagePreview: tc.stored}); err != nil {
			t.Fatal(err)
		}
	}
	scope := LogScope{All: true}
	logs, err := GetLogsBySession(ctx, session, 10, 0, scope)
	if err != nil || len(logs) != len(cases) {
		t.Fatalf("session returned %d logs: %v", len(logs), err)
	}
	for i, tc := range cases {
		page, err := GetLogs(ctx, LogListFilter{Limit: 1, Offset: len(cases) - 1 - i, Scope: scope})
		if err != nil || len(page) != 1 || page[0].ID != logs[i].ID || len(page[0].RequestData) != 0 {
			t.Fatalf("unexpected list page for case %d: %v", i, err)
		}
		detail, err := GetLogByID(ctx, logs[i].ID, scope)
		if err != nil || detail == nil {
			t.Fatalf("detail: %v", err)
		}
		for _, got := range []*string{page[0].LastMessagePreview, logs[i].LastMessagePreview, detail.LastMessagePreview} {
			if got == nil && tc.want != "" || got != nil && (*got != tc.want || tc.want == "") {
				t.Fatalf("case %d: expected preview %q", i, tc.want)
			}
		}
	}
}

func TestSessionPageSummaries(t *testing.T) {
	setupScratch(t)
	ctx := context.Background()
	if err := Migrate(ctx, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Pool.Exec(ctx, `
		INSERT INTO users(id,username,password_hash) VALUES (1,'one','dummy'),(2,'two','dummy');
		INSERT INTO api_logs(user_id,session_id,model,status_code,protocol,total_tokens) VALUES
			(1,'a','other',200,'openai',1),
			(1,'b','less',400,'openai',3),
			(1,'b','more',200,'responses',4),
			(1,'b','more',200,'responses',5),
			(1,'c',NULL,NULL,NULL,6),
			(2,'b','foreign',201,'anthropic',99)`); err != nil {
		t.Fatal(err)
	}
	scope := LogScope{UserID: 1}
	page, err := GetSessions(ctx, SessionsListFilter{Scope: scope, Limit: 2, Offset: 1})
	if err != nil || len(page) != 2 || page[0].SessionID != "b" || page[1].SessionID != "c" {
		t.Fatalf("page=%+v, err=%v", page, err)
	}
	b := page[0]
	if b.RequestCount != 3 || b.TotalTokens != 12 || strings.Join(b.Models, ",") != "more,less" ||
		len(b.StatusSummary) != 2 || b.StatusSummary["200"] != 2 || b.StatusSummary["400"] != 1 ||
		len(b.ProtocolSummary) != 2 || b.ProtocolSummary["responses"] != 2 || b.ProtocolSummary["openai"] != 1 {
		t.Fatalf("unexpected page summary: %+v", b)
	}
	if len(page[1].Models)+len(page[1].ProtocolSummary)+len(page[1].StatusSummary) != 0 {
		t.Fatalf("NULL dimensions: %+v", page[1])
	}
	meta, err := GetSessionMeta(ctx, "b", scope)
	if err != nil || !reflect.DeepEqual(meta, &b) {
		t.Fatalf("detail disagrees with page: %+v err=%v", meta, err)
	}
}

func TestTodayStatsLocalDayAndStreamErrors(t *testing.T) {
	t.Setenv("DB_TIMEZONE", "Asia/Shanghai")
	setupScratch(t)
	ctx := context.Background()
	if err := Migrate(ctx, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Pool.Exec(ctx, `
		WITH d AS (SELECT date_trunc('day', now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' AS start_at)
		INSERT INTO api_logs(created_at,status_code,error_message,total_tokens)
		SELECT start_at + delta, code, msg, tokens FROM d CROSS JOIN (VALUES
		  (interval '-1 second',200,NULL,50),
		  (interval '0 seconds',200,NULL,1),
		  (interval '1 minute',200,'stream interrupted',2),
		  (interval '2 minutes',500,NULL,3),
		  (interval '3 minutes',NULL,NULL,4),
		  (interval '23:59:59',201,'',5),
		  (interval '24 hours',200,NULL,50)) fixtures(delta,code,msg,tokens)`); err != nil {
		t.Fatal(err)
	}
	stats, err := GetTodayStats(ctx, LogScope{All: true})
	if err != nil || stats.TotalRequests != 5 || stats.SuccessRequests != 2 || stats.ErrorRequests != 3 || stats.TotalTokens != 15 {
		t.Fatalf("today=%+v err=%v", stats, err)
	}
}
