package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

type catalogFixture struct {
	cinemaID    int64
	hallID      int64
	movieID     int64
	screeningID int64
}

func newCatalogFixture(
	t *testing.T,
	ctx context.Context,
	tx pgx.Tx,
	startsAt time.Time,
) catalogFixture {
	t.Helper()

	var f catalogFixture

	f.cinemaID = mustID(t, ctx, tx,
		`INSERT INTO cinemas (name, city) VALUES ('Catalog Cinema', 'Lagos') RETURNING id`)
	f.hallID = mustID(t, ctx, tx,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Screen 1') RETURNING id`, f.cinemaID)

	f.movieID = mustID(t, ctx, tx,
		`INSERT INTO movies (title, duration_minutes, certificate)
		 VALUES ('Catalog Movie', 110, 'PG') RETURNING id`)

	f.screeningID = mustID(t, ctx, tx,
		`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
		 VALUES ($1, $2, $3, $4, 500000) RETURNING id`,
		f.movieID, f.hallID, startsAt, startsAt.Add(2*time.Hour))

	if _, err := tx.Exec(ctx, `
		INSERT INTO seats (hall_id, row_label, seat_number)
		VALUES ($1, 'A', 1), ($1, 'A', 2)`, f.hallID); err != nil {
		t.Fatalf("insert seats: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO screening_seats (screening_id, seat_id, hall_id)
		SELECT $1, seat.id, $2 FROM seats AS seat WHERE seat.hall_id = $2`,
		f.screeningID, f.hallID); err != nil {
		t.Fatalf("insert inventory: %v", err)
	}

	return f
}

func TestCatalogListCinemasAndMovies(t *testing.T) {
	ctx, tx := beginTx(t)
	cs := store.NewCatalogStore()

	f := newCatalogFixture(t, ctx, tx, time.Date(2032, 1, 1, 18, 0, 0, 0, time.UTC))

	cinemas, err := cs.ListCinemas(ctx, tx, 50, 0)
	if err != nil {
		t.Fatalf("ListCinemas() error: %v", err)
	}
	if !containsCinema(cinemas, f.cinemaID) {
		t.Errorf("ListCinemas() did not include cinema %d", f.cinemaID)
	}

	movies, err := cs.ListMovies(ctx, tx, 50, 0)
	if err != nil {
		t.Fatalf("ListMovies() error: %v", err)
	}
	if !containsMovie(movies, f.movieID) {
		t.Errorf("ListMovies() did not include movie %d", f.movieID)
	}
}

func TestCatalogListScreeningsJoinsAndCounts(t *testing.T) {
	ctx, tx := beginTx(t)
	cs := store.NewCatalogStore()

	start := time.Date(2032, 2, 1, 18, 0, 0, 0, time.UTC)
	f := newCatalogFixture(t, ctx, tx, start)

	status := domain.ScreeningScheduled
	items, err := cs.ListScreenings(ctx, tx, domain.ScreeningFilter{
		MovieID: &f.movieID, Status: &status,
	}, 50, 0)
	if err != nil {
		t.Fatalf("ListScreenings() error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("ListScreenings() returned %d items, want 1", len(items))
	}

	got := items[0]
	if got.MovieTitle != "Catalog Movie" {
		t.Errorf("MovieTitle = %q", got.MovieTitle)
	}
	if got.HallName != "Screen 1" {
		t.Errorf("HallName = %q", got.HallName)
	}
	if got.CinemaName != "Catalog Cinema" {
		t.Errorf("CinemaName = %q", got.CinemaName)
	}
	if got.CinemaID != f.cinemaID {
		t.Errorf("CinemaID = %d, want %d", got.CinemaID, f.cinemaID)
	}
	if got.SeatsTotal != 2 {
		t.Errorf("SeatsTotal = %d, want 2", got.SeatsTotal)
	}
	if !got.StartsAt.Equal(start) {
		t.Errorf("StartsAt = %v, want %v", got.StartsAt, start)
	}

	total, err := cs.CountScreenings(
		ctx,
		tx,
		domain.ScreeningFilter{MovieID: &f.movieID, Status: &status},
	)
	if err != nil {
		t.Fatalf("CountScreenings() error: %v", err)
	}
	if total != 1 {
		t.Errorf("CountScreenings() = %d, want 1", total)
	}
}

func TestCatalogScreeningFilters(t *testing.T) {
	ctx, tx := beginTx(t)
	cs := store.NewCatalogStore()

	start := time.Date(2032, 3, 1, 18, 0, 0, 0, time.UTC)
	f := newCatalogFixture(t, ctx, tx, start)

	before := start.Add(-time.Hour)
	after := start.Add(time.Hour)
	cancelled := domain.ScreeningCancelled
	scheduled := domain.ScreeningScheduled

	tests := []struct {
		name      string
		filter    domain.ScreeningFilter
		wantCount int
	}{
		{
			name:      "by movie",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, MovieID: &f.movieID},
			wantCount: 1,
		},
		{name: "by cinema", filter: domain.ScreeningFilter{CinemaID: &f.cinemaID}, wantCount: 1},
		{
			name:      "by hall",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, HallID: &f.hallID},
			wantCount: 1,
		},
		{
			name:      "from before start",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, From: &before},
			wantCount: 1,
		},
		{
			name:      "from after start",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, From: &after},
			wantCount: 0,
		},
		{
			name:      "to after start",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, To: &after},
			wantCount: 1,
		},
		{
			name:      "to before start (exclusive upper bound)",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, To: &before},
			wantCount: 0,
		},
		{
			name:      "scheduled only",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, Status: &scheduled},
			wantCount: 1,
		},
		{
			name:      "cancelled only",
			filter:    domain.ScreeningFilter{CinemaID: &f.cinemaID, Status: &cancelled},
			wantCount: 0,
		},
		{name: "any status", filter: domain.ScreeningFilter{CinemaID: &f.cinemaID}, wantCount: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items, err := cs.ListScreenings(ctx, tx, tc.filter, 50, 0)
			if err != nil {
				t.Fatalf("ListScreenings() error: %v", err)
			}
			if len(items) != tc.wantCount {
				t.Errorf("returned %d screenings, want %d", len(items), tc.wantCount)
			}

			total, err := cs.CountScreenings(ctx, tx, tc.filter)
			if err != nil {
				t.Fatalf("CountScreenings() error: %v", err)
			}
			if total != tc.wantCount {
				t.Errorf("CountScreenings() = %d, want %d", total, tc.wantCount)
			}

			for _, item := range items {
				if tc.filter.MovieID != nil && item.MovieID != *tc.filter.MovieID {
					t.Errorf("item movie %d does not match filter", item.MovieID)
				}
				if tc.filter.CinemaID != nil && item.CinemaID != *tc.filter.CinemaID {
					t.Errorf("item cinema %d does not match filter", item.CinemaID)
				}
			}
		})
	}
}

func TestCatalogPagination(t *testing.T) {
	ctx, tx := beginTx(t)
	cs := store.NewCatalogStore()

	start := time.Date(2032, 4, 1, 18, 0, 0, 0, time.UTC)
	f := newCatalogFixture(t, ctx, tx, start)

	hall2 := mustID(t, ctx, tx,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Screen 2') RETURNING id`, f.cinemaID)
	for i := range 2 {
		mustID(t, ctx, tx,
			`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
			 VALUES ($1, $2, $3, $4, 400000) RETURNING id`,
			f.movieID, hall2, start.Add(time.Duration(i+1)*24*time.Hour),
			start.Add(time.Duration(i+1)*24*time.Hour+2*time.Hour))
	}

	first, err := cs.ListScreenings(ctx, tx, domain.ScreeningFilter{}, 1, 0)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	second, err := cs.ListScreenings(ctx, tx, domain.ScreeningFilter{}, 1, 1)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}

	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("page sizes = %d/%d, want 1/1", len(first), len(second))
	}
	if first[0].ID == second[0].ID {
		t.Error("offset pagination returned the same row twice")
	}
	if !first[0].StartsAt.Before(second[0].StartsAt) {
		t.Error("screenings are not ordered by starts_at")
	}
}

func TestCatalogGetScreening(t *testing.T) {
	ctx, tx := beginTx(t)
	cs := store.NewCatalogStore()

	f := newCatalogFixture(t, ctx, tx, time.Date(2032, 5, 1, 18, 0, 0, 0, time.UTC))

	got, err := cs.GetScreening(ctx, tx, f.screeningID)
	if err != nil {
		t.Fatalf("GetScreening() error: %v", err)
	}
	if got.ID != f.screeningID || got.SeatsTotal != 2 {
		t.Errorf("GetScreening() = %+v", got)
	}

	if _, err := cs.GetScreening(ctx, tx, 99999999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetScreening(unknown) = %v, want ErrNotFound", err)
	}
}

func containsCinema(items []domain.Cinema, id int64) bool {
	for _, c := range items {
		if c.ID == id {
			return true
		}
	}
	return false
}

func containsMovie(items []domain.Movie, id int64) bool {
	for _, m := range items {
		if m.ID == id {
			return true
		}
	}
	return false
}
