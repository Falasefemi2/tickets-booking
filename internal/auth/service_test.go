package auth_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/Falasefemi2/ticket/internal/auth"
	"github.com/Falasefemi2/ticket/migrations"
)

var (
	poolOnce sync.Once
	testDB   *pgxpool.Pool
	poolErr  error
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping database-backed test")
	}

	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		testDB, poolErr = pgxpool.New(ctx, dsn)
		if poolErr != nil {
			return
		}
		if poolErr = testDB.Ping(ctx); poolErr != nil {
			return
		}
		poolErr = migrations.Apply(ctx, testDB)
	})

	if poolErr != nil {
		t.Fatalf("prepare test database: %v", poolErr)
	}
	return testDB
}

func newService(t *testing.T) *auth.Service {
	t.Helper()
	// MinCost keeps the suite fast; production uses bcrypt's default.
	return auth.NewService(testPool(t), time.Hour, bcrypt.MinCost)
}

// uniqueEmail keeps tests independent: there is no outer transaction to roll
// back because the service owns its own transactions.
func uniqueEmail(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random: %v", err)
	}
	return "auth-" + hex.EncodeToString(b[:]) + "@example.test"
}

func deleteUser(t *testing.T, email string) {
	t.Helper()
	t.Cleanup(func() {
		if _, err := testPool(t).Exec(context.Background(),
			`DELETE FROM users WHERE lower(email) = lower($1)`, email); err != nil {
			t.Logf("cleanup delete user %s: %v", email, err)
		}
	})
}

func TestRegisterIssuesUsableSession(t *testing.T) {
	svc := newService(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	user, token, err := svc.Register(context.Background(), auth.RegisterInput{
		Email: email, Password: "correct horse battery", FullName: "Ada Okafor",
	})
	if err != nil {
		t.Fatalf("Register() error: %v", err)
	}
	if token == "" {
		t.Fatal("Register() returned an empty token")
	}
	if user.PasswordHash == "correct horse battery" {
		t.Fatal("password was stored in plain text")
	}

	got, err := svc.Authenticate(context.Background(), token)
	if err != nil {
		t.Fatalf("Authenticate() error: %v", err)
	}
	if got.ID != user.ID {
		t.Errorf("Authenticate() id = %d, want %d", got.ID, user.ID)
	}
}

func TestRegisterRejectsDuplicateEmailIgnoringCase(t *testing.T) {
	svc := newService(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	if _, _, err := svc.Register(context.Background(), auth.RegisterInput{
		Email: email, Password: "correct horse battery", FullName: "Ada",
	}); err != nil {
		t.Fatalf("first Register() error: %v", err)
	}

	_, _, err := svc.Register(context.Background(), auth.RegisterInput{
		Email: strings.ToUpper(email), Password: "correct horse battery", FullName: "Ada Two",
	})
	if !errors.Is(err, auth.ErrEmailTaken) {
		t.Fatalf("second Register() error = %v, want ErrEmailTaken", err)
	}
}

func TestLogin(t *testing.T) {
	svc := newService(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	if _, _, err := svc.Register(context.Background(), auth.RegisterInput{
		Email: email, Password: "correct horse battery", FullName: "Ada",
	}); err != nil {
		t.Fatalf("Register() error: %v", err)
	}

	tests := []struct {
		name     string
		email    string
		password string
		wantErr  error
	}{
		{name: "correct credentials", email: email, password: "correct horse battery"},
		{name: "email is case-insensitive", email: strings.ToUpper(email), password: "correct horse battery"},
		{name: "wrong password", email: email, password: "wrong password", wantErr: auth.ErrInvalidCredentials},
		{name: "unknown email", email: uniqueEmail(t), password: "correct horse battery", wantErr: auth.ErrInvalidCredentials},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			user, token, err := svc.Login(context.Background(), tc.email, tc.password)

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Login() error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Login() error: %v", err)
			}
			if token == "" || user.ID == 0 {
				t.Fatal("Login() returned an empty token or user")
			}
		})
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	svc := newService(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	_, token, err := svc.Register(context.Background(), auth.RegisterInput{
		Email: email, Password: "correct horse battery", FullName: "Ada",
	})
	if err != nil {
		t.Fatalf("Register() error: %v", err)
	}

	if err := svc.Logout(context.Background(), token); err != nil {
		t.Fatalf("Logout() error: %v", err)
	}

	if _, err := svc.Authenticate(context.Background(), token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("Authenticate() after logout = %v, want ErrUnauthenticated", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	svc := newService(t)

	tests := []struct {
		name  string
		input auth.RegisterInput
		field string
	}{
		{
			name:  "invalid email",
			input: auth.RegisterInput{Email: "not-an-email", Password: "correct horse battery", FullName: "Ada"},
			field: "email",
		},
		{
			name:  "short password",
			input: auth.RegisterInput{Email: uniqueEmail(t), Password: "short", FullName: "Ada"},
			field: "password",
		},
		{
			name:  "password longer than bcrypt allows",
			input: auth.RegisterInput{Email: uniqueEmail(t), Password: strings.Repeat("x", 73), FullName: "Ada"},
			field: "password",
		},
		{
			name:  "empty full name",
			input: auth.RegisterInput{Email: uniqueEmail(t), Password: "correct horse battery", FullName: "   "},
			field: "full_name",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := svc.Register(context.Background(), tc.input)

			var validation *auth.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("Register() error = %v, want *auth.ValidationError", err)
			}
			if validation.Field != tc.field {
				t.Errorf("field = %q, want %q", validation.Field, tc.field)
			}
		})
	}
}

func TestAuthenticateRejectsEmptyAndUnknownTokens(t *testing.T) {
	svc := newService(t)

	for _, token := range []string{"", "not-a-real-token"} {
		if _, err := svc.Authenticate(context.Background(), token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("Authenticate(%q) = %v, want ErrUnauthenticated", token, err)
		}
	}
}
