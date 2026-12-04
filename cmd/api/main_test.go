package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Falasefemi2/ticket/internal/config"
)

// TestRunShutsDownOnContextCancel exercises the real composition root:
// connect, migrate, serve, then drain and return cleanly when the signal
// context is cancelled.
func TestRunShutsDownOnContextCancel(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping database-backed test")
	}

	addr := freeAddr(t)

	cfg := config.Config{
		HTTPAddr: addr,
		DB: config.DBConfig{
			URL:              dsn,
			MaxConns:         4,
			MinConns:         0,
			MaxConnLifetime:  time.Minute,
			MaxConnIdleTime:  time.Minute,
			StatementTimeout: 5 * time.Second,
			LockTimeout:      2 * time.Second,
			IdleInTxTimeout:  10 * time.Second,
		},
		ShutdownTimeout: 5 * time.Second,
		LogLevel:        slog.LevelError,
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errc := make(chan error, 1)
	go func() { errc <- run(ctx, cfg, logger) }()

	waitUntilServing(t, "http://"+addr+"/healthz")

	// Cancelling the context is what a Ctrl+C does in main.
	cancel()

	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("run() = %v, want nil after graceful shutdown", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run() did not return within 15s of context cancellation")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return addr
}

func waitUntilServing(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("server never became healthy at %s", url)
}
