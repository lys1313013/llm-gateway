package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func upstream(status int, body io.Reader) fakeTransport {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Trace": {"abc"}, "Set-Cookie": {"private"}}, Body: io.NopCloser(body)}, nil
	}
}

func TestInspectAndPatchModel(t *testing.T) {
	body := []byte(`{"model":"original","Model":"target","stream":false,"STREAM":true,"input":[9007199254740993,1.001e-9]}`)
	model, stream, err := InspectRequest(body)
	if model != "original" || stream || err != nil {
		t.Fatal(model, stream, err)
	}
	patched, err := patchModelField(body, "target")
	if err != nil || !bytes.Contains(patched, []byte(`"model":"target"`)) || !bytes.Contains(patched, []byte("[9007199254740993,1.001e-9]")) {
		t.Fatal(string(patched), err)
	}
}

func TestLoggingSwitchesAndWireBytes(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "responses"} {
		for _, stream := range []bool{false, true} {
			for flags := 0; flags < 4; flags++ {
				t.Run(fmt.Sprintf("%s/stream=%v/flags=%d", protocol, stream, flags), func(t *testing.T) {
					cfg := models.ProxyConfig{
						Protocol: protocol, TargetURL: "https://example.invalid/v1?api_key=hidden",
						Model: "target", LogRequests: flags&1 != 0, LogResponses: flags&2 != 0,
						RequestHeaders: map[string]string{"Authorization": "private", "Trace": "abc"},
					}
					req := []byte(fmt.Sprintf(`{"model":"source","stream":%v,"messages":[{"content":"hello"}]}`, stream))
					wire := `{"usage":{"input_tokens":7,"output_tokens":2}}`
					if stream {
						wire = map[string]string{
							"openai":    "data:{\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\r\n\r\ndata:[DONE]\r\n\r\n",
							"anthropic": "event:message_start\ndata:{\"message\":{\"usage\":{\"input_tokens\":7}}}\n\nevent:message_delta\ndata:{\"usage\":{\"output_tokens\":2}}\n\nevent:message_stop\ndata:{}\n\n",
							"responses": "event:response.completed\ndata:{\"response\":" + wire + "}\n\n",
						}[protocol]
					}
					var logged []db.InsertLogInput
					insert := func(ctx context.Context, in db.InsertLogInput) error {
						if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
							t.Fatal("invalid log context")
						}
						logged = append(logged, in)
						return nil
					}
					status, _, resp, streaming, err := forward(context.Background(), req, cfg, upstream(200, strings.NewReader(wire)), insert)
					if err != nil || status != 200 || streaming != stream {
						t.Fatal(status, streaming, err)
					}
					var got bytes.Buffer
					buf := make([]byte, 1)
					for {
						n, err := resp.Read(buf)
						got.Write(buf[:n])
						if err == io.EOF {
							break
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					resp.Close()
					if stream {
						resp.Close()
					}
					if got.String() != wire || len(logged) != 1 {
						t.Fatal(got.String(), len(logged))
					}
					row := logged[0]
					if row.ErrorMessage != nil || row.TotalTokens == nil || *row.TotalTokens != 9 || *row.TargetURL != "https://example.invalid/v1" {
						t.Fatalf("bad metrics %+v", row)
					}
					if (row.RequestHeaders != nil) != cfg.LogRequests || (row.RequestData != nil) != cfg.LogRequests || (row.LastMessagePreview != nil) != cfg.LogRequests {
						t.Fatal("request policy")
					}
					if (row.ResponseHeaders != nil) != cfg.LogResponses || (row.ResponseData != nil) != cfg.LogResponses {
						t.Fatal("response policy")
					}
					if strings.Contains(string(row.ResponseHeaders)+string(row.RequestHeaders), "private") {
						t.Fatal("credential persisted")
					}
				})
			}
		}
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestFailedReadsAndAbandonedStreams(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "responses"} {
		for _, mode := range []string{"nonstream", "broken", "abandoned"} {
			t.Run(protocol+"/"+mode, func(t *testing.T) {
				cfg := models.ProxyConfig{Protocol: protocol, TargetURL: "https://example.invalid", LogResponses: true}
				body := []byte(fmt.Sprintf(`{"model":"m","stream":%t}`, mode != "nonstream"))
				var row db.InsertLogInput
				status, _, resp, _, err := forward(context.Background(), body, cfg, upstream(200, io.MultiReader(strings.NewReader("partial"), brokenReader{})), func(_ context.Context, in db.InsertLogInput) error { row = in; return nil })
				if err != nil {
					t.Fatal(err)
				}
				if mode == "nonstream" {
					if status != 502 || resp != nil || !json.Valid(row.ResponseData) {
						t.Fatal(status, string(row.ResponseData))
					}
				} else {
					if mode == "broken" {
						if _, err := io.ReadAll(resp); !errors.Is(err, io.ErrUnexpectedEOF) {
							t.Fatal(err)
						}
					}
					resp.Close()
				}
				if row.ErrorMessage == nil || *row.ErrorMessage == "" {
					t.Fatal("missing log error")
				}
			})
		}
	}
}

func TestNonJSONErrorLogs(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic", "responses"} {
		cfg := models.ProxyConfig{Protocol: protocol, TargetURL: "https://example.invalid", LogResponses: true}
		var row db.InsertLogInput
		status, _, resp, _, err := forward(context.Background(), []byte(`{"model":"m"}`), cfg, upstream(502, strings.NewReader("<html>")), func(_ context.Context, in db.InsertLogInput) error { row = in; return nil })
		if err != nil || status != 502 || row.ErrorMessage == nil || !json.Valid(row.ResponseData) {
			t.Fatal(protocol, status, err)
		}
		resp.Close()
	}
}

func TestRetryRejectedPayloadOnly(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{&pgconn.PgError{Code: "22P05"}, 2}, {context.DeadlineExceeded, 1}} {
		cfg := models.ProxyConfig{Protocol: "openai", TargetURL: "https://example.invalid/" + strings.Repeat("x", 300), Model: strings.Repeat("好", 101), LogRequests: true, LogResponses: true}
		calls := 0
		_, _, resp, _, err := forward(context.Background(), []byte(`{"model":"m"}`), cfg, upstream(200, strings.NewReader(`{"usage":{"input_tokens":7,"output_tokens":2}}`)), func(_ context.Context, row db.InsertLogInput) error {
			calls++
			if len([]rune(*row.Model)) > 100 || len(*row.TargetURL) > 257 {
				t.Fatal("unbounded field")
			}
			if calls == 1 {
				return tc.err
			}
			if row.RequestData != nil || row.ResponseData != nil || *row.TotalTokens != 9 {
				t.Fatal("expected metrics only")
			}
			return nil
		})
		if err != nil || calls != tc.want {
			t.Fatal(err, calls)
		}
		resp.Close()
	}
}
