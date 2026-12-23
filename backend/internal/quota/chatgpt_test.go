package quota

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

func TestQuotaRotationReloadsCurrentCredentials(t *testing.T) {
	f := NewFetcher()
	format, url := FormatChatGPT, "https://quota.invalid"
	access, refresh := "initial", "initial-refresh"
	stale := models.Provider{ID: 1, QuotaURL: &url, QuotaFormat: &format, QuotaAccessToken: &access, QuotaRefreshToken: &refresh}
	current := stale
	loads, rotations, writes := 0, 0, 0
	f.loadProvider = func(_ context.Context, id int) (*models.Provider, error) {
		loads++
		if id != current.ID {
			t.Fatal("wrong provider")
		}
		return &current, nil
	}
	f.saveTokens = func(ctx context.Context, old models.Provider, a, r string) error {
		writes++
		if _, ok := ctx.Deadline(); !ok || *old.QuotaRefreshToken != refresh || *old.QuotaAccessToken != access {
			t.Fatal("expected bounded write with previous credentials")
		}
		current.QuotaAccessToken, current.QuotaRefreshToken = &a, &r
		return nil
	}
	f.HTTP.Transport = billingTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case chatGPTRefreshURL:
			rotations++
			return billingTestResponse(200, `{"access_token":"fresh","refresh_token":"rotated"}`), nil
		case url:
			switch req.Header.Get("Authorization") {
			case "Bearer initial":
				return billingTestResponse(http.StatusUnauthorized, ""), nil
			case "Bearer fresh":
				return billingTestResponse(http.StatusOK, `{"plan_type":"team"}`), nil
			}
		}
		t.Fatal("unexpected request")
		return nil, nil
	})
	// Two queued refreshes have the same stale input, but only the first
	// may attempt to rotate it.
	f.RefreshOne(t.Context(), stale)
	f.RefreshOne(t.Context(), stale)
	if loads != 2 || rotations != 1 || writes != 1 || *current.QuotaRefreshToken != "rotated" {
		t.Fatalf("loads=%d rotations=%d writes=%d", loads, rotations, writes)
	}
	if snap, ok := f.Cached(current); !ok || snap.LastError != "" {
		t.Fatal("missing fresh quota")
	}
	if _, ok := f.Cached(stale); ok {
		t.Fatal("stale provider must not see the new account's quota")
	}
}

func TestQuotaRotationConflictDoesNotPublishSecrets(t *testing.T) {
	f := NewFetcher()
	format, url, token := FormatChatGPT, "https://quota.invalid", "token"
	p := models.Provider{ID: 1, QuotaURL: &url, QuotaFormat: &format, QuotaAccessToken: &token, QuotaRefreshToken: &token}
	f.loadProvider = func(context.Context, int) (*models.Provider, error) { return &p, nil }
	f.saveTokens = func(context.Context, models.Provider, string, string) error {
		return errors.New("synthetic-credential")
	}
	f.HTTP.Transport = billingTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == chatGPTRefreshURL {
			return billingTestResponse(200, `{"access_token":"fresh"}`), nil
		}
		return billingTestResponse(http.StatusUnauthorized, ""), nil
	})
	f.RefreshOne(t.Context(), p)
	if snap, ok := f.Cached(p); !ok || snap.LastError == "" || strings.Contains(snap.LastError, "synthetic-credential") {
		t.Fatal("conflict should return a generic error")
	}
}
