package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrInvalidRefreshSession is returned when a refresh session cannot be rotated.
var ErrInvalidRefreshSession = errors.New("invalid refresh session")

// SessionRepository persists refresh-token rotation and revocation state.
type SessionRepository struct {
	pool *pgxpool.Pool
}

// NewSessionRepository creates a refresh session repository.
func NewSessionRepository(pool *pgxpool.Pool) *SessionRepository {
	return &SessionRepository{pool: pool}
}

// CreateSession stores a newly issued refresh token hash.
func (r *SessionRepository) CreateSession(ctx context.Context, userID, refreshToken string, expiresAt time.Time) error {
	_, err := r.pool.Exec(ctx,
		"INSERT INTO auth_sessions (user_id, refresh_token_hash, expires_at) VALUES ($1, $2, $3)",
		userID, hashRefreshToken(refreshToken), expiresAt,
	)
	if err != nil {
		return fmt.Errorf("create refresh session: %w", err)
	}
	return nil
}

// RotateSession revokes a valid old token and stores its replacement atomically.
func (r *SessionRepository) RotateSession(ctx context.Context, userID, oldToken, newToken string, newExpiresAt time.Time) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin refresh rotation: %w", err)
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx,
		`UPDATE auth_sessions
		 SET revoked_at = NOW()
		 WHERE refresh_token_hash = $1 AND user_id = $2
		   AND revoked_at IS NULL AND expires_at > NOW()`,
		hashRefreshToken(oldToken), userID,
	)
	if err != nil {
		return fmt.Errorf("revoke old refresh session: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrInvalidRefreshSession
	}

	if _, err := tx.Exec(ctx,
		"INSERT INTO auth_sessions (user_id, refresh_token_hash, expires_at) VALUES ($1, $2, $3)",
		userID, hashRefreshToken(newToken), newExpiresAt,
	); err != nil {
		return fmt.Errorf("store replacement refresh session: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit refresh rotation: %w", err)
	}
	return nil
}

// RevokeSession revokes a refresh token if its session exists.
func (r *SessionRepository) RevokeSession(ctx context.Context, refreshToken string) error {
	_, err := r.pool.Exec(ctx,
		"UPDATE auth_sessions SET revoked_at = NOW() WHERE refresh_token_hash = $1 AND revoked_at IS NULL",
		hashRefreshToken(refreshToken),
	)
	if err != nil {
		return fmt.Errorf("revoke refresh session: %w", err)
	}
	return nil
}

// DeleteExpired removes sessions that expired or were revoked more than a day ago.
func (r *SessionRepository) DeleteExpired(ctx context.Context) error {
	_, err := r.pool.Exec(ctx,
		"DELETE FROM auth_sessions WHERE expires_at < NOW() - INTERVAL '1 day' OR revoked_at < NOW() - INTERVAL '1 day'",
	)
	if err != nil {
		return fmt.Errorf("delete expired refresh sessions: %w", err)
	}
	return nil
}

func hashRefreshToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}
