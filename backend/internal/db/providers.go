package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

// ErrNotFound is returned when a single-row lookup yields no result.
var ErrNotFound = errors.New("not found")

// ---------------------------------------------------------------------------
// Provider
// ---------------------------------------------------------------------------

const providerSelectCols = `id, name, openai_base_url, anthropic_base_url, responses_base_url, api_key, remark, quota_url, quota_format, quota_access_token, quota_refresh_token, quota_account_id, is_active, create_time, update_time, openai_admin_api_key`

func GetProviders(ctx context.Context) ([]models.Provider, error) {
	rows, err := mustHavePool().Query(ctx,
		`SELECT `+providerSelectCols+` FROM provider ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanProviders(rows)
}

func GetProvider(ctx context.Context, id int) (*models.Provider, error) {
	row := mustHavePool().QueryRow(ctx,
		`SELECT `+providerSelectCols+` FROM provider WHERE id = $1`, id)
	p, err := scanProvider(row)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return p, nil
}

type CreateProviderInput struct {
	Name              string  `json:"name"`
	OpenAIBaseURL     *string `json:"openai_base_url,omitempty"`
	AnthropicBaseURL  *string `json:"anthropic_base_url,omitempty"`
	ResponsesBaseURL  *string `json:"responses_base_url,omitempty"`
	APIKey            *string `json:"api_key,omitempty"`
	Remark            *string `json:"remark,omitempty"`
	QuotaURL          *string `json:"quota_url,omitempty"`
	QuotaFormat       *string `json:"quota_format,omitempty"`
	QuotaAccessToken  *string `json:"quota_access_token,omitempty"`
	QuotaRefreshToken *string `json:"quota_refresh_token,omitempty"`
	QuotaAccountID    *string `json:"quota_account_id,omitempty"`
	IsActive          *bool   `json:"is_active,omitempty"`
}

func CreateProvider(ctx context.Context, in CreateProviderInput) (*models.Provider, error) {
	row := mustHavePool().QueryRow(ctx, `
		INSERT INTO provider (name, openai_base_url, anthropic_base_url, responses_base_url, api_key, remark, quota_url, quota_format, quota_access_token, quota_refresh_token, quota_account_id, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, COALESCE($12, TRUE))
		RETURNING `+providerSelectCols,
		in.Name, in.OpenAIBaseURL, in.AnthropicBaseURL, in.ResponsesBaseURL, in.APIKey, in.Remark, in.QuotaURL, in.QuotaFormat, in.QuotaAccessToken, in.QuotaRefreshToken, in.QuotaAccountID, in.IsActive)
	return scanProvider(row)
}

type UpdateProviderInput struct {
	Name              string  `json:"name"`
	OpenAIBaseURL     *string `json:"openai_base_url,omitempty"`
	AnthropicBaseURL  *string `json:"anthropic_base_url,omitempty"`
	ResponsesBaseURL  *string `json:"responses_base_url,omitempty"`
	APIKey            *string `json:"api_key,omitempty"`
	Remark            *string `json:"remark,omitempty"`
	QuotaURL          *string `json:"quota_url,omitempty"`
	QuotaFormat       *string `json:"quota_format,omitempty"`
	QuotaAccessToken  *string `json:"quota_access_token,omitempty"`
	QuotaRefreshToken *string `json:"quota_refresh_token,omitempty"`
	QuotaAccountID    *string `json:"quota_account_id,omitempty"`
	IsActive          *bool   `json:"is_active,omitempty"`
	ClearAPIKey       bool    `json:"clear_api_key,omitempty"`
	ClearQuotaTokens  bool    `json:"clear_quota_tokens,omitempty"`
}

var (
	ErrProviderDestination = errors.New("更改接口或配额地址时，需要重新填写或明确清除相关凭据")
	ErrProviderInput       = errors.New("请检查产商名称和凭据，清除和替换不能同时提交，配额令牌需成对填写")
)

func providerValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Merge only while holding the row lock. Blank inputs preserve the current
// credential, including tokens rotated after the form was opened. Never
// reuse it for an endpoint supplied by the editor.
func (in *UpdateProviderInput) mergeCredentials(p models.Provider) error {
	newKey := strings.TrimSpace(providerValue(in.APIKey)) != ""
	newAccess := strings.TrimSpace(providerValue(in.QuotaAccessToken)) != ""
	newRefresh := strings.TrimSpace(providerValue(in.QuotaRefreshToken)) != ""
	if strings.TrimSpace(in.Name) == "" || newAccess != newRefresh ||
		(in.ClearAPIKey && newKey) || (in.ClearQuotaTokens && newAccess) {
		return ErrProviderInput
	}
	quotaChanged := providerValue(in.QuotaURL) != providerValue(p.QuotaURL) ||
		providerValue(in.QuotaFormat) != providerValue(p.QuotaFormat)
	if in.ClearAPIKey {
		in.APIKey = nil
	} else if !newKey {
		if providerValue(p.APIKey) != "" && (quotaChanged ||
			providerValue(in.OpenAIBaseURL) != providerValue(p.OpenAIBaseURL) ||
			providerValue(in.AnthropicBaseURL) != providerValue(p.AnthropicBaseURL) ||
			providerValue(in.ResponsesBaseURL) != providerValue(p.ResponsesBaseURL)) {
			return ErrProviderDestination
		}
		in.APIKey = p.APIKey
	}
	if in.ClearQuotaTokens {
		in.QuotaAccessToken, in.QuotaRefreshToken = nil, nil
	} else if !newAccess {
		if (providerValue(p.QuotaAccessToken) != "" || providerValue(p.QuotaRefreshToken) != "") &&
			(quotaChanged || providerValue(in.QuotaAccountID) != providerValue(p.QuotaAccountID)) {
			return ErrProviderDestination
		}
		in.QuotaAccessToken, in.QuotaRefreshToken = p.QuotaAccessToken, p.QuotaRefreshToken
	}
	return nil
}

func UpdateProvider(ctx context.Context, id int, in UpdateProviderInput) (*models.Provider, error) {
	if in.IsActive != nil && in == (UpdateProviderInput{IsActive: in.IsActive}) {
		return scanProvider(mustHavePool().QueryRow(ctx, `
			UPDATE provider SET is_active = $2, update_time = CURRENT_TIMESTAMP
			 WHERE id = $1 RETURNING `+providerSelectCols, id, *in.IsActive))
	}
	var updated *models.Provider
	err := withTx(ctx, func(tx pgx.Tx) error {
		current, err := scanProvider(tx.QueryRow(ctx,
			`SELECT `+providerSelectCols+` FROM provider WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if err := in.mergeCredentials(*current); err != nil {
			return err
		}
		updated, err = scanProvider(tx.QueryRow(ctx, `
			UPDATE provider
			   SET name = $2, openai_base_url = $3, anthropic_base_url = $4, responses_base_url = $5,
			       api_key = $6, remark = $7, quota_url = $8, quota_format = $9,
			       quota_access_token = $10, quota_refresh_token = $11, quota_account_id = $12,
			       is_active = COALESCE($13, is_active), update_time = CURRENT_TIMESTAMP
			 WHERE id = $1
			RETURNING `+providerSelectCols,
			id, in.Name, in.OpenAIBaseURL, in.AnthropicBaseURL, in.ResponsesBaseURL, in.APIKey, in.Remark,
			in.QuotaURL, in.QuotaFormat, in.QuotaAccessToken, in.QuotaRefreshToken, in.QuotaAccountID, in.IsActive))
		return err
	})
	return updated, err
}

// Do not overwrite an administrator's replacement or another instance's
// rotation while the OAuth exchange was in flight.
func UpdateProviderQuotaTokens(ctx context.Context, p models.Provider, accessToken, refreshToken string) error {
	tag, err := mustHavePool().Exec(ctx, `
		UPDATE provider
		   SET quota_access_token = $2, quota_refresh_token = $3, update_time = CURRENT_TIMESTAMP
		 WHERE id = $1
		   AND quota_access_token IS NOT DISTINCT FROM $4
		   AND quota_refresh_token IS NOT DISTINCT FROM $5
		   AND quota_url IS NOT DISTINCT FROM $6
		   AND quota_format IS NOT DISTINCT FROM $7
		   AND quota_account_id IS NOT DISTINCT FROM $8`,
		p.ID, accessToken, refreshToken, p.QuotaAccessToken, p.QuotaRefreshToken, p.QuotaURL, p.QuotaFormat, p.QuotaAccountID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func UpdateProviderOpenAIAdminKey(ctx context.Context, p models.Provider, key string) error {
	tag, err := mustHavePool().Exec(ctx, `
		UPDATE provider
		   SET openai_admin_api_key = NULLIF($2, ''), update_time = CURRENT_TIMESTAMP
		 WHERE id = $1
		   AND openai_base_url IS NOT DISTINCT FROM $3
		   AND responses_base_url IS NOT DISTINCT FROM $4
		   AND quota_url IS NOT DISTINCT FROM $5`, p.ID, key, p.OpenAIBaseURL, p.ResponsesBaseURL, p.QuotaURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func DeleteProvider(ctx context.Context, id int) error {
	tag, err := mustHavePool().Exec(ctx, `DELETE FROM provider WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// Row scanners
// ---------------------------------------------------------------------------

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProvider(row rowScanner) (*models.Provider, error) {
	var p models.Provider
	err := row.Scan(&p.ID, &p.Name, &p.OpenAIBaseURL, &p.AnthropicBaseURL, &p.ResponsesBaseURL,
		&p.APIKey, &p.Remark, &p.QuotaURL, &p.QuotaFormat,
		&p.QuotaAccessToken, &p.QuotaRefreshToken, &p.QuotaAccountID,
		&p.IsActive, &p.CreateTime, &p.UpdateTime, &p.OpenAIAdminAPIKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan provider: %w", err)
	}
	return &p, nil
}

func scanProviders(rows interface {
	Next() bool
	Err() error
	Scan(dest ...any) error
	Close()
}) ([]models.Provider, error) {
	var out []models.Provider
	for rows.Next() {
		var p models.Provider
		if err := rows.Scan(&p.ID, &p.Name, &p.OpenAIBaseURL, &p.AnthropicBaseURL, &p.ResponsesBaseURL,
			&p.APIKey, &p.Remark, &p.QuotaURL, &p.QuotaFormat,
			&p.QuotaAccessToken, &p.QuotaRefreshToken, &p.QuotaAccountID,
			&p.IsActive, &p.CreateTime, &p.UpdateTime, &p.OpenAIAdminAPIKey); err != nil {
			return nil, fmt.Errorf("scan providers: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
