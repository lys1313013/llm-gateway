// Package handlers_test runs a fully in-process E2E test: it boots the
// gateway in a goroutine against a test PostgreSQL, then hammers every
// route with httptest.
//
// Skipped if DATABASE_URL / DB_HOST is not set (or the test DB is
// unreachable) so this doesn't break plain `go test ./...` runs in
// environments without a database.
package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lys1313013/llm-gateway/backend/internal/auth"
	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/handlers"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
	"github.com/lys1313013/llm-gateway/backend/internal/quota"
)

func mustEnv(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

// requireEnv returns the value of k or skips the test if k is not set.
// Use this for anything that must never fall back to a hardcoded value
// (database host, database password). Plain mustEnv keeps safe defaults
// for non-sensitive parameters like the port or user name.
func requireEnv(t *testing.T, k string) string {
	t.Helper()
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	t.Skipf("skipping: required env var %s is not set", k)
	return ""
}

func setupRouter(t *testing.T) *gin.Engine {
	t.Helper()
	// Force a deterministic env so we don't pick up the dev .env.
	// Host + password MUST come from env — never hardcoded, since this
	// file is committed. Port / name / user have safe generic defaults.
	_ = os.Setenv("DB_HOST", requireEnv(t, "TEST_DB_HOST"))
	_ = os.Setenv("DB_PORT", mustEnv("TEST_DB_PORT", "5432"))
	_ = os.Setenv("DB_NAME", mustEnv("TEST_DB_NAME", "llm_gateway"))
	_ = os.Setenv("DB_USER", mustEnv("TEST_DB_USER", "postgres"))
	_ = os.Setenv("DB_PASSWORD", requireEnv(t, "TEST_DB_PASSWORD"))
	_ = os.Setenv("JWT_SECRET_KEY", "handler-tests-only-32-byte-secret-not-for-deployment")

	config.Load()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx := context.Background()
	// 连不上测试库才 skip；连上了但迁移/校验失败必须让测试红 —— 后者意味着
	// 迁移集本身坏了，不是环境问题。
	if err := db.Connect(ctx); err != nil {
		t.Skipf("skipping: cannot connect to test db: %v", err)
	}
	t.Cleanup(db.Close)
	// 建表不再靠 db.Init 的副作用，显式跑迁移（幂等，重复调用无副作用）。
	if err := db.Migrate(ctx, db.MigrateOptions{AppVersion: "test"}); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	if err := db.VerifySchema(ctx); err != nil {
		t.Fatalf("verify test db schema: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.CORS())
	r.Use(middleware.RequireAuth())
	registerTestRoutes(r)
	return r
}

func registerTestRoutes(r *gin.Engine) {
	// mirror the main.go wiring so tests catch handler-level regressions
	r.GET("/api/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	r.GET("/v1/models", handlers.ListModels)
	r.POST("/v1/chat/completions", handlers.ChatCompletions)
	r.POST("/v1/messages", handlers.AnthropicMessages)

	authGrp := r.Group("/api/auth")
	{
		authGrp.POST("/login", handlers.Login)
		authGrp.POST("/register", handlers.Register)
		authGrp.GET("/me", handlers.Me)
		authGrp.PUT("/change_password", handlers.ChangePassword)
		authGrp.GET("/users", handlers.ListUsers)
		authGrp.DELETE("/users/:user_id", handlers.RemoveUser)
		authGrp.GET("/api_keys", handlers.ListAPIKeys)
		authGrp.POST("/api_keys", handlers.CreateAPIKey)
		authGrp.DELETE("/api_keys/:key_id", handlers.DeleteAPIKey)
		authGrp.PUT("/api_keys/:key_id/toggle", handlers.ToggleAPIKey)
		authGrp.PUT("/api_keys/:key_id", handlers.UpdateAPIKey)
	}

	r.GET("/api/provider", handlers.ListProviders)
	r.GET("/api/provider/:id", handlers.GetProvider)
	r.POST("/api/provider", handlers.CreateProvider)
	r.PUT("/api/provider/:id", handlers.UpdateProvider)
	r.DELETE("/api/provider/:id", handlers.DeleteProvider)

	r.GET("/api/route", handlers.ListRoutes)
	r.GET("/api/route/:id", handlers.GetRoute)
	r.POST("/api/route", handlers.CreateRoute)
	r.PUT("/api/route/:id", handlers.UpdateRoute)
	r.DELETE("/api/route/:id", handlers.DeleteRoute)

	r.GET("/api/exposed_model", handlers.ListExposedModels)
	r.GET("/api/exposed_model/:id", handlers.GetExposedModel)
	r.POST("/api/exposed_model", handlers.CreateExposedModel)
	r.PUT("/api/exposed_model/:id", handlers.UpdateExposedModel)
	r.DELETE("/api/exposed_model/:id", handlers.DeleteExposedModel)
	r.PUT("/api/exposed_model/:id/test_time", handlers.UpdateExposedModelTestTime)

	r.GET("/api/team", handlers.ListTeams)
	r.GET("/api/team/:id", handlers.GetTeam)
	r.POST("/api/team", handlers.CreateTeam)
	r.PUT("/api/team/:id", handlers.UpdateTeam)
	r.DELETE("/api/team/:id", handlers.DeleteTeam)
	authGrp.PUT("/users/:user_id/team", handlers.UpdateUserTeam)

	r.GET("/api/logs", handlers.ListLogs)
	r.GET("/api/logs/:id", handlers.GetLogDetail)
	r.DELETE("/api/logs/:id", handlers.DeleteLog)
	r.DELETE("/api/logs", handlers.DeleteLogs)
	r.GET("/api/logs/today_stats", handlers.TodayStats)
	r.GET("/api/stats/daily_tokens", handlers.DailyTokenStats)
	r.GET("/api/logs/status_codes", handlers.ListStatusCodes)

	r.GET("/api/sessions", handlers.ListSessions)
	r.GET("/api/sessions/:id", handlers.GetSession)
	r.DELETE("/api/sessions/:id", handlers.DeleteSession)

	r.GET("/api/provider/presets", handlers.ListProviderPresets)
	r.GET("/api/provider/quota", handlers.ListProviderQuotas)
	r.GET("/api/provider/:id/quota", handlers.GetProviderQuota)
	r.POST("/api/provider/:id/quota/refresh", handlers.RefreshProviderQuota)
	r.PUT("/api/provider/:id/quota/openai-key", handlers.UpdateProviderOpenAIAdminKey)
	r.DELETE("/api/provider/:id/quota/openai-key", handlers.UpdateProviderOpenAIAdminKey)
	r.POST("/api/provider/test/connect", handlers.ProviderConnect)

	r.POST("/api/test/chat", handlers.TestChat)
	r.POST("/api/test/messages", handlers.TestMessages)
}

func doJSON(t *testing.T, r http.Handler, method, path string, body any, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var bodyR io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		bodyR = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, bodyR)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var parsed map[string]any
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &parsed)
	}
	return w, parsed
}

func TestHealth(t *testing.T) {
	r := setupRouter(t)
	w, _ := doJSON(t, r, "GET", "/api/healthz", nil, nil)
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestV1Models_NoAuth_401(t *testing.T) {
	r := setupRouter(t)
	w, _ := doJSON(t, r, "GET", "/v1/models", nil, nil)
	if w.Code != 401 {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestV1Models_BadKey_401(t *testing.T) {
	r := setupRouter(t)
	w, _ := doJSON(t, r, "GET", "/v1/models", nil, map[string]string{
		"Authorization": "Bearer sk-bogus",
	})
	if w.Code != 401 {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestAuth_RegisterLogin(t *testing.T) {
	r := setupRouter(t)
	suffix := time.Now().UnixNano()
	username := fmt.Sprintf("gtest_%d", suffix)

	// Register
	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	userData, _ := body["data"].(map[string]any)["user"].(map[string]any)
	userID := int(userData["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", userID)
	})
	token, _ := body["data"].(map[string]any)["token"].(string)
	if token == "" {
		t.Fatal("register: token missing")
	}

	// /me with token
	w, _ = doJSON(t, r, "GET", "/api/auth/me", nil, map[string]string{
		"Authorization": "Bearer " + token,
	})
	if w.Code != 200 {
		t.Fatalf("me: expected 200, got %d", w.Code)
	}

	// Login
	w, _ = doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 200 {
		t.Fatalf("login: expected 200, got %d", w.Code)
	}
}

func TestProviderCRUD(t *testing.T) {
	r := setupRouter(t)
	// Register a fresh user
	suffix := time.Now().UnixNano()
	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": fmt.Sprintf("gtest_p_%d", suffix),
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register: %d", w.Code)
	}
	userData, _ := body["data"].(map[string]any)["user"].(map[string]any)
	userIDP := int(userData["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", userIDP)
	})
	token, _ := body["data"].(map[string]any)["token"].(string)
	auth := map[string]string{"Authorization": "Bearer " + token}

	// Promote test user to admin so CRUD tests pass, then re-login
	// for a fresh JWT with the updated role.
	if err := db.UpdateUserRole(context.Background(), userIDP, 2); err != nil {
		t.Fatalf("promote user to admin: %v", err)
	}
	w, body = doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": userData["username"].(string),
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 200 {
		t.Fatalf("re-login after promotion: %d", w.Code)
	}
	token, _ = body["data"].(map[string]any)["token"].(string)
	auth = map[string]string{"Authorization": "Bearer " + token}

	// Create
	w, pbody := doJSON(t, r, "POST", "/api/provider", map[string]any{
		"name":                fmt.Sprintf("gtest_provider_%d", suffix),
		"openai_base_url":     "https://example.com/v1",
		"api_key":             "sk-test",
		"quota_access_token":  "synthetic-access",
		"quota_refresh_token": "synthetic-refresh",
		"remark":              "go test",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create provider: %d: %s", w.Code, w.Body.String())
	}
	pid, _ := pbody["data"].(map[string]any)["id"].(float64)
	path := fmt.Sprintf("/api/provider/%d", int(pid))
	assertRedacted := func(w *httptest.ResponseRecorder) {
		t.Helper()
		for _, secret := range []string{"sk-test", "synthetic-access", "synthetic-refresh"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("provider response exposed a credential")
			}
		}
	}
	assertRedacted(w)
	if pbody["data"].(map[string]any)["has_api_key"] != true {
		t.Fatal("missing provider key status")
	}

	// List
	w, _ = doJSON(t, r, "GET", "/api/provider", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list providers: %d", w.Code)
	}
	assertRedacted(w)

	// Get
	w, _ = doJSON(t, r, "GET", fmt.Sprintf("/api/provider/%d", int(pid)), nil, auth)
	if w.Code != 200 {
		t.Fatalf("get provider: %d", w.Code)
	}
	assertRedacted(w)
	w, _ = doJSON(t, r, "PUT", path, map[string]bool{"is_active": false}, auth)
	if w.Code != http.StatusOK {
		t.Fatalf("toggle provider: %d", w.Code)
	}
	assertRedacted(w)
	p, err := db.GetProvider(t.Context(), int(pid))
	if err != nil || p == nil || p.IsActive || p.APIKey == nil || *p.APIKey != "sk-test" ||
		p.QuotaRefreshToken == nil || *p.QuotaRefreshToken != "synthetic-refresh" {
		t.Fatal("toggle must leave stored credentials intact")
	}
	if err := db.UpdateProviderQuotaTokens(t.Context(), *p, "rotated-access", "rotated-refresh"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateProviderQuotaTokens(t.Context(), *p, "stale-access", "stale-refresh"); err != db.ErrNotFound {
		t.Fatal("stale rotation must not overwrite fresh credentials")
	}
	w, _ = doJSON(t, r, "PUT", path, map[string]any{"name": p.Name, "openai_base_url": "https://different.invalid"}, auth)
	if w.Code != http.StatusBadRequest {
		t.Fatal("destination change must not reuse an existing key")
	}

	// Update
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/provider/%d", int(pid)), map[string]any{
		"name":            fmt.Sprintf("gtest_provider_%d", suffix),
		"openai_base_url": "https://example.com/v2",
		"api_key":         "sk-test2",
		"remark":          "updated",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("update provider: %d", w.Code)
	}
	assertRedacted(w)
	p, err = db.GetProvider(t.Context(), int(pid))
	if err != nil || p == nil || p.APIKey == nil || *p.APIKey != "sk-test2" ||
		p.QuotaRefreshToken == nil || *p.QuotaRefreshToken != "rotated-refresh" {
		t.Fatal("replacement key must preserve rotated quota tokens")
	}
	w, _ = doJSON(t, r, "PUT", path, map[string]any{
		"name": p.Name, "openai_base_url": p.OpenAIBaseURL, "clear_api_key": true, "clear_quota_tokens": true,
	}, auth)
	p, err = db.GetProvider(t.Context(), int(pid))
	if w.Code != http.StatusOK || err != nil || p == nil || p.APIKey != nil || p.QuotaRefreshToken != nil || p.QuotaAccessToken != nil {
		t.Fatal("explicit clear must remove stored credentials")
	}

	// Delete
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/provider/%d", int(pid)), nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete provider: %d", w.Code)
	}
}

func TestLogs_AndStats(t *testing.T) {
	r := setupRouter(t)
	// Use any existing user (the test setup created users during prior
	// tests; create a fresh one if needed).
	suffix := time.Now().UnixNano()
	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": fmt.Sprintf("gtest_l_%d", suffix),
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register: %d", w.Code)
	}
	token, _ := body["data"].(map[string]any)["token"].(string)
	auth := map[string]string{"Authorization": "Bearer " + token}

	// Keep this as a common user: empty own-log/stat queries must still work.
	userData, _ := body["data"].(map[string]any)["user"].(map[string]any)
	logUserID := int(userData["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", logUserID)
	})

	w, _ = doJSON(t, r, "GET", "/api/logs?limit=5", nil, auth)
	if w.Code != 200 {
		t.Fatalf("logs: %d", w.Code)
	}
	w, _ = doJSON(t, r, "GET", "/api/logs/today_stats", nil, auth)
	if w.Code != 200 {
		t.Fatalf("today_stats: %d", w.Code)
	}
	w, _ = doJSON(t, r, "GET", "/api/stats/daily_tokens", nil, auth)
	if w.Code != 200 {
		t.Fatalf("daily_tokens: %d", w.Code)
	}
}

// TestSessions_Smoke exercises the new session endpoints end-to-end:
//  1. seed three logs with two distinct session IDs and one without
//  2. GET /api/sessions?q=... filters by prefix
//  3. GET /api/sessions/:id returns meta + logs in ASC order
//  4. GET /api/sessions (no filter) returns at least 2 rows
func TestSessions_Smoke(t *testing.T) {
	r := setupRouter(t)
	suffix := time.Now().UnixNano()
	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": fmt.Sprintf("gtest_sess_%d", suffix),
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register: %d", w.Code)
	}
	token, _ := body["data"].(map[string]any)["token"].(string)
	auth := map[string]string{"Authorization": "Bearer " + token}

	// Exercise sessions with the common user who owns the seeded logs.
	userData, _ := body["data"].(map[string]any)["user"].(map[string]any)
	sessUserID := int(userData["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", sessUserID)
	})

	sessA := fmt.Sprintf("sess-A-%d", suffix)
	sessB := fmt.Sprintf("sess-B-%d", suffix)
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM api_logs WHERE session_id IN ($1, $2)", sessA, sessB)
	})

	ctx := context.Background()

	// Three logs for sessA, two for sessB, one with NULL session_id.
	for i := 0; i < 3; i++ {
		if err := db.InsertLog(ctx, db.InsertLogInput{
			UserID:           &sessUserID,
			Model:            strPtrLocal("gpt-4o-mini"),
			IsStream:         false,
			StatusCode:       200,
			ProcessingTimeMs: 100 + i,
			PromptTokens:     intPtrLocal(10 + i),
			CompletionTokens: intPtrLocal(20 + i),
			TotalTokens:      intPtrLocal(30 + 2*i),
			Protocol:         strPtrLocal("openai"),
			SessionID:        strPtrOrNilLocal(sessA),
		}); err != nil {
			t.Fatalf("insert sessA[%d]: %v", i, err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := db.InsertLog(ctx, db.InsertLogInput{
			UserID:           &sessUserID,
			Model:            strPtrLocal("claude-haiku-4-5"),
			IsStream:         true,
			StatusCode:       200,
			ProcessingTimeMs: 200 + i,
			PromptTokens:     intPtrLocal(5),
			CompletionTokens: intPtrLocal(10),
			TotalTokens:      intPtrLocal(15),
			Protocol:         strPtrLocal("anthropic"),
			SessionID:        strPtrOrNilLocal(sessB),
		}); err != nil {
			t.Fatalf("insert sessB[%d]: %v", i, err)
		}
	}
	// No session — should not appear in the list
	if err := db.InsertLog(ctx, db.InsertLogInput{
		UserID:     &sessUserID,
		Model:      strPtrLocal("gpt-4o-mini"),
		IsStream:   false,
		StatusCode: 200,
		Protocol:   strPtrLocal("openai"),
	}); err != nil {
		t.Fatalf("insert nosess: %v", err)
	}

	// 1. List with q=sess-A filter
	w, lbody := doJSON(t, r, "GET", "/api/sessions?q=sess-A-"+fmt.Sprint(suffix), nil, auth)
	if w.Code != 200 {
		t.Fatalf("list sessions: %d: %s", w.Code, w.Body.String())
	}
	data, _ := lbody["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("expected 1 session for sessA, got %d", len(data))
	}
	row := data[0].(map[string]any)
	if row["session_id"] != sessA {
		t.Fatalf("sessA row id mismatch: %v", row["session_id"])
	}
	if int(row["request_count"].(float64)) != 3 {
		t.Fatalf("sessA request_count: want 3, got %v", row["request_count"])
	}
	if int(row["total_tokens"].(float64)) != 30+32+34 {
		t.Fatalf("sessA total_tokens: want 96, got %v", row["total_tokens"])
	}
	models, _ := row["models"].([]any)
	if len(models) != 1 || models[0] != "gpt-4o-mini" {
		t.Fatalf("sessA models: want [gpt-4o-mini], got %v", models)
	}

	// 2. List all sessions — should include at least sessA and sessB
	w, lbody = doJSON(t, r, "GET", "/api/sessions?limit=100", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list all sessions: %d", w.Code)
	}
	all, _ := lbody["data"].([]any)
	foundA, foundB := false, false
	for _, r := range all {
		m := r.(map[string]any)
		if m["session_id"] == sessA {
			foundA = true
		}
		if m["session_id"] == sessB {
			foundB = true
		}
	}
	if !foundA || !foundB {
		t.Fatalf("expected both sessA and sessB in list, got foundA=%v foundB=%v", foundA, foundB)
	}

	// 3. Detail: sessA
	w, dbody := doJSON(t, r, "GET", "/api/sessions/"+sessA, nil, auth)
	if w.Code != 200 {
		t.Fatalf("get sessA: %d: %s", w.Code, w.Body.String())
	}
	logs, _ := dbody["data"].([]any)
	if len(logs) != 3 {
		t.Fatalf("sessA logs: want 3, got %d", len(logs))
	}
	// Confirm ASC by id
	firstID := int(logs[0].(map[string]any)["id"].(float64))
	lastID := int(logs[len(logs)-1].(map[string]any)["id"].(float64))
	if firstID >= lastID {
		t.Fatalf("logs not in ASC order: %d >= %d", firstID, lastID)
	}
	meta, _ := dbody["meta"].(map[string]any)
	if int(meta["request_count"].(float64)) != 3 {
		t.Fatalf("sessA meta request_count: %v", meta["request_count"])
	}

	// 4. Detail: nonexistent session
	w, _ = doJSON(t, r, "GET", "/api/sessions/does-not-exist-"+fmt.Sprint(suffix), nil, auth)
	if w.Code != 404 {
		t.Fatalf("expected 404 for missing session, got %d", w.Code)
	}
}

// local helpers — kept private to the test file so they don't pollute the
// proxy/db package. Mirror the strPtr/intPtr/strPtrOrNil helpers used by
// the production InsertLogInput call sites.
func strPtrLocal(s string) *string { return &s }
func strPtrOrNilLocal(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func intPtrLocal(n int) *int { return &n }

// TestConcurrentLoad fires N parallel /api/logs requests to demonstrate
// that the Go server handles concurrency cleanly.
func TestConcurrentLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in -short mode")
	}
	r := setupRouter(t)
	suffix := time.Now().UnixNano()
	_, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": fmt.Sprintf("gtest_load_%d", suffix),
		"password": "test_pw_1234",
	}, nil)
	token, _ := body["data"].(map[string]any)["token"].(string)
	auth := map[string]string{"Authorization": "Bearer " + token}

	// Exercise concurrent reads with a valid common-user login.
	userData, _ := body["data"].(map[string]any)["user"].(map[string]any)
	loadUserID := int(userData["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", loadUserID)
	})

	const (
		concurrency = 50
		perWorker   = 20
	)
	var (
		wg      sync.WaitGroup
		success int64
		fail    int64
	)
	start := time.Now()
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				w, _ := doJSON(t, r, "GET", "/api/logs?limit=10", nil, auth)
				if w.Code == 200 {
					atomic.AddInt64(&success, 1)
				} else {
					atomic.AddInt64(&fail, 1)
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	total := int64(concurrency * perWorker)
	rps := float64(total) / elapsed.Seconds()
	t.Logf("concurrent load: %d requests in %s (%.0f rps) — %d success / %d fail",
		total, elapsed, rps, success, fail)
	if fail > 0 {
		t.Fatalf("expected zero failures, got %d", fail)
	}
}

// ---------------------------------------------------------------------------
// Helper: register, promote to admin, re-login, return auth header
// ---------------------------------------------------------------------------

func registerAndPromote(t *testing.T, r http.Handler, prefix string) map[string]string {
	t.Helper()
	return registerPromote(t, r, prefix, true)
}

func TestProviderOpenAIAdminKey(t *testing.T) {
	r := setupRouter(t)
	quota.InitGlobal(quota.NewFetcher())
	ctx := t.Context()
	root, err := db.CreateUser(ctx, fmt.Sprintf("gtest_openai_root_%d", time.Now().UnixNano()), "unused-test-hash", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", root.ID) })
	token, err := auth.GenerateJWT(root)
	if err != nil {
		t.Fatal(err)
	}
	rootAuth := map[string]string{"Authorization": "Bearer " + token}
	adminAuth := registerPromote(t, r, "gtest_openai_admin", false)
	base, modelKey := "https://api.openai.com/v1", "model-test-key"
	provider, err := db.CreateProvider(ctx, db.CreateProviderInput{
		Name: fmt.Sprintf("gtest_openai_%d", time.Now().UnixNano()), OpenAIBaseURL: &base, APIKey: &modelKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DeleteProvider(context.Background(), provider.ID) })
	path := fmt.Sprintf("/api/provider/%d", provider.ID)
	keyPath := path + "/quota/openai-key"
	const secret = "synthetic-openai-admin-key"
	payload := map[string]string{"admin_api_key": secret}

	if w, _ := doJSON(t, r, http.MethodPut, keyPath, payload, adminAuth); w.Code != http.StatusForbidden {
		t.Fatalf("non-root update returned %d", w.Code)
	}
	if w, _ := doJSON(t, r, http.MethodPut, keyPath, payload, rootAuth); w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("key update returned %d or echoed the credential", w.Code)
	}
	for _, route := range []string{path, "/api/provider", "/api/provider/quota"} {
		w, _ := doJSON(t, r, http.MethodGet, route, nil, rootAuth)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("%s returned %d or echoed the credential", route, w.Code)
		}
	}
	stored, err := db.GetProvider(ctx, provider.ID)
	if err != nil || stored == nil || !quota.HasConfig(*stored) || *stored.OpenAIAdminAPIKey != secret || *stored.APIKey != modelKey {
		t.Fatal("the billing key and model key were not stored separately")
	}

	if w, _ := doJSON(t, r, http.MethodDelete, keyPath, nil, rootAuth); w.Code != http.StatusOK {
		t.Fatalf("key removal returned %d", w.Code)
	}
	stored, err = db.GetProvider(ctx, provider.ID)
	if err != nil || stored == nil || stored.OpenAIAdminAPIKey != nil || quota.HasConfig(*stored) || *stored.APIKey != modelKey {
		t.Fatal("clearing the billing key must preserve the model key")
	}
}

// registerPromote is registerAndPromote with control over team assignment.
// withTeam=false 造出一个「无团队管理员」，用来验证无豁免规则。
func registerPromote(t *testing.T, r http.Handler, prefix string, withTeam bool) map[string]string {
	t.Helper()
	suffix := time.Now().UnixNano()
	username := fmt.Sprintf("%s_%d", prefix, suffix)

	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("%s register: %d", prefix, w.Code)
	}

	user, _ := body["data"].(map[string]any)["user"].(map[string]any)
	userID := int(user["id"].(float64))
	if err := db.UpdateUserRole(context.Background(), userID, 2); err != nil {
		t.Fatalf("%s promote: %v", prefix, err)
	}

	// Clean up test user (and cascading api_keys) when the test finishes.
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", userID)
	})

	if withTeam {
		// exposed_model / model_route 都必须归属团队，而管理接口对非 root 又强制
		// 写自己团队 —— 没有团队的测试用户一条记录都建不出来。团队必须在重新
		// 登录之前挂好，否则 JWT 里的 team_id 是空的。
		team, err := db.CreateTeam(context.Background(), db.CreateTeamInput{
			Name: fmt.Sprintf("%s_team_%d", prefix, suffix),
		})
		if err != nil {
			t.Fatalf("%s create team: %v", prefix, err)
		}
		if err := db.UpdateUserTeam(context.Background(), userID, &team.ID); err != nil {
			t.Fatalf("%s assign team: %v", prefix, err)
		}
		// 后注册的 cleanup 先执行：这里必须先清掉团队名下的模型/路由，
		// 再删团队，否则 RESTRICT 外键会拒绝（而 cleanup 的报错是无声的）。
		t.Cleanup(func() {
			ctx := context.Background()
			db.Pool.Exec(ctx, "DELETE FROM model_route WHERE team_id = $1", team.ID)
			db.Pool.Exec(ctx, "DELETE FROM exposed_model WHERE team_id = $1", team.ID)
			db.Pool.Exec(ctx, "DELETE FROM team WHERE id = $1", team.ID)
		})
	}

	w, body = doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 200 {
		t.Fatalf("%s re-login: %d", prefix, w.Code)
	}

	token, _ := body["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + token}
}

// ---------------------------------------------------------------------------
// Route CRUD
// ---------------------------------------------------------------------------

func TestRouteCRUD(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_route")

	// Need a provider first (route references provider_id)
	w, pbody := doJSON(t, r, "POST", "/api/provider", map[string]any{
		"name":            fmt.Sprintf("gtest_route_prov_%d", time.Now().UnixNano()),
		"openai_base_url": "https://example.com/v1",
		"api_key":         "sk-test",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create provider for route test: %d: %s", w.Code, w.Body.String())
	}
	pid := int(pbody["data"].(map[string]any)["id"].(float64))

	// Create —— team_id 故意指向别人的团队：非 root 必须被强制写回自己团队
	otherTeam, err := db.CreateTeam(context.Background(), db.CreateTeamInput{
		Name: fmt.Sprintf("gtest_route_other_%d", time.Now().UnixNano()),
	})
	if err != nil {
		t.Fatalf("create other team: %v", err)
	}
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM team WHERE id = $1", otherTeam.ID)
	})

	w, rbody := doJSON(t, r, "POST", "/api/route", map[string]any{
		"model_pattern": "gpt-4o-route-test",
		"route_type":    "openai",
		"provider_id":   pid,
		"target_model":  "gpt-4o",
		"timeout":       30,
		"priority":      1,
		"is_active":     true,
		"team_id":       otherTeam.ID,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create route: %d: %s", w.Code, w.Body.String())
	}
	routeData := rbody["data"].(map[string]any)
	rid := int(routeData["id"].(float64))
	if got := int(routeData["team_id"].(float64)); got == otherTeam.ID || got == 0 {
		t.Fatalf("non-root admin must be forced into its own team, got team_id=%d (other=%d)", got, otherTeam.ID)
	}

	// List
	w, _ = doJSON(t, r, "GET", "/api/route", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list routes: %d: %s", w.Code, w.Body.String())
	}

	// Get
	w, _ = doJSON(t, r, "GET", fmt.Sprintf("/api/route/%d", rid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("get route: %d", w.Code)
	}

	// Update
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/route/%d", rid), map[string]any{
		"model_pattern": "gpt-4o-route-test-updated",
		"route_type":    "openai",
		"provider_id":   pid,
		"target_model":  "gpt-4o-mini",
		"timeout":       60,
		"priority":      2,
		"is_active":     true,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("update route: %d", w.Code)
	}

	// Delete
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/route/%d", rid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete route: %d", w.Code)
	}

	// Cleanup provider
	_, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/provider/%d", pid), nil, auth)
}

// ---------------------------------------------------------------------------
// Exposed Model CRUD
// ---------------------------------------------------------------------------

func TestExposedModelCRUD(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_model")
	modelName := fmt.Sprintf("gtest-exposed-%d", time.Now().UnixNano())

	// Create —— 不带 team_id：非 root 强制写自己团队
	w, mbody := doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id":  modelName,
		"owned_by":  "gtest-org",
		"is_active": true,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create model: %d: %s", w.Code, w.Body.String())
	}
	created := mbody["data"].(map[string]any)
	mid := int(created["id"].(float64))
	myTeam := int(created["team_id"].(float64))
	if myTeam == 0 {
		t.Fatalf("model must be assigned to the creator's team, got team_id=%v", created["team_id"])
	}

	// 同团队重复 → 409
	w, _ = doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": modelName,
		"owned_by": "gtest-org",
	}, auth)
	if w.Code != 409 {
		t.Fatalf("duplicate in same team: expected 409, got %d: %s", w.Code, w.Body.String())
	}

	// List
	w, _ = doJSON(t, r, "GET", "/api/exposed_model", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list models: %d", w.Code)
	}

	// Get
	w, _ = doJSON(t, r, "GET", fmt.Sprintf("/api/exposed_model/%d", mid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("get model: %d", w.Code)
	}

	// 只发 is_active 的部分更新不能清空其余字段（前端切开关走的就是这条路径）
	w, pbody := doJSON(t, r, "PUT", fmt.Sprintf("/api/exposed_model/%d", mid), map[string]any{
		"is_active": false,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("partial update: %d: %s", w.Code, w.Body.String())
	}
	after := pbody["data"].(map[string]any)
	if after["model_id"] != modelName {
		t.Fatalf("partial update wiped model_id: got %v, want %s", after["model_id"], modelName)
	}
	if got := int(after["team_id"].(float64)); got != myTeam {
		t.Fatalf("partial update changed team_id: got %d, want %d", got, myTeam)
	}
	if after["is_active"] != false {
		t.Fatalf("partial update did not apply is_active: got %v", after["is_active"])
	}

	// Update
	updatedName := fmt.Sprintf("gtest-exposed-upd-%d", time.Now().UnixNano())
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/exposed_model/%d", mid), map[string]any{
		"model_id":  updatedName,
		"owned_by":  "gtest-org-v2",
		"is_active": true,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("update model: %d: %s", w.Code, w.Body.String())
	}

	// Update test_time
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/exposed_model/%d/test_time", mid), map[string]any{
		"protocol": "openai",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("update model test_time: %d", w.Code)
	}

	// Delete
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/exposed_model/%d", mid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete model: %d", w.Code)
	}
}

// ---------------------------------------------------------------------------
// Multi-tenant isolation
// ---------------------------------------------------------------------------

// 同名模型被两个团队各自登记、且互相读不到改不了 —— 这是 (model_id, team_id)
// 复合唯一 + 行级团队校验要保证的核心语义。
func TestExposedModelTeamIsolation(t *testing.T) {
	r := setupRouter(t)
	authA := registerAndPromote(t, r, "gtest_iso_a")
	authB := registerAndPromote(t, r, "gtest_iso_b")

	modelName := fmt.Sprintf("gtest-iso-%d", time.Now().UnixNano())

	w, abody := doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": modelName,
		"owned_by": "gtest",
	}, authA)
	if w.Code != 200 {
		t.Fatalf("team A create: %d: %s", w.Code, w.Body.String())
	}
	aData := abody["data"].(map[string]any)
	aID := int(aData["id"].(float64))
	aTeam := int(aData["team_id"].(float64))

	// 团队 B 注册同名模型必须成功（全局唯一已经取消）
	w, bbody := doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": modelName,
		"owned_by": "gtest",
	}, authB)
	if w.Code != 200 {
		t.Fatalf("team B must be able to register the same model_id: %d: %s", w.Code, w.Body.String())
	}
	bData := bbody["data"].(map[string]any)
	bTeam := int(bData["team_id"].(float64))
	if aTeam == bTeam {
		t.Fatalf("expected two distinct teams, both got %d", aTeam)
	}

	// B 对 A 的记录：读、改、删、写测试时间全部 403
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", fmt.Sprintf("/api/exposed_model/%d", aID), nil},
		{"PUT", fmt.Sprintf("/api/exposed_model/%d", aID), map[string]any{"owned_by": "hijacked"}},
		{"DELETE", fmt.Sprintf("/api/exposed_model/%d", aID), nil},
		{"PUT", fmt.Sprintf("/api/exposed_model/%d/test_time", aID), map[string]any{"protocol": "openai"}},
	} {
		w, _ = doJSON(t, r, tc.method, tc.path, tc.body, authB)
		if w.Code != 403 {
			t.Fatalf("cross-team %s %s: expected 403, got %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 列表各自只看到自己的那条
	w, listA := doJSON(t, r, "GET", "/api/exposed_model", nil, authA)
	if w.Code != 200 {
		t.Fatalf("list A: %d", w.Code)
	}
	if n := len(listA["data"].([]any)); n != 1 {
		t.Fatalf("team A should see exactly its own model, got %d rows", n)
	}
}

// 无团队用户一律拒绝：列表为空、建不了记录。
func TestTeamlessUserDenied(t *testing.T) {
	r := setupRouter(t)
	auth := registerPromote(t, r, "gtest_noteam", false)

	w, body := doJSON(t, r, "GET", "/api/exposed_model", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list: %d", w.Code)
	}
	if n := len(body["data"].([]any)); n != 0 {
		t.Fatalf("teamless user must see no models, got %d", n)
	}

	w, _ = doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": fmt.Sprintf("gtest-noteam-%d", time.Now().UnixNano()),
	}, auth)
	if w.Code != 403 {
		t.Fatalf("teamless create: expected 403, got %d: %s", w.Code, w.Body.String())
	}

	w, _ = doJSON(t, r, "POST", "/api/route", map[string]any{
		"model_pattern": "gtest-noteam-*",
		"route_type":    "openai",
	}, auth)
	if w.Code != 403 {
		t.Fatalf("teamless create route: expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

// /v1 的转发前授权闸门：模型必须在本团队清单里，否则 403（而不是 404 ——
// 先授权再路由，错误码不该泄漏上游有没有配这条路由）。
func TestV1ModelAccessGate(t *testing.T) {
	r := setupRouter(t)

	mintKey := func(auth map[string]string, name string) map[string]string {
		w, body := doJSON(t, r, "POST", "/api/auth/api_keys", map[string]string{"name": name}, auth)
		if w.Code != 200 && w.Code != 201 {
			t.Fatalf("create api key %s: %d: %s", name, w.Code, w.Body.String())
		}
		data := body["data"].(map[string]any)
		key, _ := data["key"].(string)
		kid := int(data["id"].(float64))
		t.Cleanup(func() {
			doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/api_keys/%d", kid), nil, auth)
		})
		return map[string]string{"Authorization": "Bearer " + key}
	}

	chatBody := map[string]any{
		"model":    "gtest-gate-anything",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}

	// 无团队用户：列表为空，调用一律 403
	teamless := mintKey(registerPromote(t, r, "gtest_v1_noteam", false), "gate-noteam")
	w, body := doJSON(t, r, "GET", "/v1/models", nil, teamless)
	if w.Code != 200 {
		t.Fatalf("teamless /v1/models: %d", w.Code)
	}
	if n := len(body["data"].([]any)); n != 0 {
		t.Fatalf("teamless user must see an empty model list, got %d", n)
	}
	w, _ = doJSON(t, r, "POST", "/v1/chat/completions", chatBody, teamless)
	if w.Code != 403 {
		t.Fatalf("teamless /v1 call: expected 403, got %d: %s", w.Code, w.Body.String())
	}

	// 有团队但模型未暴露 → 403
	auth := registerAndPromote(t, r, "gtest_v1_gate")
	key := mintKey(auth, "gate-member")
	w, _ = doJSON(t, r, "POST", "/v1/chat/completions", chatBody, key)
	if w.Code != 403 {
		t.Fatalf("unexposed model: expected 403, got %d: %s", w.Code, w.Body.String())
	}

	// 暴露之后闸门放行，但没配路由 → 404（证明闸门跑在路由匹配之前）
	modelName := fmt.Sprintf("gtest-gate-exposed-%d", time.Now().UnixNano())
	w, _ = doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": modelName,
		"owned_by": "gtest",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("expose model: %d: %s", w.Code, w.Body.String())
	}
	w, _ = doJSON(t, r, "POST", "/v1/chat/completions", map[string]any{
		"model":    modelName,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, key)
	if w.Code != 404 {
		t.Fatalf("exposed model without a route: expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

// 删除仍被引用的团队必须给可读的 409，而不是裸的 PG 外键报错。
func TestDeleteTeamWithResources(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_teamdel")

	w, mbody := doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id": fmt.Sprintf("gtest-teamdel-%d", time.Now().UnixNano()),
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create model: %d: %s", w.Code, w.Body.String())
	}
	teamID := int(mbody["data"].(map[string]any)["team_id"].(float64))

	// 删团队需要 root；用 DB 直接把测试用户提成 root 再造一个新 token 太重，
	// 这里直接验证 handler 的预检逻辑 —— 先建一个 root 用户。
	rootAuth := registerRoot(t, r, "gtest_teamdel_root")
	w, body := doJSON(t, r, "DELETE", fmt.Sprintf("/api/team/%d", teamID), nil, rootAuth)
	if w.Code != 409 {
		t.Fatalf("delete team with models: expected 409, got %d: %s", w.Code, w.Body.String())
	}
	if msg, _ := body["message"].(string); !strings.Contains(msg, "1 个模型") {
		t.Fatalf("expected a readable message mentioning the model count, got %q", msg)
	}
}

// registerRoot 与 registerPromote 同理，但把用户提成 root（role=1）。
func registerRoot(t *testing.T, r http.Handler, prefix string) map[string]string {
	t.Helper()
	suffix := time.Now().UnixNano()
	username := fmt.Sprintf("%s_%d", prefix, suffix)

	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("%s register: %d", prefix, w.Code)
	}
	user, _ := body["data"].(map[string]any)["user"].(map[string]any)
	userID := int(user["id"].(float64))
	if err := db.UpdateUserRole(context.Background(), userID, 1); err != nil {
		t.Fatalf("%s promote root: %v", prefix, err)
	}
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", userID)
	})

	w, body = doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 200 {
		t.Fatalf("%s re-login: %d", prefix, w.Code)
	}
	token, _ := body["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + token}
}

// ---------------------------------------------------------------------------
// API Key CRUD
// ---------------------------------------------------------------------------

func TestAPIKeyCRUD(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_apikey")

	// Create
	w, abody := doJSON(t, r, "POST", "/api/auth/api_keys", map[string]string{
		"name": "test-key-1",
	}, auth)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("create api key: %d: %s", w.Code, w.Body.String())
	}
	keyData, _ := abody["data"].(map[string]any)
	if keyData["key"] == nil || keyData["key"] == "" {
		t.Fatal("api key value missing in create response")
	}
	kid := int(keyData["id"].(float64))

	// List
	w, lbody := doJSON(t, r, "GET", "/api/auth/api_keys", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list api keys: %d", w.Code)
	}
	keys, _ := lbody["data"].([]any)
	if len(keys) == 0 {
		t.Fatal("expected at least one api key")
	}

	// Toggle (disable)
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/auth/api_keys/%d/toggle", kid), map[string]any{
		"is_active": false,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("toggle api key: %d", w.Code)
	}

	// Rename
	w, _ = doJSON(t, r, "PUT", fmt.Sprintf("/api/auth/api_keys/%d", kid), map[string]string{
		"name": "renamed-key",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("rename api key: %d", w.Code)
	}

	// Delete
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/api_keys/%d", kid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete api key: %d", w.Code)
	}
}

// ---------------------------------------------------------------------------
// User management
// ---------------------------------------------------------------------------

func TestUserManagement(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_usermgmt")

	meW, meBody := doJSON(t, r, "GET", "/api/auth/me", nil, auth)
	if meW.Code != 200 {
		t.Fatalf("me: %d", meW.Code)
	}
	myTeam := int(meBody["data"].(map[string]any)["team_id"].(float64))

	// ListUsers —— role=2 只看到本团队成员，所以至少要能看到自己
	w, lbody := doJSON(t, r, "GET", "/api/auth/users", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list users: %d", w.Code)
	}
	users, _ := lbody["data"].([]any)
	if len(users) == 0 {
		t.Fatal("expected at least one user")
	}

	// RemoveUser — create a disposable user, then delete
	disposable := fmt.Sprintf("gtest_todelete_%d", time.Now().UnixNano())
	w, dbody := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": disposable,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register disposable: %d", w.Code)
	}
	duid := int(dbody["data"].(map[string]any)["user"].(map[string]any)["id"].(float64))

	// 待删用户必须落在同一团队：role=2 只能删本团队成员，新注册用户默认无团队
	if err := db.UpdateUserTeam(context.Background(), duid, &myTeam); err != nil {
		t.Fatalf("assign disposable user to the admin's team: %v", err)
	}

	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/users/%d", duid), nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete user: %d: %s", w.Code, w.Body.String())
	}

	// Cannot self-delete: verify the admin can't delete themselves
	myID := int(meBody["data"].(map[string]any)["id"].(float64))
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/users/%d", myID), nil, auth)
	if w.Code != 400 {
		t.Fatalf("self-delete: expected 400, got %d", w.Code)
	}
}

func TestChangePassword(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_pw")
	meW, meBody := doJSON(t, r, "GET", "/api/auth/me", nil, auth)
	if meW.Code != 200 {
		t.Fatalf("me before password change: %d", meW.Code)
	}
	username := meBody["data"].(map[string]any)["username"].(string)
	w, _ := doJSON(t, r, "PUT", "/api/auth/change_password", map[string]string{
		"old_password": "test_pw_1234", "new_password": "new_pw_5678",
	}, auth)
	if w.Code != 200 {
		t.Fatalf("change password: %d: %s", w.Code, w.Body.String())
	}
	w, _ = doJSON(t, r, "GET", "/api/auth/me", nil, auth)
	if w.Code != 401 {
		t.Fatalf("old token after password change: want 401, got %d", w.Code)
	}
	w, _ = doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": username, "password": "test_pw_1234",
	}, nil)
	if w.Code != 401 {
		t.Fatalf("old password: want 401, got %d", w.Code)
	}
	w, body := doJSON(t, r, "POST", "/api/auth/login", map[string]string{
		"username": username, "password": "new_pw_5678",
	}, nil)
	if w.Code != 200 {
		t.Fatalf("login with new password: %d: %s", w.Code, w.Body.String())
	}
	token := body["data"].(map[string]any)["token"].(string)
	w, _ = doJSON(t, r, "GET", "/api/auth/me", nil, map[string]string{"Authorization": "Bearer " + token})
	if w.Code != 200 {
		t.Fatalf("new token: want 200, got %d", w.Code)
	}
}

// ---------------------------------------------------------------------------
// Permission denial tests — common user cannot write
// ---------------------------------------------------------------------------

func registerCommon(t *testing.T, r http.Handler) map[string]string {
	t.Helper()
	suffix := time.Now().UnixNano()
	username := fmt.Sprintf("gtest_common_%d", suffix)

	w, body := doJSON(t, r, "POST", "/api/auth/register", map[string]string{
		"username": username,
		"password": "test_pw_1234",
	}, nil)
	if w.Code != 201 {
		t.Fatalf("register common: %d", w.Code)
	}
	user, _ := body["data"].(map[string]any)["user"].(map[string]any)
	userID := int(user["id"].(float64))
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", userID)
	})
	token, _ := body["data"].(map[string]any)["token"].(string)
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestCommonUserCannotWrite(t *testing.T) {
	r := setupRouter(t)
	auth := registerCommon(t, r)

	tests := []struct {
		method string
		path   string
		body   map[string]any
	}{
		{"POST", "/api/provider", map[string]any{"name": "x", "openai_base_url": "http://x", "api_key": "sk-x"}},
		{"PUT", "/api/provider/99999", map[string]any{"name": "x"}},
		{"DELETE", "/api/provider/99999", nil},
		{"POST", "/api/route", map[string]any{"model_pattern": "x", "route_type": "openai"}},
		{"PUT", "/api/route/99999", map[string]any{"model_pattern": "x", "route_type": "openai"}},
		{"DELETE", "/api/route/99999", nil},
		{"POST", "/api/exposed_model", map[string]any{"model_id": "x"}},
		{"PUT", "/api/exposed_model/99999", map[string]any{"model_id": "x"}},
		{"DELETE", "/api/exposed_model/99999", nil},
		{"GET", "/api/auth/users", nil},
		{"DELETE", "/api/auth/users/99999", nil},
	}

	for _, tc := range tests {
		w, _ := doJSON(t, r, tc.method, tc.path, tc.body, auth)
		if w.Code != 403 {
			t.Errorf("%s %s: expected 403, got %d", tc.method, tc.path, w.Code)
		}
	}
}

// ---------------------------------------------------------------------------
// Log detail and delete
// ---------------------------------------------------------------------------

func TestLogDetailAndDelete(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_logdetail")
	meW, me := doJSON(t, r, "GET", "/api/auth/me", nil, auth)
	if meW.Code != 200 {
		t.Fatalf("me: %d", meW.Code)
	}
	userID := int(me["data"].(map[string]any)["id"].(float64))

	// Older Responses logs saved the original hit count in usage_data only.
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	model := fmt.Sprintf("gtest-model-%d", suffix)
	zero := 0
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM api_logs WHERE model = $1", model)
	})
	if err := db.InsertLog(ctx, db.InsertLogInput{
		UserID:               &userID,
		Model:                &model,
		IsStream:             false,
		StatusCode:           200,
		ProcessingTimeMs:     42,
		Protocol:             strPtrLocal("responses"),
		CacheReadInputTokens: &zero,
		UsageData:            []byte(`{"input_tokens":1536,"input_tokens_details":{"cached_tokens":1024},"output_tokens":8}`),
	}); err != nil {
		t.Fatalf("insert test log: %v", err)
	}

	// List logs to find the inserted one
	w, lbody := doJSON(t, r, "GET", "/api/logs?limit=1&model="+model, nil, auth)
	if w.Code != 200 {
		t.Fatalf("list logs: %d: %s", w.Code, w.Body.String())
	}
	logs, _ := lbody["data"].([]any)
	if len(logs) == 0 {
		t.Fatal("expected at least one log")
	}
	logID := int(logs[0].(map[string]any)["id"].(float64))
	if cached := logs[0].(map[string]any)["cache_read_input_tokens"]; cached != float64(1024) {
		t.Fatalf("list cached tokens = %v, want 1024", cached)
	}

	// Get detail
	w, detail := doJSON(t, r, "GET", fmt.Sprintf("/api/logs/%d", logID), nil, auth)
	if w.Code != 200 {
		t.Fatalf("get log detail: %d", w.Code)
	}
	if cached := detail["data"].(map[string]any)["cache_read_input_tokens"]; cached != float64(1024) {
		t.Fatalf("detail cached tokens = %v, want 1024", cached)
	}

	// Delete
	w, _ = doJSON(t, r, "DELETE", fmt.Sprintf("/api/logs/%d", logID), nil, auth)
	if w.Code != 200 && w.Code != 404 {
		t.Fatalf("delete log: %d: %s", w.Code, w.Body.String())
	}
}

// ---------------------------------------------------------------------------
// Session delete
// ---------------------------------------------------------------------------

func TestSessionDelete(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_sessdel")
	meW, me := doJSON(t, r, "GET", "/api/auth/me", nil, auth)
	if meW.Code != 200 {
		t.Fatalf("me: %d", meW.Code)
	}
	userID := int(me["data"].(map[string]any)["id"].(float64))

	sessionID := fmt.Sprintf("sess-del-%d", time.Now().UnixNano())
	ctx := context.Background()
	t.Cleanup(func() {
		db.Pool.Exec(context.Background(), "DELETE FROM api_logs WHERE session_id = $1", sessionID)
	})

	// Insert a few logs with a session_id
	for i := 0; i < 3; i++ {
		if err := db.InsertLog(ctx, db.InsertLogInput{
			UserID:           &userID,
			Model:            strPtrLocal("gpt-4o-mini"),
			IsStream:         false,
			StatusCode:       200,
			ProcessingTimeMs: 100,
			Protocol:         strPtrLocal("openai"),
			SessionID:        strPtrOrNilLocal(sessionID),
		}); err != nil {
			t.Fatalf("insert session log: %v", err)
		}
	}

	// Delete the session
	w, _ := doJSON(t, r, "DELETE", "/api/sessions/"+sessionID, nil, auth)
	if w.Code != 200 {
		t.Fatalf("delete session: %d: %s", w.Code, w.Body.String())
	}

	// Verify session is gone
	w, _ = doJSON(t, r, "GET", "/api/sessions/"+sessionID, nil, auth)
	if w.Code != 404 {
		t.Fatalf("expected 404 after delete, got %d", w.Code)
	}
}

// ---------------------------------------------------------------------------
// Provider presets and quota endpoints
// ---------------------------------------------------------------------------

func TestProviderPresets(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_presets")

	w, _ := doJSON(t, r, "GET", "/api/provider/presets", nil, auth)
	if w.Code != 200 {
		t.Fatalf("list presets: %d", w.Code)
	}
}

func TestProviderQuotaEndpoints(t *testing.T) {
	r := setupRouter(t)
	quota.InitGlobal(quota.NewFetcher())
	admin := registerAndPromote(t, r, "gtest_quota")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer quota-fixture" {
			t.Error("missing provider credential")
		}
		fmt.Fprint(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.34"}]}`)
	}))
	defer mock.Close()
	payload := map[string]any{"name": fmt.Sprintf("quota_test_%d", time.Now().UnixNano()), "api_key": "quota-fixture", "quota_url": mock.URL, "quota_format": "deepseek"}
	w, result := doJSON(t, r, "POST", "/api/provider", payload, admin)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	path := fmt.Sprintf("/api/provider/%.0f", result["data"].(map[string]any)["id"])
	defer doJSON(t, r, "DELETE", path, nil, admin)
	for _, tc := range []struct {
		method, url string
		want        int
	}{
		{"GET", path + "/quota", 404}, {"POST", path + "/quota/refresh", 200}, {"GET", path + "/quota", 200}, {"GET", "/api/provider/quota", 200},
	} {
		w, _ := doJSON(t, r, tc.method, tc.url, nil, admin)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "quota-fixture") || (tc.want == 200 && !strings.Contains(w.Body.String(), "12.34")) {
			t.Fatalf("%s %s: unexpected quota response %d", tc.method, tc.url, w.Code)
		}
	}
	payload["api_key"] = "new-credential"
	if w, _ := doJSON(t, r, "PUT", path, payload, admin); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w, _ := doJSON(t, r, "GET", path+"/quota", nil, admin); w.Code != 404 {
		t.Fatal("outdated snapshot survived credential change")
	}
}

// ---------------------------------------------------------------------------
// Status codes and today stats
// ---------------------------------------------------------------------------

func TestStatusCodes(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_statuscodes")

	w, _ := doJSON(t, r, "GET", "/api/logs/status_codes", nil, auth)
	if w.Code != 200 {
		t.Fatalf("status codes: %d", w.Code)
	}
}

// ---------------------------------------------------------------------------
// Live upstream tests — skipped unless TEST_UPSTREAM_API_KEY is set
// ---------------------------------------------------------------------------

func upstreamAPIKey(t *testing.T) string {
	t.Helper()
	k := os.Getenv("TEST_UPSTREAM_API_KEY")
	if k == "" {
		t.Skip("skipping: TEST_UPSTREAM_API_KEY not set")
	}
	return k
}

func setupUpstreamRoute(t *testing.T, r http.Handler, auth map[string]string, routeType, baseURL, modelPattern, targetModel string) {
	t.Helper()

	// Create provider
	provName := fmt.Sprintf("gtest_upstream_%s_%d", routeType, time.Now().UnixNano())
	provPayload := map[string]any{
		"name":    provName,
		"api_key": upstreamAPIKey(t),
		"remark":  "go test upstream",
	}
	if routeType == "openai" {
		provPayload["openai_base_url"] = baseURL
	} else {
		provPayload["anthropic_base_url"] = baseURL
	}
	w, pbody := doJSON(t, r, "POST", "/api/provider", provPayload, auth)
	if w.Code != 200 {
		t.Fatalf("create upstream provider: %d: %s", w.Code, w.Body.String())
	}
	pid := int(pbody["data"].(map[string]any)["id"].(float64))
	t.Cleanup(func() {
		doJSON(t, r, "DELETE", fmt.Sprintf("/api/provider/%d", pid), nil, auth)
	})

	// Create route
	w, _ = doJSON(t, r, "POST", "/api/route", map[string]any{
		"model_pattern": modelPattern,
		"route_type":    routeType,
		"provider_id":   pid,
		"target_model":  targetModel,
		"timeout":       60,
		"priority":      99,
		"is_active":     true,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create upstream route: %d: %s", w.Code, w.Body.String())
	}

	// /v1 转发前有授权闸门：模型必须出现在调用者团队的 exposed_model 清单里，
	// 否则 403 —— 光有路由不够。
	w, _ = doJSON(t, r, "POST", "/api/exposed_model", map[string]any{
		"model_id":  modelPattern,
		"owned_by":  "gtest-upstream",
		"is_active": true,
	}, auth)
	if w.Code != 200 {
		t.Fatalf("create upstream exposed model: %d: %s", w.Code, w.Body.String())
	}
}

func TestUpstream_OpenAI_NonStreaming(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_upstream_openai")
	_ = upstreamAPIKey(t) // skip if not set

	model := fmt.Sprintf("gtest-upstream-openai-%d", time.Now().UnixNano())
	setupUpstreamRoute(t, r, auth, "openai", "https://dashscope.aliyuncs.com/compatible-mode/v1", model, "qwen-turbo")

	// Create gateway API key for the /v1 call
	w, abody := doJSON(t, r, "POST", "/api/auth/api_keys", map[string]string{"name": "upstream-test"}, auth)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("create api key: %d: %s", w.Code, w.Body.String())
	}
	gwKey, _ := abody["data"].(map[string]any)["key"].(string)
	kid := int(abody["data"].(map[string]any)["id"].(float64))
	t.Cleanup(func() {
		doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/api_keys/%d", kid), nil, auth)
	})

	v1Headers := map[string]string{
		"Authorization":            "Bearer " + gwKey,
		"X-Claude-Code-Session-Id": fmt.Sprintf("gtest-upstream-%d", time.Now().UnixNano()),
	}

	w, body := doJSON(t, r, "POST", "/v1/chat/completions", map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "Reply with the single word: pong"}},
		"max_tokens": 50,
	}, v1Headers)
	if w.Code != 200 {
		t.Fatalf("non-stream chat: %d: %s", w.Code, w.Body.String())
	}
	if _, ok := body["choices"]; !ok {
		t.Fatalf("expected choices in response, got keys: %v", mapKeys(body))
	}
	if _, ok := body["usage"]; !ok {
		t.Fatalf("expected usage in response, got keys: %v", mapKeys(body))
	}
}

func TestUpstream_OpenAI_Streaming(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_upstream_oaistream")
	_ = upstreamAPIKey(t)

	model := fmt.Sprintf("gtest-upstream-oaistream-%d", time.Now().UnixNano())
	setupUpstreamRoute(t, r, auth, "openai", "https://dashscope.aliyuncs.com/compatible-mode/v1", model, "qwen-turbo")

	w, abody := doJSON(t, r, "POST", "/api/auth/api_keys", map[string]string{"name": "upstream-stream"}, auth)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("create api key: %d", w.Code)
	}
	gwKey, _ := abody["data"].(map[string]any)["key"].(string)
	kid := int(abody["data"].(map[string]any)["id"].(float64))
	t.Cleanup(func() {
		doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/api_keys/%d", kid), nil, auth)
	})

	v1Headers := map[string]string{
		"Authorization":            "Bearer " + gwKey,
		"X-Claude-Code-Session-Id": fmt.Sprintf("gtest-upstream-stream-%d", time.Now().UnixNano()),
	}

	body := map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "Count: 1 2 3"}},
		"stream":     true,
		"max_tokens": 60,
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range v1Headers {
		req.Header.Set(k, v)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("stream chat: %d: %s", w.Code, w.Body.String())
	}

	bodyStr := w.Body.String()
	if !strings.Contains(bodyStr, "data: ") {
		t.Fatalf("expected SSE data chunks, got: %s", bodyStr[:min(len(bodyStr), 500)])
	}
	if !strings.Contains(bodyStr, "[DONE]") {
		t.Fatalf("expected [DONE] sentinel, got: %s", bodyStr[:min(len(bodyStr), 500)])
	}
}

func TestUpstream_Anthropic(t *testing.T) {
	r := setupRouter(t)
	auth := registerAndPromote(t, r, "gtest_upstream_anthropic")
	_ = upstreamAPIKey(t)

	model := fmt.Sprintf("gtest-upstream-anthropic-%d", time.Now().UnixNano())
	setupUpstreamRoute(t, r, auth, "anthropic", "https://api.anthropic.com", model, "claude-haiku-4-5")

	// Create gateway API key
	w, abody := doJSON(t, r, "POST", "/api/auth/api_keys", map[string]string{"name": "upstream-anthropic"}, auth)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("create api key: %d", w.Code)
	}
	gwKey, _ := abody["data"].(map[string]any)["key"].(string)
	kid := int(abody["data"].(map[string]any)["id"].(float64))
	t.Cleanup(func() {
		doJSON(t, r, "DELETE", fmt.Sprintf("/api/auth/api_keys/%d", kid), nil, auth)
	})

	v1Headers := map[string]string{
		"x-api-key":                gwKey,
		"anthropic-version":        "2023-06-01",
		"X-Claude-Code-Session-Id": fmt.Sprintf("gtest-upstream-anthropic-%d", time.Now().UnixNano()),
	}

	w, body := doJSON(t, r, "POST", "/v1/messages", map[string]any{
		"model":      model,
		"max_tokens": 50,
		"messages":   []map[string]string{{"role": "user", "content": "Say hi"}},
	}, v1Headers)
	if w.Code != 200 {
		t.Fatalf("anthropic messages: %d: %s", w.Code, w.Body.String())
	}
	if _, ok := body["content"]; !ok {
		t.Fatalf("expected content in response, got keys: %v", mapKeys(body))
	}
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
