package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/Falasefemi2/ticket/internal/platform/httpx"
)

const readinessTimeout = time.Second

type Pinger interface {
	Ping(ctx context.Context) error
}

func NewRouter(logger *slog.Logger, db Pinger) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /readyz", handleReady(db))

	return httpx.Chain(mux,
		httpx.RequestID(),
		httpx.AccessLog(logger),
		httpx.Recoverer(logger),
	)
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func handleReady(db Pinger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "not_ready", "database unreachable")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
