package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Falasefemi2/ticket/internal/domain"
)

type SessionStore struct{}

func NewSessionStore() *SessionStore { return &SessionStore{} }

type CreateSessionParams struct {
	UserID    int64
	TokenHash []byte
	ExpiresAt time.Time
}

func (s *SessionStore) Create(ctx context.Context, q Querier, p CreateSessionParams) error {
	const query = `
		INSERT INTO sessions (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)`

	if _, err := q.Exec(ctx, query, p.UserID, p.TokenHash, p.ExpiresAt); err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *SessionStore) GetUser(
	ctx context.Context,
	q Querier,
	tokenHash []byte,
) (domain.User, error) {
	const query = `
		SELECT u.id, u.email, u.password_hash, u.full_name, u.role, u.created_at, u.updated_at
		FROM sessions AS s
		JOIN users AS u ON u.id = s.user_id
		WHERE s.token_hash = $1
		  AND s.revoked_at IS NULL
		  AND s.expires_at > now()`

	user, err := scanUser(q.QueryRow(ctx, query, tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, ErrSessionInvalid
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("get session user: %w", err)
	}
	return user, nil
}

func (s *SessionStore) Revoke(ctx context.Context, q Querier, tokenHash []byte) error {
	const query = `
		UPDATE sessions
		SET revoked_at = now()
		WHERE token_hash = $1 AND revoked_at IS NULL`

	if _, err := q.Exec(ctx, query, tokenHash); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}
