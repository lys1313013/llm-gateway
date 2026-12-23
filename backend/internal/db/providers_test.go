package db

import (
	"errors"
	"testing"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

func TestProviderCredentialUpdates(t *testing.T) {
	key, access, refresh := "key", "newly-rotated", "new-refresh"
	base, other, blank := "https://provider.invalid/v1", "https://another.invalid/v1", ""
	p := models.Provider{APIKey: &key, QuotaAccessToken: &access, QuotaRefreshToken: &refresh, OpenAIBaseURL: &base, QuotaURL: &base}
	in := UpdateProviderInput{Name: "renamed", OpenAIBaseURL: &base, QuotaURL: &base, QuotaRefreshToken: &blank}
	if err := in.mergeCredentials(p); err != nil || in.APIKey != p.APIKey || in.QuotaAccessToken != p.QuotaAccessToken || in.QuotaRefreshToken != p.QuotaRefreshToken {
		t.Fatal("blank inputs must retain the latest saved credentials")
	}
	for _, invalid := range []UpdateProviderInput{
		{Name: "new URL", OpenAIBaseURL: &other, QuotaURL: &base},
		{Name: "added protocol", OpenAIBaseURL: &base, AnthropicBaseURL: &other, QuotaURL: &base},
		{Name: "added responses", OpenAIBaseURL: &base, ResponsesBaseURL: &other, QuotaURL: &base},
		{Name: "changed quota", OpenAIBaseURL: &base, QuotaURL: &other, APIKey: &key},
		{Name: "changed account", OpenAIBaseURL: &base, QuotaURL: &base, QuotaAccountID: &other},
	} {
		if !errors.Is(invalid.mergeCredentials(p), ErrProviderDestination) {
			t.Errorf("%s: must not retain credentials for a new destination", invalid.Name)
		}
	}
	in = UpdateProviderInput{Name: "cleared", OpenAIBaseURL: &other, ClearAPIKey: true, ClearQuotaTokens: true}
	if err := in.mergeCredentials(p); err != nil || in.APIKey != nil || in.QuotaAccessToken != nil || in.QuotaRefreshToken != nil {
		t.Fatal("explicit clear did not remove credentials")
	}
	in = UpdateProviderInput{Name: "replacement", OpenAIBaseURL: &other, APIKey: &access, QuotaAccessToken: &key, QuotaRefreshToken: &key}
	if err := in.mergeCredentials(p); err != nil || in.APIKey != &access || in.QuotaAccessToken != &key || in.QuotaRefreshToken != &key {
		t.Fatal("explicit replacement must be accepted")
	}
	in.ClearQuotaTokens = true
	if !errors.Is(in.mergeCredentials(p), ErrProviderInput) {
		t.Fatal("cannot clear and replace tokens in the same request")
	}
}
