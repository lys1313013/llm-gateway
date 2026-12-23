package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

// ---------------------------------------------------------------------------
// API keys
// ---------------------------------------------------------------------------

const apiKeySelectCols = `id, user_id, key_hash, key_prefix, name, is_active, created_at, last_used_at`

// APIKeyIdentity contains only fields needed for authenticating a request.
type APIKeyIdentity struct {
	ID, UserID, Role      int
	Username              string
	TeamID                *int
	KeyActive, UserActive bool
}

// AuthenticateAPIKey loads the active account state and records usage in a
// single round trip. Rate-limit writes per key and never retain Gin context.
func AuthenticateAPIKey(ctx context.Context, hash string) (*APIKeyIdentity, error) {
	var k APIKeyIdentity
	err := mustHavePool().QueryRow(ctx, `
        WITH identity AS (
            SELECT k.id, k.user_id, k.is_active AS key_active, u.username, u.role, u.team_id,
                   u.is_active AS user_active
              FROM api_keys k JOIN users u ON u.id = k.user_id
             WHERE k.key_hash = $1
        ), touch AS (
            UPDATE api_keys k SET last_used_at = CURRENT_TIMESTAMP
              FROM identity i
             WHERE k.id = i.id AND i.key_active AND i.user_active AND i.role BETWEEN 1 AND 3
               AND (k.last_used_at IS NULL OR k.last_used_at < CURRENT_TIMESTAMP - INTERVAL '1 minute')
        )
        SELECT id, user_id, key_active, username, role, team_id, user_active FROM identity`, hash).
		Scan(&k.ID, &k.UserID, &k.KeyActive, &k.Username, &k.Role, &k.TeamID, &k.UserActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func GetAPIKeysByUser(ctx context.Context, userID int) ([]models.APIKey, error) {
	rows, err := mustHavePool().Query(ctx, `
		SELECT `+apiKeySelectCols+`
		FROM api_keys WHERE user_id = $1 ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAPIKeys(rows)
}

type CreateAPIKeyInput struct {
	UserID    int
	KeyHash   string
	KeyPrefix string
	Name      string
}

func CreateAPIKey(ctx context.Context, in CreateAPIKeyInput) (*models.APIKey, error) {
	row := mustHavePool().QueryRow(ctx, `
		INSERT INTO api_keys (user_id, key_hash, key_prefix, name)
		VALUES ($1, $2, $3, $4)
		RETURNING `+apiKeySelectCols,
		in.UserID, in.KeyHash, in.KeyPrefix, in.Name)
	return scanAPIKey(row)
}

func DeleteAPIKey(ctx context.Context, userID, id int) error {
	tag, err := mustHavePool().Exec(ctx, `DELETE FROM api_keys WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func ToggleAPIKey(ctx context.Context, userID, id int, isActive bool) (*models.APIKey, error) {
	return scanAPIKey(mustHavePool().QueryRow(ctx, `
        UPDATE api_keys SET is_active = $3 WHERE id = $1 AND user_id = $2
        RETURNING `+apiKeySelectCols, id, userID, isActive))
}

func UpdateAPIKeyName(ctx context.Context, userID, id int, name string) (*models.APIKey, error) {
	return scanAPIKey(mustHavePool().QueryRow(ctx, `
        UPDATE api_keys SET name = $3 WHERE id = $1 AND user_id = $2
        RETURNING `+apiKeySelectCols, id, userID, name))
}

// ---------------------------------------------------------------------------
// Scanners
// ---------------------------------------------------------------------------

func scanAPIKey(row rowScanner) (*models.APIKey, error) {
	var k models.APIKey
	err := row.Scan(&k.ID, &k.UserID, &k.KeyHash, &k.KeyPrefix,
		&k.Name, &k.IsActive, &k.CreatedAt, &k.LastUsedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan api key: %w", err)
	}
	return &k, nil
}

func scanAPIKeys(rows interface {
	Next() bool
	Err() error
	Scan(dest ...any) error
	Close()
}) ([]models.APIKey, error) {
	var out []models.APIKey
	for rows.Next() {
		var k models.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.KeyHash, &k.KeyPrefix,
			&k.Name, &k.IsActive, &k.CreatedAt, &k.LastUsedAt); err != nil {
			return nil, fmt.Errorf("scan api keys: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
