package db

import (
	"context"
	"testing"
	"time"

	"github.com/Falasefemi2/ticket/internal/config"
)

func TestNewFailsFastWhenDatabaseIsUnreachable(t *testing.T) {
	cfg := config.DBConfig{
		// Port 1 is closed; connect_timeout keeps the test quick.
		URL:              "postgres://cinema:cinema@127.0.0.1:1/cinema_dev?sslmode=disable&connect_timeout=2",
		MaxConns:         4,
		MinConns:         0,
		MaxConnLifetime:  time.Minute,
		MaxConnIdleTime:  time.Minute,
		StatementTimeout: time.Second,
		LockTimeout:      time.Second,
		IdleInTxTimeout:  time.Second,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	pool, err := New(ctx, cfg)
	elapsed := time.Since(start)

	if err == nil {
		pool.Close()
		t.Fatal("New() = nil error, want connection failure")
	}
	if elapsed > 8*time.Second {
		t.Errorf("New() took %v; it should fail fast, not hang", elapsed)
	}
}

func TestMilliseconds(t *testing.T) {
	tests := []struct {
		in   time.Duration
		want string
	}{
		{time.Second, "1000"},
		{2 * time.Second, "2000"},
		{30 * time.Minute, "1800000"},
		{1500 * time.Millisecond, "1500"},
	}
	for _, tc := range tests {
		if got := millis(tc.in); got != tc.want {
			t.Errorf("millis(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
