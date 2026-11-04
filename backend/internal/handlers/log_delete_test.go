package handlers

import (
	"context"
	"testing"
)

func TestDeleteLogsValidation(t *testing.T) {
	tooMany := make([]int, 501)
	for i := range tooMany {
		tooMany[i] = i + 1
	}
	for _, body := range []any{
		nil, map[string]any{},
		map[string]any{"ids": []int{}},
		map[string]any{"ids": []int{1, 0}},
		map[string]any{"ids": []int{-1}},
		map[string]any{"ids": []string{"1"}},
		map[string]any{"ids": []float64{1.5}},
		map[string]any{"ids": tooMany},
	} {
		status, out := securityRequest(t, DeleteLogs, 1, 1, 0, "DELETE", "/api/logs", "", body)
		if status != 400 {
			t.Fatalf("body=%v: status=%d response=%v", body, status, out)
		}
	}
	status, out := securityRequest(t, DeleteLogs, 1, 3, 1, "DELETE", "/api/logs", "", map[string]any{"ids": []int{1}})
	if status != 403 {
		t.Fatalf("common user: status=%d response=%v", status, out)
	}
}

func TestSecurityBatchLogDeletion(t *testing.T) {
	pool := securityDatabase(t)
	ctx := context.Background()
	team, _, owner, peer, foreign := securityFixture(t, pool)
	ids := make([]int, 4)
	for i, user := range []any{owner, peer, foreign, nil} {
		if err := pool.QueryRow(ctx, `INSERT INTO api_logs(user_id,request_data,response_data) VALUES($1,'{"input":"test"}','{"output":"test"}') RETURNING id`, user).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	requestIDs := append(append([]int{}, ids...), ids[0], 999999999)
	for _, tc := range []struct {
		name            string
		uid, role, team int
		status, deleted int
		remaining       int
	}{
		{"common", owner, 3, team, 403, 0, 4},
		{"teamless", owner, 2, 0, 200, 0, 4},
		{"missing identity", 0, 1, 0, 200, 0, 4},
		{"team admin", owner, 2, team, 200, 2, 2},
		{"repeated admin", owner, 2, team, 200, 0, 2},
		{"root", owner, 1, 0, 200, 2, 0},
		{"repeated root", owner, 1, 0, 200, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, out := securityRequest(t, DeleteLogs, tc.uid, tc.role, tc.team, "DELETE", "/api/logs", "", map[string]any{"ids": requestIDs})
			if status != tc.status {
				t.Fatalf("status=%d response=%v", status, out)
			}
			if status == 200 && int(out["data"].(map[string]any)["deleted_logs"].(float64)) != tc.deleted {
				t.Fatalf("response=%v", out)
			}
			var remaining int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_logs`).Scan(&remaining); err != nil || remaining != tc.remaining {
				t.Fatalf("remaining=%d err=%v", remaining, err)
			}
			if tc.name == "team admin" {
				var count int
				if err := pool.QueryRow(ctx, `SELECT count(*) FROM api_logs WHERE id = ANY($1::bigint[])`, ids[:2]).Scan(&count); err != nil || count != 0 {
					t.Fatalf("selected rows were not physically deleted: count=%d err=%v", count, err)
				}
			}
		})
	}
}
