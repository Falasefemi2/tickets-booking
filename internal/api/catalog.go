package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Falasefemi2/ticket/internal/catalog"
	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/platform/httpx"
)

// CatalogService is the read surface the HTTP layer needs, so handlers can be
// tested with a stub and stay free of SQL.
type CatalogService interface {
	ListCinemas(ctx context.Context, limit, offset int) ([]domain.Cinema, int, error)
	ListMovies(ctx context.Context, limit, offset int) ([]domain.Movie, int, error)
	ListScreenings(ctx context.Context, f domain.ScreeningFilter, limit, offset int) ([]domain.ScreeningView, int, error)
	GetScreening(ctx context.Context, id int64) (domain.ScreeningView, error)
}

type CatalogHandler struct {
	svc    CatalogService
	logger *slog.Logger
}

func NewCatalogHandler(svc CatalogService, logger *slog.Logger) *CatalogHandler {
	return &CatalogHandler{svc: svc, logger: logger}
}

// ---------------------------------------------------------------------------
// wire types
// ---------------------------------------------------------------------------

type cinemaDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	City     string `json:"city"`
	Timezone string `json:"timezone"`
}

type movieDTO struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	DurationMinutes int    `json:"duration_minutes"`
	Certificate     string `json:"certificate"`
	Synopsis        string `json:"synopsis"`
}

type movieSummaryDTO struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	DurationMinutes int    `json:"duration_minutes"`
	Certificate     string `json:"certificate"`
}

type hallSummaryDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type cinemaSummaryDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	City     string `json:"city"`
	Timezone string `json:"timezone"`
}

type screeningDTO struct {
	ID             int64            `json:"id"`
	Movie          movieSummaryDTO  `json:"movie"`
	Hall           hallSummaryDTO   `json:"hall"`
	Cinema         cinemaSummaryDTO `json:"cinema"`
	StartsAt       time.Time        `json:"starts_at"`
	EndsAt         time.Time        `json:"ends_at"`
	BasePriceCents int64            `json:"base_price_cents"`
	Status         string           `json:"status"`
	SeatsTotal     int64            `json:"seats_total"`
}

type pageDTO struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Total  int `json:"total"`
}

type listResponse[T any] struct {
	Data []T     `json:"data"`
	Page pageDTO `json:"page"`
}

type itemResponse[T any] struct {
	Data T `json:"data"`
}

// ---------------------------------------------------------------------------
// handlers
// ---------------------------------------------------------------------------

func (h *CatalogHandler) listCinemas(w http.ResponseWriter, r *http.Request) {
	page, err := parsePage(r)
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	items, total, err := h.svc.ListCinemas(r.Context(), page.Limit, page.Offset)
	if err != nil {
		h.writeCatalogError(w, r, err)
		return
	}

	data := make([]cinemaDTO, 0, len(items))
	for _, c := range items {
		data = append(data, cinemaDTO{ID: c.ID, Name: c.Name, City: c.City, Timezone: c.Timezone})
	}
	writeList(w, data, page, total)
}

func (h *CatalogHandler) listMovies(w http.ResponseWriter, r *http.Request) {
	page, err := parsePage(r)
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	items, total, err := h.svc.ListMovies(r.Context(), page.Limit, page.Offset)
	if err != nil {
		h.writeCatalogError(w, r, err)
		return
	}

	data := make([]movieDTO, 0, len(items))
	for _, m := range items {
		data = append(data, movieDTO{
			ID: m.ID, Title: m.Title, DurationMinutes: m.DurationMinutes,
			Certificate: m.Certificate, Synopsis: m.Synopsis,
		})
	}
	writeList(w, data, page, total)
}

func (h *CatalogHandler) listScreenings(w http.ResponseWriter, r *http.Request) {
	page, err := parsePage(r)
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	filter, err := parseScreeningFilter(r)
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	items, total, err := h.svc.ListScreenings(r.Context(), filter, page.Limit, page.Offset)
	if err != nil {
		h.writeCatalogError(w, r, err)
		return
	}

	writeList(w, newScreeningDTOs(items), page, total)
}

func (h *CatalogHandler) getScreening(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeBadRequest(w, errors.New("id must be a positive integer"))
		return
	}

	screening, err := h.svc.GetScreening(r.Context(), id)
	if err != nil {
		h.writeCatalogError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, itemResponse[screeningDTO]{Data: newScreeningDTO(screening)})
}

// ---------------------------------------------------------------------------
// query parsing
// ---------------------------------------------------------------------------

func parsePage(r *http.Request) (catalog.Page, error) {
	var (
		limit  = catalog.DefaultLimit
		offset = 0
	)

	q := r.URL.Query()

	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return catalog.Page{}, fmt.Errorf("limit must be a non-negative integer, got %q", raw)
		}
		limit = n
	}

	if raw := q.Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return catalog.Page{}, fmt.Errorf("offset must be a non-negative integer, got %q", raw)
		}
		offset = n
	}

	return catalog.NormalizePage(limit, offset), nil
}

func parseScreeningFilter(r *http.Request) (domain.ScreeningFilter, error) {
	q := r.URL.Query()

	// Default to bookable screenings only; status=all opts out.
	status := domain.ScreeningScheduled
	filter := domain.ScreeningFilter{Status: &status}

	for _, idFilter := range []struct {
		name string
		dst  **int64
	}{
		{"cinema_id", &filter.CinemaID},
		{"hall_id", &filter.HallID},
		{"movie_id", &filter.MovieID},
	} {
		raw := q.Get(idFilter.name)
		if raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return domain.ScreeningFilter{}, fmt.Errorf("%s must be a positive integer, got %q", idFilter.name, raw)
		}
		*idFilter.dst = &n
	}

	for _, timeFilter := range []struct {
		name string
		dst  **time.Time
	}{
		{"from", &filter.From},
		{"to", &filter.To},
	} {
		raw := q.Get(timeFilter.name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return domain.ScreeningFilter{}, fmt.Errorf("%s must be an RFC3339 timestamp, got %q", timeFilter.name, raw)
		}
		*timeFilter.dst = &t
	}

	if filter.From != nil && filter.To != nil && !filter.To.After(*filter.From) {
		return domain.ScreeningFilter{}, errors.New("to must be after from")
	}

	if raw := q.Get("status"); raw != "" {
		switch raw {
		case "all":
			filter.Status = nil
		case string(domain.ScreeningScheduled):
			filter.Status = &status
		case string(domain.ScreeningCancelled):
			cancelled := domain.ScreeningCancelled
			filter.Status = &cancelled
		default:
			return domain.ScreeningFilter{}, fmt.Errorf(
				"status must be one of scheduled, cancelled, all; got %q", raw)
		}
	}

	return filter, nil
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func newScreeningDTOs(items []domain.ScreeningView) []screeningDTO {
	out := make([]screeningDTO, 0, len(items))
	for _, v := range items {
		out = append(out, newScreeningDTO(v))
	}
	return out
}

func newScreeningDTO(v domain.ScreeningView) screeningDTO {
	return screeningDTO{
		ID: v.ID,
		Movie: movieSummaryDTO{
			ID: v.MovieID, Title: v.MovieTitle,
			DurationMinutes: v.MovieDurationMinutes, Certificate: v.MovieCertificate,
		},
		Hall: hallSummaryDTO{ID: v.HallID, Name: v.HallName},
		Cinema: cinemaSummaryDTO{
			ID: v.CinemaID, Name: v.CinemaName,
			City: v.CinemaCity, Timezone: v.CinemaTimezone,
		},
		StartsAt:       v.StartsAt.UTC(),
		EndsAt:         v.EndsAt.UTC(),
		BasePriceCents: v.BasePriceCents,
		Status:         string(v.Status),
		SeatsTotal:     v.SeatsTotal,
	}
}

func writeList[T any](w http.ResponseWriter, data []T, page catalog.Page, total int) {
	if data == nil {
		data = []T{} // encode [] rather than null
	}
	httpx.WriteJSON(w, http.StatusOK, listResponse[T]{
		Data: data,
		Page: pageDTO{Limit: page.Limit, Offset: page.Offset, Total: total},
	})
}

func writeBadRequest(w http.ResponseWriter, err error) {
	httpx.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
}

func (h *CatalogHandler) writeCatalogError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, catalog.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}

	h.logger.ErrorContext(r.Context(), "catalog request failed",
		slog.Any("error", err),
		slog.String("request_id", httpx.RequestIDFrom(r.Context())),
	)
	httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}
