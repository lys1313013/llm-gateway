package db

import (
	"context"
	"strconv"

	"github.com/lys1313013/llm-gateway/backend/internal/config"
)

type TokenTotals struct {
	RequestCount     int `json:"request_count"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type DailyTokenStats struct {
	Date string `json:"date"`
	TokenTotals
}

type HourlyTokenStats struct {
	Hour int `json:"hour"`
	TokenTotals
}

type ModelTokenStats struct {
	Model string `json:"model"`
	TokenTotals
}

type APIKeyTokenStats struct {
	APIKeyID  *int    `json:"api_key_id"`
	KeyName   *string `json:"key_name"`
	KeyPrefix *string `json:"key_prefix"`
	UserID    *int    `json:"user_id"`
	Username  *string `json:"username"`
	TokenTotals
}

type TokenStats struct {
	IsSingleDay bool               `json:"is_single_day"`
	Daily       []DailyTokenStats  `json:"daily"`
	Hourly      []HourlyTokenStats `json:"hourly"`
	Models      []ModelTokenStats  `json:"models"`
	APIKeys     []APIKeyTokenStats `json:"api_keys"`
}

// GetTokenStats aggregates all three dimensions from the same scoped snapshot.
// Local midnight bounds keep created_at indexable even across timezone changes.
// Group by ID before joining display metadata so deleted and same-name keys
// stay distinct. Legacy rows with no key are kept separately for each owner.
func GetTokenStats(ctx context.Context, start, end string, keyID *int, scope LogScope) (*TokenStats, error) {
	stats := TokenStats{
		IsSingleDay: start == end,
		Daily:       []DailyTokenStats{},
		Hourly:      []HourlyTokenStats{},
		Models:      []ModelTokenStats{},
		APIKeys:     []APIKeyTokenStats{},
	}
	format := "YYYY-MM-DD"
	if stats.IsSingleDay {
		format = "HH24"
		stats.Hourly = make([]HourlyTokenStats, 24)
		for i := range stats.Hourly {
			stats.Hourly[i].Hour = i
		}
	}
	q, args := scope.appendSQL(`
		WITH scoped AS (
			SELECT to_char(created_at AT TIME ZONE $3, $4) AS bucket,
			       COALESCE(model, 'unknown') AS model, user_id, api_key_id,
			       prompt_tokens, completion_tokens, total_tokens
			FROM api_logs
			WHERE created_at >= ($1::text::date::timestamp AT TIME ZONE $3)
			  AND created_at < (($2::text::date + 1)::timestamp AT TIME ZONE $3)
			  AND ($5::int IS NULL OR api_key_id = $5)`,
		[]any{start, end, config.Get().DBTimezone, format, keyID})
	q += `
		), totals AS (
			SELECT bucket, model, user_id, api_key_id, COUNT(*) AS requests,
			       COALESCE(SUM(prompt_tokens), 0) AS prompt,
			       COALESCE(SUM(completion_tokens), 0) AS completion,
			       COALESCE(SUM(total_tokens), 0) AS total
			FROM scoped
			GROUP BY GROUPING SETS ((bucket), (model), (user_id, api_key_id))
		)
		SELECT t.bucket, t.model, t.user_id, u.username, t.api_key_id, k.name, k.key_prefix,
		       t.requests, t.prompt, t.completion, t.total
		FROM totals t
		LEFT JOIN users u ON u.id = t.user_id
		LEFT JOIN api_keys k ON k.id = t.api_key_id AND k.user_id = t.user_id
		ORDER BY t.bucket, t.total DESC, t.model, t.api_key_id, t.user_id`
	rows, err := mustHavePool().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket, model *string
		var key APIKeyTokenStats
		if err := rows.Scan(&bucket, &model, &key.UserID, &key.Username, &key.APIKeyID, &key.KeyName, &key.KeyPrefix,
			&key.RequestCount, &key.PromptTokens, &key.CompletionTokens, &key.TotalTokens); err != nil {
			return nil, err
		}
		// Both the time bucket and normalized model are non-null in scoped.
		// A null here means that dimension was omitted by GROUPING SETS.
		switch {
		case bucket != nil && stats.IsSingleDay:
			hour, err := strconv.Atoi(*bucket)
			if err != nil {
				return nil, err
			}
			stats.Hourly[hour].TokenTotals = key.TokenTotals
		case bucket != nil:
			stats.Daily = append(stats.Daily, DailyTokenStats{*bucket, key.TokenTotals})
		case model != nil:
			stats.Models = append(stats.Models, ModelTokenStats{*model, key.TokenTotals})
		default:
			stats.APIKeys = append(stats.APIKeys, key)
		}
	}
	return &stats, rows.Err()
}
