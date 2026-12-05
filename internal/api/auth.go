package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Falasefemi2/ticket/internal/auth"
	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/platform/httpx"
)

const maxBodyBytes = 1 << 20 // 1 MiB

type AuthHandler struct {
	svc    *auth.Service
	logger *slog.Logger
}

func NewAuthHandler(svc *auth.Service, logger *slog.Logger) *AuthHandler {
	return &AuthHandler{svc: svc, logger: logger}
}

type userDTO struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	FullName  string    `json:"full_name"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func newUserDTO(u domain.User) userDTO {
	return userDTO{
		ID:        u.ID,
		Email:     u.Email,
		FullName:  u.FullName,
		Role:      string(u.Role),
		CreatedAt: u.CreatedAt.UTC(),
	}
}

type authResponse struct {
	User  userDTO `json:"user"`
	Token string  `json:"token"`
}

func (h *AuthHandler) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		FullName string `json:"full_name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	user, token, err := h.svc.Register(r.Context(), auth.RegisterInput{
		Email:    req.Email,
		Password: req.Password,
		FullName: req.FullName,
	})
	if err != nil {
		h.writeAuthError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, authResponse{User: newUserDTO(user), Token: token})
}

func (h *AuthHandler) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	user, token, err := h.svc.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		h.writeAuthError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, authResponse{User: newUserDTO(user), Token: token})
}

func (h *AuthHandler) logout(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	if err := h.svc.Logout(r.Context(), info.Token); err != nil {
		h.writeAuthError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) me(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]userDTO{"user": newUserDTO(info.User)})
}

func (h *AuthHandler) writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	var validation *auth.ValidationError

	switch {
	case errors.As(err, &validation):
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request", validation.Error())
	case errors.Is(err, auth.ErrEmailTaken):
		httpx.WriteError(
			w,
			http.StatusConflict,
			"email_taken",
			"an account with this email already exists",
		)
	case errors.Is(err, auth.ErrInvalidCredentials):
		httpx.WriteError(
			w,
			http.StatusUnauthorized,
			"invalid_credentials",
			"email or password is incorrect",
		)
	case errors.Is(err, auth.ErrUnauthenticated):
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
	default:
		h.logger.ErrorContext(r.Context(), "auth request failed",
			slog.Any("error", err),
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
		)
		httpx.WriteError(
			w,
			http.StatusInternalServerError,
			"internal_error",
			"internal server error",
		)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		httpx.WriteError(
			w,
			http.StatusBadRequest,
			"invalid_json",
			"request body must be a valid JSON object",
		)
		return false
	}

	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httpx.WriteError(
			w,
			http.StatusBadRequest,
			"invalid_json",
			"request body must contain a single JSON object",
		)
		return false
	}
	return true
}
