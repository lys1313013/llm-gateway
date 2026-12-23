package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

func TestProviderProbeUsesOnlySavedEndpoints(t *testing.T) {
	base, other, blank := "https://example.invalid/v1", "https://other.invalid/v1", ""
	p := models.Provider{OpenAIBaseURL: &base}
	if !(TestProviderInput{OpenAIBaseURL: &base, ResponsesBaseURL: &blank}).matchesProvider(p) {
		t.Fatal("unchanged provider must support a test with the saved key")
	}
	for _, in := range []TestProviderInput{
		{OpenAIBaseURL: &other},
		{OpenAIBaseURL: &base, AnthropicBaseURL: &other},
		{OpenAIBaseURL: &base, ResponsesBaseURL: &other},
	} {
		if in.matchesProvider(p) {
			t.Fatal("cannot reuse a key on a different endpoint")
		}
	}
	if c := probeClient(time.Second); c.CheckRedirect == nil || c.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("provider tests must not forward credentials on redirects")
	}
}
