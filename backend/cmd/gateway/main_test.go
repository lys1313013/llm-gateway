package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
)

func TestBootstrapPasswordPolicy(t *testing.T) {
	for _, pw := range []string{"", "short", " 012345678901", "012345678901 "} {
		err := validateBootstrapPassword(pw)
		if err == nil || (pw != "" && strings.Contains(err.Error(), pw)) {
			t.Error("unsafe password rejection")
		}
	}
	if err := validateBootstrapPassword("synthetic-1234"); err != nil {
		t.Fatal(err)
	}
}

func TestReadiness(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		failure error
		status  int
	}{
		{nil, 200}, {errors.New("sensitive database info"), 503},
	} {
		r := gin.New()
		r.Use(middleware.RequireAuth())
		r.GET("/api/healthz", readiness(func(ctx context.Context) error {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
				t.Error("unbounded readiness check")
			}
			return tc.failure
		}))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/healthz", nil))
		if w.Code != tc.status || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatalf("unexpected readiness %d %s", w.Code, w.Body.String())
		}
		ts := httptest.NewServer(r)
		err := checkHealth(ts.Listener.Addr().(*net.TCPAddr).Port)
		ts.Close()
		if (err == nil) != (tc.failure == nil) {
			t.Errorf("probe received unexpected result: %v", err)
		}
	}
}
