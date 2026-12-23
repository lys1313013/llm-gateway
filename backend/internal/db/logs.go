package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
	"github.com/lys1313013/llm-gateway/backend/internal/token"
)

// ---------------------------------------------------------------------------
// Insert log — used by the proxy after each request
// ---------------------------------------------------------------------------

type InsertLogInput struct {
	Model                    *string
	ProviderID               *int
	ProviderName             *string
	IsStream                 bool
	StatusCode               int
	ProcessingTimeMs         int
	PromptTokens             *int
	CompletionTokens         *int
	TotalTokens              *int
	CacheCreationInputTokens *int
	CacheReadInputTokens     *int
	TargetURL                *string
	RequestData              []byte // JSON
	ResponseData             []byte // JSON
	RequestHeaders           []byte // JSON
	ResponseHeaders          []byte // JSON
	ErrorMessage             *string
	Protocol                 *string
	UsageData                []byte // JSON
	SessionID                *string
	UserID                   *int
	APIKeyID                 *int
	LastMessagePreview       *string
}

func InsertLog(ctx context.Context, in InsertLogInput) error {
	_, err := mustHavePool().Exec(ctx, `
		INSERT INTO api_logs (
			model, provider_id, provider_name,
			is_stream, status_code, processing_time_ms,
			prompt_tokens, completion_tokens, total_tokens,
			cache_creation_input_tokens, cache_read_input_tokens,
			target_url, request_data, response_data,
			request_headers, response_headers,
			error_message, protocol, usage_data,
			session_id,
			user_id, api_key_id,
			last_message_preview
		) VALUES (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23
		)`,
		in.Model, in.ProviderID, in.ProviderName,
		in.IsStream, in.StatusCode, in.ProcessingTimeMs,
		in.PromptTokens, in.CompletionTokens, in.TotalTokens,
		in.CacheCreationInputTokens, in.CacheReadInputTokens,
		in.TargetURL, jsonRawOrNil(in.RequestData), jsonRawOrNil(in.ResponseData),
		jsonRawOrNil(in.RequestHeaders), jsonRawOrNil(in.ResponseHeaders),
		in.ErrorMessage, in.Protocol, jsonRawOrNil(in.UsageData),
		in.SessionID, in.UserID, in.APIKeyID,
		in.LastMessagePreview,
	)
	return err
}

func jsonRawOrNil(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// ---------------------------------------------------------------------------
// List / detail / count
// ---------------------------------------------------------------------------

type LogListFilter struct {
	Limit          int
	Offset         int
	Model          string
	Protocol       string
	StatusCode     int
	Scope          LogScope
	RequestSearch  string
	ResponseSearch string
	StartTime      *time.Time
	EndTime        *time.Time
}

// Older Responses logs ending in a tool result lack a saved preview. Pick the
// last user/assistant message with text, preserving block order. COALESCE keeps
// the large request_data untouched when a stored preview is available.
const logPreviewSQL = `COALESCE(NULLIF(last_message_preview, ''), CASE WHEN protocol = 'responses' THEN (
	SELECT CASE WHEN length(txt) > 100 THEN left(txt, 99) || '…' ELSE txt END
	FROM (
		SELECT n, btrim(regexp_replace(string_agg(
			CASE WHEN jsonb_typeof(part) = 'string' THEN part #>> '{}'
			     WHEN jsonb_typeof(part->'text') = 'string' THEN part->>'text'
			     WHEN jsonb_typeof(part->'content') = 'string' THEN part->>'content' END,
			' ' ORDER BY pos), '[[:space:]]+', ' ', 'g')) AS txt
		FROM jsonb_array_elements(jsonb_path_query_array(request_data,
			'$.input[*] ? (@.role == "user" || @.role == "assistant").content'))
			WITH ORDINALITY AS m(content, n)
		CROSS JOIN LATERAL jsonb_array_elements(jsonb_path_query_array(content, '$[*]'))
			WITH ORDINALITY AS p(part, pos)
		GROUP BY n
	) messages
	WHERE txt <> ''
	ORDER BY n DESC LIMIT 1
) END) AS last_message_preview`

// Filter and paginate before deriving missing previews. Only the short preview
// crosses the wire, never the full request or response.
const logPageSQL = `SELECT id, created_at, updated_at, model, provider_id, provider_name,
	is_stream, status_code, processing_time_ms, prompt_tokens, completion_tokens, total_tokens,
	target_url, error_message, protocol, usage_data, cache_creation_input_tokens, cache_read_input_tokens,
	session_id, user_id, ` + logPreviewSQL + ` FROM (SELECT * FROM api_logs WHERE `

func GetLogs(ctx context.Context, f LogListFilter) ([]models.APILog, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	where, args := logFilterSQL(f)
	q := logPageSQL + "1=1" + where
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d) page ORDER BY id DESC", len(args)+1, len(args)+2)
	args = append(args, limit, offset)

	rows, err := mustHavePool().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLogs(rows)
}

func GetLogByID(ctx context.Context, id int, scope LogScope) (*models.APILog, error) {
	q, args := scope.appendSQL(`SELECT id, created_at, updated_at, model, provider_id, provider_name,
	             is_stream, status_code,
	             processing_time_ms, prompt_tokens, completion_tokens, total_tokens,
	             target_url, request_data, response_data,
	             request_headers, response_headers,
	             error_message, protocol,
	             usage_data, cache_creation_input_tokens, cache_read_input_tokens,
	             session_id,
	             user_id,
	             `+logPreviewSQL+`
	         FROM api_logs WHERE id = $1`, []any{id})
	row := mustHavePool().QueryRow(ctx, q, args...)
	l, err := scanLog(row)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return l, nil
}

// DeleteLog removes a single log row. Returns ErrNotFound when no row matched.
func DeleteLog(ctx context.Context, id int, scope LogScope) error {
	q, args := scope.appendSQL(`DELETE FROM api_logs WHERE id = $1`, []any{id})
	tag, err := mustHavePool().Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteLogs physically removes only the requested rows inside the caller's
// scope. Missing or inaccessible IDs are ignored; repeated IDs count once.
func DeleteLogs(ctx context.Context, ids []int, scope LogScope) (int64, error) {
	q, args := scope.appendSQL(`DELETE FROM api_logs WHERE id = ANY($1::bigint[])`, []any{ids})
	tag, err := mustHavePool().Exec(ctx, q, args...)
	return tag.RowsAffected(), err
}

// DeleteLogsBySession removes every log row whose session_id matches. Returns
// ErrNotFound when the session had no logs (so the handler can return 404).
func DeleteLogsBySession(ctx context.Context, sessionID string, scope LogScope) (int64, error) {
	q, args := scope.appendSQL(`DELETE FROM api_logs WHERE session_id = $1`, []any{sessionID})
	tag, err := mustHavePool().Exec(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	return tag.RowsAffected(), nil
}

// logFilterSQL keeps list and count predicates identical. Large JSON columns are
// inspected only when their corresponding search field is supplied.
func logFilterSQL(f LogListFilter) (string, []any) {
	var where strings.Builder
	scopeSQL, args := f.Scope.appendSQL("", nil)
	where.WriteString(scopeSQL)
	add := func(predicate string, value any) {
		args = append(args, value)
		where.WriteString(fmt.Sprintf(" AND "+predicate, len(args)))
	}
	if f.StartTime != nil {
		add("created_at >= $%d", *f.StartTime)
	}
	if f.EndTime != nil {
		add("created_at < $%d", *f.EndTime)
	}
	if f.Model != "" {
		add("model ILIKE $%d", "%"+f.Model+"%")
	}
	if f.Protocol != "" {
		add("protocol = $%d", f.Protocol)
	}
	if f.StatusCode > 0 {
		add("status_code = $%d", f.StatusCode)
	}
	// Treat %, _ and backslash as literal search text, not LIKE wildcards.
	escape := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	if f.RequestSearch != "" {
		add("request_data::text ILIKE $%d", "%"+escape.Replace(f.RequestSearch)+"%")
	}
	if f.ResponseSearch != "" {
		add("response_data::text ILIKE $%d", "%"+escape.Replace(f.ResponseSearch)+"%")
	}
	return where.String(), args
}

func GetLogCount(ctx context.Context, f LogListFilter) (int, error) {
	where, args := logFilterSQL(f)
	var n int
	err := mustHavePool().QueryRow(ctx, `SELECT COUNT(*) FROM api_logs WHERE 1=1`+where, args...).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// Stats
// ---------------------------------------------------------------------------

type TodayStats struct {
	TotalRequests    int `json:"total_requests"`
	SuccessRequests  int `json:"success_requests"`
	ErrorRequests    int `json:"error_requests"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func GetTodayStats(ctx context.Context, scope LogScope) (*TodayStats, error) {
	// Compute both midnights in the configured time zone, independent of the
	// Postgres session zone. Keep created_at bare for the range index.
	q, args := scope.appendSQL(`
		WITH local_day AS (SELECT (CURRENT_TIMESTAMP AT TIME ZONE $1)::date AS today)
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE status_code BETWEEN 200 AND 299 AND COALESCE(error_message, '') = ''),
			COUNT(*) FILTER (WHERE status_code IS NULL OR status_code NOT BETWEEN 200 AND 299 OR COALESCE(error_message, '') <> ''),
			COALESCE(SUM(prompt_tokens), 0),
			COALESCE(SUM(completion_tokens), 0),
			COALESCE(SUM(total_tokens), 0)
		FROM api_logs CROSS JOIN local_day
		WHERE created_at >= (today::timestamp AT TIME ZONE $1)
		  AND created_at < ((today + 1)::timestamp AT TIME ZONE $1)`, []any{config.Get().DBTimezone})
	row := mustHavePool().QueryRow(ctx, q, args...)
	var s TodayStats
	if err := row.Scan(&s.TotalRequests, &s.SuccessRequests, &s.ErrorRequests,
		&s.PromptTokens, &s.CompletionTokens, &s.TotalTokens); err != nil {
		return nil, err
	}
	return &s, nil
}

// GetDistinctStatusCodes returns the distinct, non-NULL status codes that
// appear in api_logs, ordered from most to least frequent so that the most
// relevant codes show up first in the UI filter.
func GetDistinctStatusCodes(ctx context.Context, scope LogScope) ([]int, error) {
	q, args := scope.appendSQL(`SELECT status_code FROM api_logs WHERE status_code IS NOT NULL`, nil)
	q += ` GROUP BY status_code ORDER BY COUNT(*) DESC, status_code ASC`
	rows, err := mustHavePool().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var codes []int
	for rows.Next() {
		var c int
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		codes = append(codes, c)
	}
	return codes, rows.Err()
}

// ---------------------------------------------------------------------------
// Scanners
// ---------------------------------------------------------------------------

// Older Responses logs stored zero cache reads but retained the upstream usage.
func restoreResponsesCacheHits(l *models.APILog) {
	if l.Protocol == nil || *l.Protocol != "responses" || len(l.UsageData) == 0 {
		return
	}
	if l.CacheReadInputTokens != nil && *l.CacheReadInputTokens != 0 {
		return
	}
	if usage := token.NormalizeUsage(l.UsageData); usage != nil && usage.CacheReadInputTokens > 0 {
		l.CacheReadInputTokens = &usage.CacheReadInputTokens
	}
}

func scanLog(row rowScanner) (*models.APILog, error) {
	var l models.APILog
	err := row.Scan(
		&l.ID, &l.CreatedAt, &l.UpdatedAt, &l.Model, &l.ProviderID, &l.ProviderName,
		&l.IsStream, &l.StatusCode,
		&l.ProcessingTimeMs, &l.PromptTokens, &l.CompletionTokens, &l.TotalTokens,
		&l.TargetURL, &l.RequestData, &l.ResponseData,
		&l.RequestHeaders, &l.ResponseHeaders,
		&l.ErrorMessage, &l.Protocol,
		&l.UsageData, &l.CacheCreationInputTokens, &l.CacheReadInputTokens,
		&l.SessionID, &l.UserID,
		&l.LastMessagePreview,
	)
	if err != nil {
		return nil, err
	}
	restoreResponsesCacheHits(&l)
	return &l, nil
}

func scanLogs(rows interface {
	Next() bool
	Err() error
	Scan(dest ...any) error
	Close()
}) ([]models.APILog, error) {
	var out []models.APILog
	for rows.Next() {
		var l models.APILog
		if err := rows.Scan(
			&l.ID, &l.CreatedAt, &l.UpdatedAt, &l.Model, &l.ProviderID, &l.ProviderName,
			&l.IsStream, &l.StatusCode,
			&l.ProcessingTimeMs, &l.PromptTokens, &l.CompletionTokens, &l.TotalTokens,
			&l.TargetURL,
			&l.ErrorMessage, &l.Protocol,
			&l.UsageData, &l.CacheCreationInputTokens, &l.CacheReadInputTokens,
			&l.SessionID, &l.UserID,
			&l.LastMessagePreview,
		); err != nil {
			return nil, err
		}
		restoreResponsesCacheHits(&l)
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Sessions — 按 session_id（由配置请求头解析）对 api_logs 进行聚合
// ---------------------------------------------------------------------------

// SessionSummary describes the visible logs for a single session.
type SessionSummary struct {
	SessionID        string         `json:"session_id"`
	RequestCount     int            `json:"request_count"`
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	TotalTokens      int            `json:"total_tokens"`
	FirstAt          *time.Time     `json:"first_at,omitempty"`
	LastAt           *time.Time     `json:"last_at,omitempty"`
	Models           []string       `json:"models,omitempty"`
	StatusSummary    map[string]int `json:"status_summary,omitempty"`
	ProtocolSummary  map[string]int `json:"protocol_summary,omitempty"`
}

type SessionMeta = SessionSummary

type SessionsListFilter struct {
	Query  string // optional ILIKE match on session_id
	Limit  int
	Offset int
	Scope  LogScope
}

func GetSessions(ctx context.Context, f SessionsListFilter) ([]SessionSummary, error) {
	q, args := sessionListSQL(sessionBaseSQL, f.Query, f.Scope)
	return sessionSummaries(ctx, q, args, f.Limit, f.Offset)
}

const sessionBaseSQL = `WITH scoped AS NOT MATERIALIZED (
	SELECT session_id, created_at, prompt_tokens, completion_tokens, total_tokens,
	       model, status_code, protocol
	FROM api_logs WHERE session_id IS NOT NULL`

// Page first, then aggregate all three distributions only for sessions on
// that page. Both reads use the same scoped relation and statement snapshot.
func sessionSummaries(ctx context.Context, q string, args []any, limit, offset int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = 20
	}
	q += fmt.Sprintf(`
	), page AS (
		SELECT session_id, COUNT(*) AS request_count,
		       COALESCE(SUM(prompt_tokens), 0) AS prompt,
		       COALESCE(SUM(completion_tokens), 0) AS completion,
		       COALESCE(SUM(total_tokens), 0) AS total,
		       MIN(created_at) AS first_at, MAX(created_at) AS last_at
		FROM scoped
		GROUP BY session_id ORDER BY last_at DESC, session_id
		LIMIT $%d OFFSET $%d
	), counts AS (
		SELECT session_id, model, status_code, protocol, COUNT(*) AS n
		FROM scoped JOIN page USING (session_id)
		GROUP BY session_id, GROUPING SETS ((model), (status_code), (protocol))
	), distributions AS (
		SELECT session_id,
		       (array_agg(model ORDER BY n DESC, model) FILTER (WHERE model IS NOT NULL))[1:100] AS models,
		       jsonb_object_agg(status_code, n) FILTER (WHERE status_code IS NOT NULL) AS statuses,
		       jsonb_object_agg(protocol, n) FILTER (WHERE protocol IS NOT NULL) AS protocols
		FROM counts GROUP BY session_id
	)
	SELECT session_id, request_count, prompt, completion, total, first_at, last_at,
	       models, statuses, protocols
	FROM page JOIN distributions USING (session_id)
	ORDER BY last_at DESC, session_id`, len(args)+1, len(args)+2)
	args = append(args, min(limit, 500), max(offset, 0))
	rows, err := mustHavePool().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0)
	for rows.Next() {
		var s SessionSummary
		if err := rows.Scan(&s.SessionID, &s.RequestCount, &s.PromptTokens, &s.CompletionTokens,
			&s.TotalTokens, &s.FirstAt, &s.LastAt, &s.Models, &s.StatusSummary, &s.ProtocolSummary); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// sessionListSQL keeps pagination totals and session aggregates in the same
// authorization boundary, including when users supply identical session IDs.
func sessionListSQL(q, query string, scope LogScope) (string, []any) {
	q, args := scope.appendSQL(q, nil)
	if query != "" {
		args = append(args, "%"+query+"%")
		q += fmt.Sprintf(" AND session_id ILIKE $%d", len(args))
	}
	return q, args
}

func GetSessionCount(ctx context.Context, query string, scope LogScope) (int, error) {
	q, args := sessionListSQL(`SELECT COUNT(*) FROM (SELECT session_id FROM api_logs WHERE session_id IS NOT NULL`, query, scope)
	q += " GROUP BY session_id) t"
	var n int
	err := mustHavePool().QueryRow(ctx, q, args...).Scan(&n)
	return n, err
}

// GetLogsBySession returns logs for a single session in chronological
// order (id ASC) so the detail page reads top-to-bottom like a transcript.
func GetLogsBySession(ctx context.Context, sessionID string, limit, offset int, scope LogScope) ([]models.APILog, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	q, args := scope.appendSQL(logPageSQL+"session_id = $1", []any{sessionID})
	q += fmt.Sprintf(" ORDER BY id ASC LIMIT $%d OFFSET $%d) page ORDER BY id ASC", len(args)+1, len(args)+2)
	args = append(args, limit, offset)
	rows, err := mustHavePool().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLogs(rows)
}

func GetSessionMeta(ctx context.Context, sessionID string, scope LogScope) (*SessionMeta, error) {
	q, args := scope.appendSQL(sessionBaseSQL+" AND session_id = $1", []any{sessionID})
	sessions, err := sessionSummaries(ctx, q, args, 1, 0)
	if err != nil || len(sessions) == 0 {
		return nil, err
	}
	return &sessions[0], nil
}
