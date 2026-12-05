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

type Deps struct {
	Logger  *slog.Logger
	DB      Pinger
	Auth    *AuthHandler
	Catalog *CatalogHandler
}

func NewRouter(d Deps) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /readyz", handleReady(d.DB))

	mux.HandleFunc("POST /v1/auth/register", d.Auth.register)
	mux.HandleFunc("POST /v1/auth/login", d.Auth.login)
	mux.Handle("POST /v1/auth/logout", d.Auth.requireAuth(http.HandlerFunc(d.Auth.logout)))
	mux.Handle("GET /v1/auth/me", d.Auth.requireAuth(http.HandlerFunc(d.Auth.me)))

	mux.HandleFunc("GET /v1/cinemas", d.Catalog.listCinemas)
	mux.HandleFunc("GET /v1/movies", d.Catalog.listMovies)
	mux.HandleFunc("GET /v1/screenings", d.Catalog.listScreenings)
	mux.HandleFunc("GET /v1/screenings/{id}", d.Catalog.getScreening)

	return httpx.Chain(mux,
		httpx.RequestID(),
		httpx.AccessLog(d.Logger),
		httpx.Recoverer(d.Logger),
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
