package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/Falasefemi2/ticket/internal/api"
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

func newTestRouter(t *testing.T) http.Handler {
	t.Helper()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := auth.NewService(testPool(t), time.Hour, bcrypt.MinCost)

	return api.NewRouter(api.Deps{
		Logger: logger,
		DB:     testPool(t),
		Auth:   api.NewAuthHandler(svc, logger),
	})
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}

	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func uniqueEmail(t *testing.T) string {
	t.Helper()
	return "api-" + strings.ReplaceAll(t.Name(), "/", "-") + "-" + time.Now().Format("150405.000000000") + "@example.test"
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

func TestAuthFlow(t *testing.T) {
	h := newTestRouter(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	// 1. Register -> 201 + token.
	rec := doJSON(t, h, http.MethodPost, "/v1/auth/register", map[string]string{
		"email": email, "password": "correct horse battery", "full_name": "Ada Okafor",
	}, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var registered struct {
		User struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
			Role  string `json:"role"`
		} `json:"user"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &registered); err != nil {
		t.Fatalf("decode register response: %v", err)
	}
	if registered.Token == "" || registered.User.ID == 0 {
		t.Fatalf("register response missing token or user: %s", rec.Body.String())
	}
	if registered.User.Role != "customer" {
		t.Errorf("role = %q, want customer", registered.User.Role)
	}

	// 2. /me with the token -> 200.
	rec = doJSON(t, h, http.MethodGet, "/v1/auth/me", nil, registered.Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 3. Login -> 200 + a second, different token.
	rec = doJSON(t, h, http.MethodPost, "/v1/auth/login", map[string]string{
		"email": strings.ToUpper(email), "password": "correct horse battery",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var loggedIn struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loggedIn); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if loggedIn.Token == "" || loggedIn.Token == registered.Token {
		t.Error("login should issue a new session token")
	}

	// 4. Logout revokes the first token only.
	rec = doJSON(t, h, http.MethodPost, "/v1/auth/logout", nil, registered.Token)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if rec := doJSON(t, h, http.MethodGet, "/v1/auth/me", nil, registered.Token); rec.Code != http.StatusUnauthorized {
		t.Errorf("me after logout status = %d, want 401", rec.Code)
	}
	if rec := doJSON(t, h, http.MethodGet, "/v1/auth/me", nil, loggedIn.Token); rec.Code != http.StatusOK {
		t.Errorf("second session status = %d, want 200 (sessions are independent)", rec.Code)
	}
}

func TestAuthErrors(t *testing.T) {
	h := newTestRouter(t)
	email := uniqueEmail(t)
	deleteUser(t, email)

	if rec := doJSON(t, h, http.MethodPost, "/v1/auth/register", map[string]string{
		"email": email, "password": "correct horse battery", "full_name": "Ada",
	}, ""); rec.Code != http.StatusCreated {
		t.Fatalf("setup register status = %d", rec.Code)
	}

	tests := []struct {
		name       string
		method     string
		path       string
		body       any
		token      string
		wantStatus int
		wantCode   string
	}{
		{
			name: "duplicate email", method: http.MethodPost, path: "/v1/auth/register",
			body:       map[string]string{"email": email, "password": "correct horse battery", "full_name": "Ada"},
			wantStatus: http.StatusConflict, wantCode: "email_taken",
		},
		{
			name: "wrong password", method: http.MethodPost, path: "/v1/auth/login",
			body:       map[string]string{"email": email, "password": "nope nope nope"},
			wantStatus: http.StatusUnauthorized, wantCode: "invalid_credentials",
		},
		{
			name: "missing token", method: http.MethodGet, path: "/v1/auth/me",
			wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated",
		},
		{
			name: "garbage token", method: http.MethodGet, path: "/v1/auth/me",
			token: "not-a-real-token", wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated",
		},
		{
			name: "malformed json", method: http.MethodPost, path: "/v1/auth/login",
			body: "this is not json", wantStatus: http.StatusBadRequest, wantCode: "invalid_json",
		},
		{
			name: "short password", method: http.MethodPost, path: "/v1/auth/register",
			body:       map[string]string{"email": uniqueEmail(t), "password": "short", "full_name": "Ada"},
			wantStatus: http.StatusBadRequest, wantCode: "invalid_request",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, h, tc.method, tc.path, tc.body, tc.token)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}

			var envelope struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("decode error envelope: %v (body %s)", err, rec.Body.String())
			}
			if envelope.Error.Code != tc.wantCode {
				t.Errorf("error code = %q, want %q", envelope.Error.Code, tc.wantCode)
			}
		})
	}
}
