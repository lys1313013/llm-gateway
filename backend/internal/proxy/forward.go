// Package proxy forwards OpenAI and Anthropic requests and records usage.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/headers"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
	"github.com/lys1313013/llm-gateway/backend/internal/token"
)

type object = map[string]any
type logWriter func(context.Context, db.InsertLogInput) error

func HandleOpenAI(ctx context.Context, body []byte, cfg models.ProxyConfig) (int, http.Header, io.ReadCloser, bool, error) {
	cfg.Protocol = "openai"
	return forward(ctx, body, cfg, streamingTransport, db.InsertLog)
}

func HandleAnthropic(ctx context.Context, body []byte, cfg models.ProxyConfig) (int, http.Header, io.ReadCloser, bool, error) {
	cfg.Protocol = "anthropic"
	return forward(ctx, body, cfg, streamingTransport, db.InsertLog)
}

func HandleResponses(ctx context.Context, body []byte, cfg models.ProxyConfig) (int, http.Header, io.ReadCloser, bool, error) {
	cfg.Protocol = "responses"
	return forward(ctx, body, cfg, streamingTransport, db.InsertLog)
}

// InspectRequest uses exact JSON field names for both authorization and
// forwarding. Decoding into a struct would also match "Model" and "STREAM".
func InspectRequest(body []byte) (model string, stream bool, err error) {
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(body, &fields); err != nil || fields == nil {
		return "", false, errors.New("expected a JSON object")
	}
	if raw, ok := fields["model"]; ok {
		if err = json.Unmarshal(raw, &model); err != nil {
			return "", false, err
		}
	}
	if raw, ok := fields["stream"]; ok {
		err = json.Unmarshal(raw, &stream)
	}
	return model, stream, err
}

// RawMessage preserves numeric tool IDs and arguments that cannot round-trip through float64.
func patchModelField(body []byte, model string) ([]byte, error) {
	if model == "" {
		return body, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("expected a JSON object")
	}
	fields["model"], _ = json.Marshal(model)
	return json.Marshal(fields)
}

func upstreamErrorStatus(err error) int {
	var timeout interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

func forward(ctx context.Context, body []byte, cfg models.ProxyConfig, rt http.RoundTripper, insert logWriter) (int, http.Header, io.ReadCloser, bool, error) {
	start := time.Now()
	model, stream := cfg.RequestModel, cfg.RequestStream
	if model == "" {
		var err error
		model, stream, err = InspectRequest(body)
		if err != nil {
			return 0, nil, nil, false, err
		}
	}
	patched := body
	if cfg.Model == "" {
		cfg.Model = model
	} else if cfg.Model != model {
		var err error
		patched, err = patchModelField(body, cfg.Model)
		if err != nil {
			return 0, nil, nil, false, err
		}
	}

	log := requestLog{cfg: cfg, start: start, request: body, stream: stream, insert: insert}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TargetURL, bytes.NewReader(patched))
	if err != nil {
		log.write(http.StatusBadGateway, nil, nil, "invalid upstream URL")
		return http.StatusBadGateway, nil, nil, false, nil
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Protocol == "anthropic" {
		req.Header.Set("x-api-key", cfg.APIKey)
		req.Header.Set("anthropic-version", cfg.AnthropicVersion)
	} else {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	client := &http.Client{
		Timeout: timeoutFromConfig(cfg.Timeout), Transport: rt,
		// Never replay upstream credentials on a redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		status := upstreamErrorStatus(err)
		log.write(status, nil, nil, "upstream request failed")
		return status, nil, nil, false, nil
	}
	log.headers = resp.Header
	status := resp.StatusCode
	if status == http.StatusOK && stream {
		stream := &streamReader{body: resp.Body, capture: newCapture(cfg.Protocol), log: log}
		return status, resp.Header, stream, true, nil
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		status = upstreamErrorStatus(err)
		log.write(status, data, nil, "upstream response read failed")
		return status, nil, nil, false, nil
	}
	if status != http.StatusOK {
		problem := fmt.Sprintf("upstream returned HTTP %d", status)
		raw := data
		if cfg.Protocol == "anthropic" {
			var message string
			raw, data, message = anthropicHTTPError(data, status)
			if cfg.LogResponses {
				problem = message
			}
		}
		log.write(status, raw, nil, problem)
	} else {
		var parsed object
		problem := ""
		if err := json.Unmarshal(data, &parsed); err != nil || parsed == nil {
			problem = "invalid upstream JSON response"
			parsed = nil
		} else if parsed["error"] != nil || parsed["type"] == "error" || parsed["status"] == "failed" || parsed["status"] == "incomplete" {
			problem = "upstream returned an error or incomplete response"
		}
		log.write(status, data, parsed, problem)
	}
	return status, nil, io.NopCloser(bytes.NewReader(data)), false, nil
}

type requestLog struct {
	cfg     models.ProxyConfig
	start   time.Time
	request []byte
	headers http.Header
	stream  bool
	insert  logWriter
}

func boundedField(value string, limit int) string {
	value = strings.ReplaceAll(value, "\x00", "")
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	for i := range value {
		limit--
		if limit == 0 {
			return value[:i] + "…"
		}
	}
	return value
}

func logURL(raw string) *string {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return strPtrOrNil(boundedField(u.String(), 255))
}

func (l requestLog) write(status int, raw []byte, response object, problem string) {
	cfg := l.cfg
	in := db.InsertLogInput{
		Model: strPtr(boundedField(cfg.Model, 100)), ProviderID: cfg.ProviderID, ProviderName: strPtrOrNil(cfg.ProviderName),
		IsStream: l.stream, StatusCode: status, ProcessingTimeMs: int(time.Since(l.start).Milliseconds()),
		Protocol: strPtr(cfg.Protocol), TargetURL: logURL(cfg.TargetURL), ErrorMessage: strPtrOrNil(boundedField(problem, 1024)),
		SessionID: strPtrOrNil(cfg.SessionID), UserID: intPtrOrNil(cfg.UserID), APIKeyID: intPtrOrNil(cfg.ClientAPIKeyID),
	}
	var request object
	if cfg.LogRequests {
		in.RequestData = l.request
		in.RequestHeaders = headers.ToJSON(headers.FromMap(cfg.RequestHeaders))
		_ = json.Unmarshal(l.request, &request)
		in.LastMessagePreview = lastMessagePreview(request)
	}
	if cfg.LogResponses {
		in.ResponseHeaders = headers.ToJSON(headers.FromHTTPHeader(l.headers))
		switch {
		case len(raw) > 0:
			if response != nil || json.Valid(raw) {
				in.ResponseData = raw
			} else {
				in.ResponseData, _ = json.Marshal(object{"raw": string(raw)})
			}
		case response != nil:
			in.ResponseData, _ = json.Marshal(response)
		}
	}
	if response != nil {
		usage, _ := json.Marshal(response["usage"])
		norm := token.NormalizeUsage(usage)
		if norm == nil {
			if request == nil {
				_ = json.Unmarshal(l.request, &request)
			}
			calculate := token.CalculateOpenAIUsage
			if cfg.Protocol == "anthropic" {
				calculate = token.CalculateAnthropicUsage
			}
			estimated := calculate(request, response)
			norm = &estimated
		}
		in.PromptTokens, in.CompletionTokens, in.TotalTokens = intPtr(norm.PromptTokens), intPtr(norm.CompletionTokens), intPtr(norm.TotalTokens)
		in.CacheCreationInputTokens, in.CacheReadInputTokens = intPtr(norm.CacheCreationInputTokens), intPtr(norm.CacheReadInputTokens)
		if cfg.LogResponses {
			in.UsageData = norm.Raw
		}
	}
	// The request may already have been cancelled by a disconnected client.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := l.insert(ctx, in)
	var pgErr *pgconn.PgError
	// A rejected JSONB value (e.g. embedded NUL) is a definite statement
	// failure. Retry only these data errors, never ambiguous network failures.
	if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "22") {
		slog.Warn("proxy log data rejected, retrying with metrics only", "protocol", cfg.Protocol, "code", pgErr.Code)
		in.RequestData, in.ResponseData, in.RequestHeaders, in.ResponseHeaders = nil, nil, nil, nil
		in.LastMessagePreview, in.UsageData = nil, nil
		err = l.insert(ctx, in)
	}
	if err != nil {
		slog.Error("proxy log insert failed", "protocol", cfg.Protocol, "status", status, "err", err)
	}
}
