// Package auth implements registration, login, session lookup and logout.
//
// It owns the business rules (what a valid email/password looks like, how long
// a session lives, when credentials are "wrong") and the transaction boundary
// for registration. It knows nothing about HTTP.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

const (
	minPasswordLen = 8
	maxPasswordLen = 72 // bcrypt silently ignores bytes beyond 72
	maxEmailLen    = 254
	maxNameLen     = 120
	tokenBytes     = 32
)

// Errors the HTTP layer maps to status codes.
var (
	ErrEmailTaken         = store.ErrEmailTaken
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrUnauthenticated    = errors.New("auth: unauthenticated")
)

// ValidationError means the request was malformed, not that the credentials
// were wrong. Handlers map it to 400, never 401.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

type Service struct {
	pool       *pgxpool.Pool
	users      *store.UserStore
	sessions   *store.SessionStore
	sessionTTL time.Duration
	hashCost   int
	// dummyHash is compared against when the email does not exist, so that a
	// missing user and a wrong password take roughly the same time. Without
	// this, response latency leaks which emails are registered.
	dummyHash []byte
}

// NewService builds the auth service. A hashCost below bcrypt's minimum means
// "use the library default"; tests pass bcrypt.MinCost to stay fast.
func NewService(pool *pgxpool.Pool, sessionTTL time.Duration, hashCost int) *Service {
	if hashCost < bcrypt.MinCost {
		hashCost = bcrypt.DefaultCost
	}

	dummy, err := bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), hashCost)
	if err != nil {
		// bcrypt only fails on invalid cost or >72-byte input; neither applies.
		panic(fmt.Sprintf("auth: build dummy hash: %v", err))
	}

	return &Service{
		pool:       pool,
		users:      store.NewUserStore(),
		sessions:   store.NewSessionStore(),
		sessionTTL: sessionTTL,
		hashCost:   hashCost,
		dummyHash:  dummy,
	}
}

type RegisterInput struct {
	Email    string
	Password string
	FullName string
}

func (s *Service) Register(ctx context.Context, in RegisterInput) (domain.User, string, error) {
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return domain.User{}, "", err
	}
	if err := validatePassword(in.Password); err != nil {
		return domain.User{}, "", err
	}

	name := strings.TrimSpace(in.FullName)
	if name == "" {
		return domain.User{}, "", &ValidationError{Field: "full_name", Message: "must not be empty"}
	}
	if utf8.RuneCountInString(name) > maxNameLen {
		return domain.User{}, "", &ValidationError{
			Field:   "full_name",
			Message: fmt.Sprintf("must be at most %d characters", maxNameLen),
		}
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(in.Password), s.hashCost)
	if err != nil {
		return domain.User{}, "", fmt.Errorf("hash password: %w", err)
	}

	token, tokenHash, err := newToken()
	if err != nil {
		return domain.User{}, "", err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, "", fmt.Errorf("begin register: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	user, err := s.users.Create(ctx, tx, store.CreateUserParams{
		Email:        email,
		PasswordHash: string(passwordHash),
		FullName:     name,
		Role:         domain.RoleCustomer,
	})
	if err != nil {
		return domain.User{}, "", err
	}

	if err := s.sessions.Create(ctx, tx, store.CreateSessionParams{
		UserID:    user.ID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(s.sessionTTL),
	}); err != nil {
		return domain.User{}, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.User{}, "", fmt.Errorf("commit register: %w", err)
	}

	return user, token, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (domain.User, string, error) {
	user, err := s.users.GetByEmail(ctx, s.pool, strings.TrimSpace(email))
	if errors.Is(err, store.ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return domain.User{}, "", ErrInvalidCredentials
	}
	if err != nil {
		return domain.User{}, "", err
	}

	if err := bcrypt.CompareHashAndPassword(
		[]byte(user.PasswordHash),
		[]byte(password),
	); err != nil {
		return domain.User{}, "", ErrInvalidCredentials
	}

	token, tokenHash, err := newToken()
	if err != nil {
		return domain.User{}, "", err
	}

	if err := s.sessions.Create(ctx, s.pool, store.CreateSessionParams{
		UserID:    user.ID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(s.sessionTTL),
	}); err != nil {
		return domain.User{}, "", err
	}

	return user, token, nil
}

func (s *Service) Authenticate(ctx context.Context, token string) (domain.User, error) {
	if token == "" {
		return domain.User{}, ErrUnauthenticated
	}

	user, err := s.sessions.GetUser(ctx, s.pool, hashToken(token))
	if errors.Is(err, store.ErrSessionInvalid) {
		return domain.User{}, ErrUnauthenticated
	}
	if err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return ErrUnauthenticated
	}
	return s.sessions.Revoke(ctx, s.pool, hashToken(token))
}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))

	if email == "" || len(email) > maxEmailLen || strings.ContainsAny(email, " \t\r\n") {
		return "", &ValidationError{Field: "email", Message: "must be a valid email address"}
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return "", &ValidationError{Field: "email", Message: "must be a valid email address"}
	}
	return email, nil
}

func validatePassword(password string) error {
	if len([]byte(password)) < minPasswordLen {
		return &ValidationError{
			Field:   "password",
			Message: fmt.Sprintf("must be at least %d characters", minPasswordLen),
		}
	}
	if len([]byte(password)) > maxPasswordLen {
		return &ValidationError{
			Field:   "password",
			Message: fmt.Sprintf("must be at most %d bytes", maxPasswordLen),
		}
	}
	return nil
}

func newToken() (token string, tokenHash []byte, err error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate session token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, hashToken(token), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
