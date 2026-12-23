package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

const userSelectCols = `id, username, password_hash, is_active, role, team_id, created_at, updated_at`

const userWithTeamCols = `u.id, u.username, u.is_active, u.role, u.team_id, COALESCE(t.name, ''),
	u.created_at, u.updated_at`

func GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	row := mustHavePool().QueryRow(ctx,
		`SELECT `+userSelectCols+` FROM users WHERE username = $1`, username)
	u, err := scanUser(row)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return u, nil
}

func GetUserByID(ctx context.Context, id int) (*models.User, error) {
	row := mustHavePool().QueryRow(ctx,
		`SELECT `+userSelectCols+` FROM users WHERE id = $1`, id)
	u, err := scanUser(row)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return u, nil
}

func GetUsers(ctx context.Context, actorID int) ([]models.User, error) {
	rows, err := mustHavePool().Query(ctx,
		`SELECT `+userWithTeamCols+` FROM users u
		 JOIN users actor ON actor.id = $1 AND actor.is_active
		 LEFT JOIN team t ON t.id = u.team_id
		 WHERE actor.role = 1 OR (actor.role = 2 AND actor.team_id = u.team_id)
		 ORDER BY u.id`, actorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanUsersWithTeam(rows)
}

func GetUserCount(ctx context.Context) (int, error) {
	var n int
	err := mustHavePool().QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func CreateUser(ctx context.Context, username, passwordHash string, role int) (*models.User, error) {
	row := mustHavePool().QueryRow(ctx, `
		INSERT INTO users (username, password_hash, role)
		VALUES ($1, $2, $3)
		RETURNING `+userSelectCols, username, passwordHash, role)
	return scanUser(row)
}

func UpdateUserPassword(ctx context.Context, id int, passwordHash string) error {
	tag, err := mustHavePool().Exec(ctx,
		`UPDATE users SET password_hash = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1`,
		id, passwordHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUser enforces caller and target roles in the write itself. Recheck
// current team membership even if it changed after the JWT was validated.
func DeleteUser(ctx context.Context, actorID, id int) error {
	tag, err := mustHavePool().Exec(ctx, `
        DELETE FROM users AS target USING users AS actor
         WHERE target.id = $1 AND actor.id = $2 AND actor.is_active
           AND ((actor.role = 1 AND target.role IN (2, 3))
             OR (actor.role = 2 AND target.role = 3 AND target.team_id = actor.team_id))`,
		id, actorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func UpdateUserRole(ctx context.Context, id, role int) error {
	tag, err := mustHavePool().Exec(ctx,
		`UPDATE users SET role = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, id, role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AssignUserTeam checks both the current membership and destination during
// the update. Only root can transfer or claim a user from another team.
func AssignUserTeam(ctx context.Context, actorID, userID int, teamID *int) error {
	tag, err := mustHavePool().Exec(ctx, `
        UPDATE users AS target SET team_id = $2, updated_at = CURRENT_TIMESTAMP
          FROM users AS actor
         WHERE target.id = $1 AND actor.id = $3 AND actor.is_active
           AND (actor.role = 1 OR
                (actor.role = 2 AND target.role = 3 AND target.team_id = actor.team_id
                 AND ($2::int IS NULL OR $2 = actor.team_id)))`, userID, teamID, actorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateUserTeam is for trusted fixture setup only; HTTP callers use AssignUserTeam.
func UpdateUserTeam(ctx context.Context, userID int, teamID *int) error {
	tag, err := mustHavePool().Exec(ctx,
		`UPDATE users SET team_id = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1`,
		userID, teamID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// Scanners
// ---------------------------------------------------------------------------

func scanUser(row rowScanner) (*models.User, error) {
	var u models.User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsActive, &u.Role,
		&u.TeamID, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan user: %w", err)
	}
	return &u, nil
}

func scanUsers(rows interface {
	Next() bool
	Err() error
	Scan(dest ...any) error
	Close()
}) ([]models.User, error) {
	var out []models.User
	for rows.Next() {
		var u models.User
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsActive, &u.Role,
			&u.TeamID, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan users: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanUsersWithTeam(rows interface {
	Next() bool
	Err() error
	Scan(dest ...any) error
	Close()
}) ([]models.User, error) {
	out := make([]models.User, 0)
	for rows.Next() {
		var u models.User
		if err := rows.Scan(&u.ID, &u.Username, &u.IsActive, &u.Role,
			&u.TeamID, &u.TeamName,
			&u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan users with team: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
