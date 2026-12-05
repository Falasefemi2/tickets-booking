package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/platform/httpx"
)

type authContextKey struct{}

type AuthInfo struct {
	User  domain.User
	Token string
}

func AuthFrom(ctx context.Context) (AuthInfo, bool) {
	info, ok := ctx.Value(authContextKey{}).(AuthInfo)
	return info, ok
}

func (h *AuthHandler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			httpx.WriteError(
				w,
				http.StatusUnauthorized,
				"unauthenticated",
				"missing or malformed bearer token",
			)
			return
		}

		user, err := h.svc.Authenticate(r.Context(), token)
		if err != nil {
			h.writeAuthError(w, r, err)
			return
		}

		ctx := context.WithValue(r.Context(), authContextKey{}, AuthInfo{User: user, Token: token})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func bearerToken(r *http.Request) (string, bool) {
	const prefix = "Bearer "

	header := r.Header.Get("Authorization")
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}

	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}
