package quota

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

type billingTestTransport func(*http.Request) (*http.Response, error)

func (f billingTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func billingTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestRefreshOpenAIBilling(t *testing.T) {
	f := NewFetcher()
	base, key, adminKey := "https://api.openai.com/v1/", "normal-inference-key", "billing-test-admin-key"
	provider := models.Provider{ID: 7, OpenAIBaseURL: &base, APIKey: &key, OpenAIAdminAPIKey: &adminKey}
	var costsRequests, limitRequests int
	f.HTTP.Transport = billingTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "api.openai.com" || req.Method != http.MethodGet ||
			req.Header.Get("Authorization") != "Bearer billing-test-admin-key" {
			t.Fatal("billing request must use the Admin key for a read-only request to OpenAI")
		}
		switch req.URL.Path {
		case "/v1/organization/costs":
			costsRequests++
			query := req.URL.Query()
			start, startErr := strconv.ParseInt(query.Get("start_time"), 10, 64)
			end, endErr := strconv.ParseInt(query.Get("end_time"), 10, 64)
			endUTC := time.Unix(end, 0).UTC()
			if startErr != nil || endErr != nil || end <= start ||
				start != time.Date(endUTC.Year(), endUTC.Month(), 1, 0, 0, 0, 0, time.UTC).Unix() {
				t.Fatalf("expected UTC month-to-date query, got %v", query)
			}
			if query.Get("page") == "" {
				return billingTestResponse(http.StatusOK, `{"data":[{"results":[{"amount":{"currency":"usd","value":2.5}}]}],"has_more":true,"next_page":"cursor+1"}`), nil
			}
			if query.Get("page") != "cursor+1" {
				t.Fatal("invalid pagination cursor")
			}
			return billingTestResponse(http.StatusOK, `{"data":[{"results":[{"amount":{"currency":"USD","value":1.25}}]}],"has_more":false}`), nil
		case "/v1/organization/spend_limit":
			limitRequests++
			return billingTestResponse(http.StatusOK, `{"threshold_amount":10000,"currency":"USD","interval":"month","enforcement":{"status":"enforcing"}}`), nil
		default:
			t.Fatalf("unexpected path: %s", req.URL.Path)
			return nil, nil
		}
	})

	f.RefreshOne(t.Context(), provider)
	snap, ok := f.Cache.Get(provider.ID)
	if !ok || snap.LastError != "" || snap.DisplayType != DisplayTypeOpenAIBilling || snap.OpenAIBilling == nil {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	billing := snap.OpenAIBilling
	if costsRequests != 2 || limitRequests != 1 || billing.Costs["USD"] != 3.75 ||
		billing.Limit == nil || billing.Limit.ThresholdCents != 10000 || billing.Limit.Enforcement != "enforcing" {
		t.Fatalf("unexpected billing snapshot: %+v", billing)
	}

	newKey := "replacement-admin-key"
	provider.OpenAIAdminAPIKey = &newKey
	if _, ok := f.Cached(provider); ok {
		t.Fatal("a replacement key must not expose the previous billing snapshot")
	}
	provider.OpenAIAdminAPIKey = nil
	if HasConfig(provider) {
		t.Fatal("a normal inference key must not enable billing")
	}
	if _, ok := f.Cached(provider); ok {
		t.Fatal("key removal must hide the previous billing snapshot")
	}
	provider.OpenAIAdminAPIKey = &adminKey
	base = "https://api.openai.com.example.com/v1"
	if HasConfig(provider) {
		t.Fatal("an OpenAI-compatible provider must not use the OpenAI Admin key")
	}
}

func TestOpenAIBillingPreservesCostsWithoutLimit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		wantError bool
	}{
		{
			name: "not configured",
			body: `{"error":{"type":"invalid_request_error","code":"not_found","message":"No organization spend limit is configured."}}`,
		},
		{
			name:      "other not found",
			body:      `{"error":{"type":"invalid_request_error","code":"not_found","message":"not found"}}`,
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFetcher()
			f.HTTP.Transport = billingTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v1/organization/costs":
					return billingTestResponse(http.StatusOK, `{"data":[],"has_more":false}`), nil
				case "/v1/organization/spend_limit":
					return billingTestResponse(http.StatusNotFound, tc.body), nil
				default:
					t.Fatalf("unexpected path: %s", req.URL.Path)
					return nil, nil
				}
			})

			snap, err := f.fetchOpenAIBilling(t.Context(), "billing-test-admin-key")
			if err != nil || snap.OpenAIBilling == nil {
				t.Fatalf("expected partial results, got %+v (%v)", snap, err)
			}
			billing := snap.OpenAIBilling
			if cost, ok := billing.Costs["USD"]; !ok || cost != 0 || billing.Limit != nil {
				t.Fatalf("unexpected partial results: %+v", billing)
			}
			if tc.wantError && !strings.Contains(billing.LimitError, "404") || !tc.wantError && billing.LimitError != "" {
				t.Fatalf("unexpected spend limit error: %q", billing.LimitError)
			}
		})
	}
}

func TestOpenAIBillingRejectsRedirects(t *testing.T) {
	f := NewFetcher()
	f.HTTP.Transport = billingTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.openai.com" {
			t.Fatal("billing requests must not follow redirects")
		}
		resp := billingTestResponse(http.StatusFound, "")
		resp.Header = http.Header{"Location": {"https://other.example.com/redirect"}}
		return resp, nil
	})
	if _, err := f.fetchOpenAIBilling(t.Context(), "billing-test-admin-key"); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("expected a redirect to be rejected, got %v", err)
	}
}
