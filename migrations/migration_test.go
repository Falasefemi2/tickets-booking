package migrations

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlan(t *testing.T) {
	tests := []struct {
		name        string
		files       fstest.MapFS
		wantOrder   []int64
		wantErrPart string
	}{
		{
			name: "orders numerically, not lexicographically",
			files: fstest.MapFS{
				"0002_second.sql": &fstest.MapFile{Data: []byte("select 1")},
				"0010_tenth.sql":  &fstest.MapFile{Data: []byte("select 1")},
				"0001_first.sql":  &fstest.MapFile{Data: []byte("select 1")},
			},
			wantOrder: []int64{1, 2, 10},
		},
		{
			name: "rejects duplicate versions",
			files: fstest.MapFS{
				"0001_one.sql": &fstest.MapFile{Data: []byte("select 1")},
				"0001_two.sql": &fstest.MapFile{Data: []byte("select 1")},
			},
			wantErrPart: "duplicate migration version 1",
		},
		{
			name: "rejects badly named files",
			files: fstest.MapFS{
				"init.sql": &fstest.MapFile{Data: []byte("select 1")},
			},
			wantErrPart: "expected NNNN_name.sql",
		},
		{
			name: "ignores directories",
			files: fstest.MapFS{
				"sub":            &fstest.MapFile{Mode: fs.ModeDir},
				"0001_first.sql": &fstest.MapFile{Data: []byte("select 1")},
			},
			wantOrder: []int64{1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := plan(tc.files)

			if tc.wantErrPart != "" {
				if err == nil {
					t.Fatalf("plan() error = nil, want error containing %q", tc.wantErrPart)
				}
				if !strings.Contains(err.Error(), tc.wantErrPart) {
					t.Errorf("error %q does not contain %q", err, tc.wantErrPart)
				}
				return
			}

			if err != nil {
				t.Fatalf("plan() unexpected error: %v", err)
			}
			if len(got) != len(tc.wantOrder) {
				t.Fatalf("plan() returned %d migrations, want %d", len(got), len(tc.wantOrder))
			}
			for i, want := range tc.wantOrder {
				if got[i].version != want {
					t.Errorf("plan()[%d].version = %d, want %d", i, got[i].version, want)
				}
			}
		})
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resetMigrations(t, ctx, pool)

	if err := Apply(ctx, pool); err != nil {
		t.Fatalf("first Apply() error: %v", err)
	}
	if err := Apply(ctx, pool); err != nil {
		t.Fatalf("second Apply() error: %v", err)
	}

	expected, err := plan(files)
	if err != nil {
		t.Fatalf("plan(): %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if count != len(expected) {
		t.Errorf("schema_migrations has %d rows, want %d", count, len(expected))
	}
}

func TestApplyConcurrentRunners(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resetMigrations(t, ctx, pool)

	errc := make(chan error, 2)
	for range 2 {
		go func() { errc <- Apply(ctx, pool) }()
	}
	for range 2 {
		if err := <-errc; err != nil {
			t.Errorf("concurrent Apply() error: %v", err)
		}
	}

	expected, err := plan(files)
	if err != nil {
		t.Fatalf("plan(): %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if count != len(expected) {
		t.Errorf("schema_migrations has %d rows after concurrent run, want %d", count, len(expected))
	}
}

// testPool connects to TEST_DATABASE_URL and skips when it is not configured,
// so unit tests still run on a machine without a database.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping database-backed test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func resetMigrations(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, "DROP TABLE IF EXISTS schema_migrations"); err != nil {
		t.Fatalf("reset schema_migrations: %v", err)
	}
}
