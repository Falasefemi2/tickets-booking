package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

func beginTx(t *testing.T) (context.Context, pgx.Tx) {
	t.Helper()
	ctx := context.Background()

	tx, err := testPool(t).Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return ctx, tx
}

func TestUserStoreCreateAndGetByEmail(t *testing.T) {
	ctx, tx := beginTx(t)
	users := store.NewUserStore()

	created, err := users.Create(ctx, tx, store.CreateUserParams{
		Email:        "ada@example.test",
		PasswordHash: "hash",
		FullName:     "Ada Okafor",
		Role:         domain.RoleCustomer,
	})
	if err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	if created.ID == 0 {
		t.Fatal("Create() returned id 0")
	}

	// Lookup must be case-insensitive, matching the functional unique index.
	got, err := users.GetByEmail(ctx, tx, "ADA@Example.TEST")
	if err != nil {
		t.Fatalf("GetByEmail() error: %v", err)
	}
	if got.ID != created.ID || got.Email != created.Email {
		t.Errorf("GetByEmail() = %+v, want id %d email %q", got, created.ID, created.Email)
	}
}

func TestUserStoreRejectsDuplicateEmailIgnoringCase(t *testing.T) {
	ctx, tx := beginTx(t)
	users := store.NewUserStore()

	first := store.CreateUserParams{
		Email: "ada@example.test", PasswordHash: "hash",
		FullName: "Ada", Role: domain.RoleCustomer,
	}
	if _, err := users.Create(ctx, tx, first); err != nil {
		t.Fatalf("first Create() error: %v", err)
	}

	second := first
	second.Email = "Ada@Example.Test"

	_, err := users.Create(ctx, tx, second)
	if !errors.Is(err, store.ErrEmailTaken) {
		t.Fatalf("second Create() error = %v, want ErrEmailTaken", err)
	}
}

func TestSessionStoreLifecycle(t *testing.T) {
	ctx, tx := beginTx(t)
	users := store.NewUserStore()
	sessions := store.NewSessionStore()

	user, err := users.Create(ctx, tx, store.CreateUserParams{
		Email: "session@example.test", PasswordHash: "hash",
		FullName: "Session User", Role: domain.RoleCustomer,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	tokenHash := []byte("0123456789abcdef0123456789abcdef")

	if err := sessions.Create(ctx, tx, store.CreateSessionParams{
		UserID: user.ID, TokenHash: tokenHash, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	got, err := sessions.GetUser(ctx, tx, tokenHash)
	if err != nil {
		t.Fatalf("GetUser() error: %v", err)
	}
	if got.ID != user.ID {
		t.Errorf("GetUser() id = %d, want %d", got.ID, user.ID)
	}

	if err := sessions.Revoke(ctx, tx, tokenHash); err != nil {
		t.Fatalf("Revoke() error: %v", err)
	}

	if _, err := sessions.GetUser(ctx, tx, tokenHash); !errors.Is(err, store.ErrSessionInvalid) {
		t.Fatalf("GetUser() after revoke = %v, want ErrSessionInvalid", err)
	}
}

func TestSessionStoreRejectsExpiredSession(t *testing.T) {
	ctx, tx := beginTx(t)
	users := store.NewUserStore()
	sessions := store.NewSessionStore()

	user, err := users.Create(ctx, tx, store.CreateUserParams{
		Email: "expired@example.test", PasswordHash: "hash",
		FullName: "Expired", Role: domain.RoleCustomer,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	tokenHash := []byte("fedcba9876543210fedcba9876543210")
	if err := sessions.Create(ctx, tx, store.CreateSessionParams{
		UserID: user.ID, TokenHash: tokenHash, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	// Move the whole window into the past so the expiry CHECK still holds.
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET created_at = now() - interval '2 hours',
		                     expires_at = now() - interval '1 hour'
		 WHERE token_hash = $1`, tokenHash); err != nil {
		t.Fatalf("age session: %v", err)
	}

	if _, err := sessions.GetUser(ctx, tx, tokenHash); !errors.Is(err, store.ErrSessionInvalid) {
		t.Fatalf("GetUser() on expired session = %v, want ErrSessionInvalid", err)
	}
}

func TestSessionStoreRejectsUnknownToken(t *testing.T) {
	ctx, tx := beginTx(t)

	_, err := store.NewSessionStore().GetUser(ctx, tx, []byte("no-such-token-hash"))
	if !errors.Is(err, store.ErrSessionInvalid) {
		t.Fatalf("GetUser() = %v, want ErrSessionInvalid", err)
	}
}
