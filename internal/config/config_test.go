package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func validEnv() map[string]string {
	return map[string]string{
		"HTTP_ADDR":             ":8080",
		"LOG_LEVEL":             "info",
		"DATABASE_URL":          "postgres://cinema:cinema@localhost:5432/cinema_dev?sslmode=disable",
		"TEST_DATABASE_URL":     "postgres://cinema:cinema@localhost:5432/cinema_test?sslmode=disable",
		"DB_MAX_CONNS":          "20",
		"DB_MIN_CONNS":          "2",
		"DB_MAX_CONN_LIFETIME":  "30m",
		"DB_MAX_CONN_IDLE_TIME": "5m",
		"DB_STATEMENT_TIMEOUT":  "5s",
		"DB_LOCK_TIMEOUT":       "2s",
		"DB_IDLE_IN_TX_TIMEOUT": "10s",
		"SHUTDOWN_TIMEOUT":      "15s",
	}
}

func setEnv(t *testing.T, overrides map[string]string) {
	t.Helper()

	all := validEnv()
	for k := range all {
		all[k] = ""
	}
	for k, v := range overrides {
		all[k] = v
	}

	for k, v := range all {
		t.Setenv(k, v)
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name        string
		overrides   map[string]string
		wantErrPart []string
		check       func(t *testing.T, cfg Config)
	}{
		{
			name:      "valid configuration",
			overrides: validEnv(),
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.HTTPAddr != ":8080" {
					t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
				}
				if cfg.DB.MaxConns != 20 || cfg.DB.MinConns != 2 {
					t.Errorf("pool = %d/%d, want 20/2", cfg.DB.MaxConns, cfg.DB.MinConns)
				}
				if cfg.DB.LockTimeout != 2*time.Second {
					t.Errorf("LockTimeout = %v, want 2s", cfg.DB.LockTimeout)
				}
				if cfg.ShutdownTimeout != 15*time.Second {
					t.Errorf("ShutdownTimeout = %v, want 15s", cfg.ShutdownTimeout)
				}
				if cfg.HoldTTL != 10*time.Minute {
					t.Errorf("HoldTTL = %v, want default 10m", cfg.HoldTTL)
				}
				if cfg.LogLevel != slog.LevelInfo {
					t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
				}
			},
		},
		{
			name:      "explicit hold ttl",
			overrides: merge(validEnv(), map[string]string{"HOLD_TTL": "15m"}),
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.HoldTTL != 15*time.Minute {
					t.Errorf("HoldTTL = %v, want 15m", cfg.HoldTTL)
				}
			},
		},
		{
			name:        "zero hold ttl is rejected",
			overrides:   merge(validEnv(), map[string]string{"HOLD_TTL": "0"}),
			wantErrPart: []string{"HOLD_TTL must be greater than zero"},
		},
		{
			name:        "unparseable hold ttl is rejected",
			overrides:   merge(validEnv(), map[string]string{"HOLD_TTL": "ten minutes"}),
			wantErrPart: []string{"HOLD_TTL must be a duration"},
		},
		{
			name:        "missing DATABASE_URL",
			overrides:   merge(validEnv(), map[string]string{"DATABASE_URL": ""}),
			wantErrPart: []string{"DATABASE_URL is required"},
		},
		{
			name:        "non numeric DB_MAX_CONNS",
			overrides:   merge(validEnv(), map[string]string{"DB_MAX_CONNS": "abc"}),
			wantErrPart: []string{"DB_MAX_CONNS must be an integer"},
		},
		{
			name: "min greater than max",
			overrides: merge(
				validEnv(),
				map[string]string{"DB_MIN_CONNS": "30", "DB_MAX_CONNS": "20"},
			),
			wantErrPart: []string{"DB_MIN_CONNS (30) must not exceed DB_MAX_CONNS (20)"},
		},
		{
			name:        "zero lock timeout is rejected",
			overrides:   merge(validEnv(), map[string]string{"DB_LOCK_TIMEOUT": "0"}),
			wantErrPart: []string{"DB_LOCK_TIMEOUT must be greater than zero"},
		},
		{
			name:        "unparseable duration",
			overrides:   merge(validEnv(), map[string]string{"DB_MAX_CONN_LIFETIME": "30 minutes"}),
			wantErrPart: []string{"DB_MAX_CONN_LIFETIME must be a duration"},
		},
		{
			name:        "unknown log level",
			overrides:   merge(validEnv(), map[string]string{"LOG_LEVEL": "verbose"}),
			wantErrPart: []string{"LOG_LEVEL must be one of"},
		},
		{
			name:      "lowercase and uppercase log levels accepted",
			overrides: merge(validEnv(), map[string]string{"LOG_LEVEL": "DEBUG"}),
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.LogLevel != slog.LevelDebug {
					t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
				}
			},
		},
		{
			name:      "HTTP_ADDR defaults when empty",
			overrides: merge(validEnv(), map[string]string{"HTTP_ADDR": ""}),
			check: func(t *testing.T, cfg Config) {
				t.Helper()
				if cfg.HTTPAddr != ":8080" {
					t.Errorf("HTTPAddr = %q, want default :8080", cfg.HTTPAddr)
				}
			},
		},
		{
			name: "reports every problem at once",
			overrides: merge(
				validEnv(),
				map[string]string{"DATABASE_URL": "", "DB_MAX_CONNS": ""},
			),
			wantErrPart: []string{"DATABASE_URL is required", "DB_MAX_CONNS is required"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, tc.overrides)

			cfg, err := Load()

			if len(tc.wantErrPart) > 0 {
				if err == nil {
					t.Fatalf("Load() error = nil, want error containing %v", tc.wantErrPart)
				}
				for _, part := range tc.wantErrPart {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("error %q does not contain %q", err, part)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if tc.check != nil {
				tc.check(t, cfg)
			}
		})
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")

	content := "# comment\n\n" +
		"TICKET_TEST_A=hello\n" +
		"TICKET_TEST_B=\"quoted value\"\n" +
		"TICKET_TEST_C='single'\n" +
		"TICKET_TEST_D=already-set\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TICKET_TEST_D", "from-environment")

	if err := LoadDotEnv(path); err != nil {
		t.Fatalf("LoadDotEnv() error: %v", err)
	}

	if got := os.Getenv("TICKET_TEST_A"); got != "hello" {
		t.Errorf("TICKET_TEST_A = %q, want hello", got)
	}
	if got := os.Getenv("TICKET_TEST_B"); got != "quoted value" {
		t.Errorf("TICKET_TEST_B = %q, want quoted value", got)
	}
	if got := os.Getenv("TICKET_TEST_C"); got != "single" {
		t.Errorf("TICKET_TEST_C = %q, want single", got)
	}
	if got := os.Getenv("TICKET_TEST_D"); got != "from-environment" {
		t.Errorf("TICKET_TEST_D = %q, environment must win", got)
	}
}

func TestLoadDotEnvMissingFileIsNotAnError(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "does-not-exist")); err != nil {
		t.Fatalf("LoadDotEnv() = %v, want nil", err)
	}
}

func merge(base, overrides map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(overrides))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}
