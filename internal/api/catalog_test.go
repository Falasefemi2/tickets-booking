package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Falasefemi2/ticket/internal/api"
	"github.com/Falasefemi2/ticket/internal/catalog"
	"github.com/Falasefemi2/ticket/internal/domain"
)

// stubCatalog records what the handler passed down and returns canned data.
// This keeps HTTP tests about HTTP: status codes, query parsing, JSON shape.
type stubCatalog struct {
	cinemas    []domain.Cinema
	movies     []domain.Movie
	screenings []domain.ScreeningView
	total      int
	err        error

	gotLimit       int
	gotOffset      int
	gotFilter      domain.ScreeningFilter
	gotScreeningID int64
}

func (s *stubCatalog) ListCinemas(_ context.Context, limit, offset int) ([]domain.Cinema, int, error) {
	s.gotLimit, s.gotOffset = limit, offset
	return s.cinemas, s.total, s.err
}

func (s *stubCatalog) ListMovies(_ context.Context, limit, offset int) ([]domain.Movie, int, error) {
	s.gotLimit, s.gotOffset = limit, offset
	return s.movies, s.total, s.err
}

func (s *stubCatalog) ListScreenings(_ context.Context, f domain.ScreeningFilter, limit, offset int) ([]domain.ScreeningView, int, error) {
	s.gotLimit, s.gotOffset, s.gotFilter = limit, offset, f
	return s.screenings, s.total, s.err
}

func (s *stubCatalog) GetScreening(_ context.Context, id int64) (domain.ScreeningView, error) {
	s.gotScreeningID = id
	if s.err != nil {
		return domain.ScreeningView{}, s.err
	}
	if len(s.screenings) == 0 {
		return domain.ScreeningView{}, catalog.ErrNotFound
	}
	return s.screenings[0], nil
}

func newCatalogRouter(t *testing.T, stub *stubCatalog) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewRouter(api.Deps{
		Logger:  logger,
		DB:      okPinger{},
		Auth:    api.NewAuthHandler(nil, logger),
		Catalog: api.NewCatalogHandler(stub, logger),
	})
}

// okPinger satisfies api.Pinger for tests that never touch readiness.
type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

func sampleScreening() domain.ScreeningView {
	return domain.ScreeningView{
		Screening: domain.Screening{
			ID:             7,
			MovieID:        3,
			HallID:         2,
			StartsAt:       time.Date(2032, 6, 1, 18, 0, 0, 0, time.UTC),
			EndsAt:         time.Date(2032, 6, 1, 20, 0, 0, 0, time.UTC),
			BasePriceCents: 500000,
			Status:         domain.ScreeningScheduled,
		},
		MovieTitle:           "The Lagos Heist",
		MovieDurationMinutes: 120,
		MovieCertificate:     "PG-13",
		HallName:             "Hall A",
		CinemaID:             1,
		CinemaName:           "Silverbird Ikeja",
		CinemaCity:           "Lagos",
		CinemaTimezone:       "Africa/Lagos",
		SeatsTotal:           40,
	}
}

func TestListEndpointsShape(t *testing.T) {
	stub := &stubCatalog{
		cinemas:    []domain.Cinema{{ID: 1, Name: "Silverbird", City: "Lagos", Timezone: "Africa/Lagos"}},
		movies:     []domain.Movie{{ID: 3, Title: "The Lagos Heist", DurationMinutes: 120}},
		screenings: []domain.ScreeningView{sampleScreening()},
		total:      1,
	}
	h := newCatalogRouter(t, stub)

	tests := []struct {
		name string
		path string
	}{
		{name: "cinemas", path: "/v1/cinemas"},
		{name: "movies", path: "/v1/movies"},
		{name: "screenings", path: "/v1/screenings"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			var body struct {
				Data []json.RawMessage `json:"data"`
				Page struct {
					Limit  int `json:"limit"`
					Offset int `json:"offset"`
					Total  int `json:"total"`
				} `json:"page"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(body.Data) != 1 {
				t.Errorf("data length = %d, want 1", len(body.Data))
			}
			if body.Page.Total != 1 || body.Page.Limit != catalog.DefaultLimit {
				t.Errorf("page = %+v", body.Page)
			}
		})
	}
}

func TestScreeningsQueryParsing(t *testing.T) {
	stub := &stubCatalog{screenings: []domain.ScreeningView{sampleScreening()}, total: 1}
	h := newCatalogRouter(t, stub)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/v1/screenings?cinema_id=1&movie_id=3&from=2032-06-01T00:00:00Z&to=2032-06-02T00:00:00Z&status=all&limit=10&offset=5", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if stub.gotLimit != 10 || stub.gotOffset != 5 {
		t.Errorf("page passed down = %d/%d, want 10/5", stub.gotLimit, stub.gotOffset)
	}
	if stub.gotFilter.CinemaID == nil || *stub.gotFilter.CinemaID != 1 {
		t.Error("cinema_id was not parsed")
	}
	if stub.gotFilter.MovieID == nil || *stub.gotFilter.MovieID != 3 {
		t.Error("movie_id was not parsed")
	}
	if stub.gotFilter.From == nil || stub.gotFilter.To == nil {
		t.Error("from/to were not parsed")
	}
	if stub.gotFilter.Status != nil {
		t.Error("status=all should clear the status filter")
	}
}

func TestScreeningsDefaultStatusIsScheduled(t *testing.T) {
	stub := &stubCatalog{screenings: []domain.ScreeningView{sampleScreening()}, total: 1}
	h := newCatalogRouter(t, stub)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/screenings", nil))

	if stub.gotFilter.Status == nil || *stub.gotFilter.Status != domain.ScreeningScheduled {
		t.Errorf("default status filter = %v, want scheduled", stub.gotFilter.Status)
	}
}

func TestScreeningsInvalidQueryParams(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "limit not a number", url: "/v1/screenings?limit=abc"},
		{name: "negative offset", url: "/v1/screenings?offset=-1"},
		{name: "cinema_id not a number", url: "/v1/screenings?cinema_id=abc"},
		{name: "bad timestamp", url: "/v1/screenings?from=yesterday"},
		{name: "to before from", url: "/v1/screenings?from=2032-06-02T00:00:00Z&to=2032-06-01T00:00:00Z"},
		{name: "bad status", url: "/v1/screenings?status=soldout"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newCatalogRouter(t, &stubCatalog{})

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.url, nil))

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestGetScreening(t *testing.T) {
	stub := &stubCatalog{screenings: []domain.ScreeningView{sampleScreening()}}
	h := newCatalogRouter(t, stub)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/screenings/7", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if stub.gotScreeningID != 7 {
		t.Errorf("handler passed id %d, want 7", stub.gotScreeningID)
	}

	var body struct {
		Data struct {
			ID         int64                  `json:"id"`
			Movie      struct{ Title string } `json:"movie"`
			Hall       struct{ Name string }  `json:"hall"`
			Cinema     struct{ Name string }  `json:"cinema"`
			SeatsTotal int64                  `json:"seats_total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Data.ID != 7 || body.Data.Movie.Title != "The Lagos Heist" {
		t.Errorf("unexpected payload: %+v", body.Data)
	}
	if body.Data.SeatsTotal != 40 {
		t.Errorf("seats_total = %d, want 40", body.Data.SeatsTotal)
	}
}

func TestGetScreeningNotFound(t *testing.T) {
	h := newCatalogRouter(t, &stubCatalog{})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/screenings/7", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestCatalogInternalError(t *testing.T) {
	h := newCatalogRouter(t, &stubCatalog{err: errors.New("boom")})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/cinemas", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
