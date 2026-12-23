package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lys1313013/llm-gateway/backend/internal/auth"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
)

func TestSecurityMalformedMutationsStopBeforeWrite(t *testing.T) {
	for _, tc := range []struct {
		handler gin.HandlerFunc
		body    string
		want    int
	}{
		{CreateAPIKey, "", 400},
		{CreateAPIKey, "{", 400},
		{CreateAPIKey, "null", 400},
		{CreateAPIKey, `{"name":42}`, 400},
		{ToggleAPIKey, "{}", 400},
		{ToggleAPIKey, `{"is_active":null}`, 400},
		{UpdateUserTeam, "{}", 400},
		{UpdateUserTeam, `{"team_id":0}`, 400},
		{UpdateUserTeam, `{"team_id":20}`, 403},
	} {
		c, w := securityContext(t, 1, 2, 10)
		c.Params = gin.Params{{Key: "user_id", Value: "2"}, {Key: "key_id", Value: "3"}}
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		tc.handler(c)
		if w.Code != tc.want || !json.Valid(w.Body.Bytes()) {
			t.Errorf("body=%q got %d %s want %d", tc.body, w.Code, w.Body.String(), tc.want)
		}
	}
}

func TestSecurityUserTeamChanges(t *testing.T) {
	pool := securityDatabase(t)
	ctx := t.Context()
	own, other, admin, peer, foreign := securityFixture(t, pool)
	if err := db.UpdateUserRole(ctx, admin, 2); err != nil {
		t.Fatal(err)
	}
	users, err := db.GetUsers(ctx, admin)
	if err != nil || len(users) != 2 {
		t.Fatal("expected only admin and peer", err)
	}
	for _, user := range users {
		if user.ID == foreign || user.PasswordHash != "" {
			t.Fatal("foreign account or credential in team member list")
		}
	}
	assign := func(id int, team any, want int) {
		t.Helper()
		c, w := securityContext(t, admin, 2, own)
		c.Params = gin.Params{{Key: "user_id", Value: strconv.Itoa(id)}}
		body, _ := json.Marshal(gin.H{"team_id": team})
		c.Request = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(string(body)))
		UpdateUserTeam(c)
		if w.Code != want {
			t.Fatalf("user=%d destination=%v status=%d want=%d: %s", id, team, w.Code, want, w.Body.String())
		}
	}
	assign(foreign, own, 403)
	assign(foreign, nil, 403)
	assign(admin, nil, 403)
	assign(peer, other, 403)
	if err := db.UpdateUserRole(ctx, peer, 2); err != nil {
		t.Fatal(err)
	}
	assign(peer, nil, 403)
	if err := db.UpdateUserRole(ctx, peer, 3); err != nil {
		t.Fatal(err)
	}
	assign(peer, nil, 200)
	assign(peer, own, 403)
	if err := db.DeleteUser(ctx, admin, foreign); err != db.ErrNotFound {
		t.Fatalf("foreign delete err=%v", err)
	}
	if err := db.UpdateUserRole(ctx, admin, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.AssignUserTeam(ctx, admin, foreign, &own); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetUserByID(ctx, foreign)
	if err != nil || got == nil || got.TeamID == nil || *got.TeamID != own {
		t.Fatal("root could not transfer user")
	}
}

func TestSecurityKeyLifecycle(t *testing.T) {
	pool := securityDatabase(t)
	ctx := t.Context()
	team, _, owner, peer, _ := securityFixture(t, pool)
	c, w := securityContext(t, owner, 3, team)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	CreateAPIKey(c)
	var result struct {
		Data struct {
			ID  int
			Key string
		}
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Data.Key == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid one-time API key response")
	}
	id := result.Data.ID
	key := result.Data.Key
	var stored *string
	if err := pool.QueryRow(ctx, `SELECT to_jsonb(k)->>'key_value' FROM api_keys k WHERE id=$1`, id).Scan(&stored); err != nil || stored != nil {
		t.Fatal("key was not stored hash-only", err)
	}
	c, w = securityContext(t, owner, 3, team)
	ListAPIKeys(c)
	if w.Code != 200 || strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "key_value") || strings.Contains(w.Body.String(), auth.HashAPIKey(key)) {
		t.Fatal("key list contains secret material or failed")
	}
	if _, err := db.ToggleAPIKey(ctx, peer, id, false); err != db.ErrNotFound {
		t.Fatal("foreign key toggle", err)
	}
	if _, err := db.UpdateAPIKeyName(ctx, peer, id, "bad"); err != db.ErrNotFound {
		t.Fatal("foreign key rename", err)
	}
	if err := db.DeleteAPIKey(ctx, peer, id); err != db.ErrNotFound {
		t.Fatal("foreign key delete", err)
	}
	r := gin.New()
	r.Use(middleware.RequireAuth())
	r.GET("/v1/models", func(c *gin.Context) {
		if c.GetInt(middleware.CtxAPIKeyID) != id || c.GetInt(middleware.CtxUserID) != owner || middleware.GetTeamID(c) == nil || *middleware.GetTeamID(c) != team {
			t.Fatal("identity mismatch")
		}
		c.Status(204)
	})
	call := func(want int) {
		t.Helper()
		req := httptest.NewRequest("GET", "/v1/models", nil)
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", key))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("authentication got %d, want %d", rec.Code, want)
		}
	}
	call(204)
	keys, err := db.GetAPIKeysByUser(ctx, owner)
	if err != nil || len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatal("missing last_used_at", err)
	}
	call(204)
	updated, err := db.ToggleAPIKey(ctx, owner, id, false)
	if err != nil || updated.LastUsedAt == nil || !keys[0].LastUsedAt.Equal(*updated.LastUsedAt) {
		t.Fatal("unexpected last_used_at write", err)
	}
	call(403)
	if err := db.DeleteAPIKey(ctx, owner, id); err != nil {
		t.Fatal(err)
	}
	call(401)
}
