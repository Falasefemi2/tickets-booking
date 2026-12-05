package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Falasefemi2/ticket/internal/domain"
)

// CatalogStore holds the read side of the catalog.
//
// Every method takes a Querier, so a caller can run reads against a pool or
// inside a transaction. Nothing here mutates data.
type CatalogStore struct{}

func NewCatalogStore() *CatalogStore { return &CatalogStore{} }

// ---------------------------------------------------------------------------
// cinemas
// ---------------------------------------------------------------------------

func (s *CatalogStore) ListCinemas(ctx context.Context, q Querier, limit, offset int) ([]domain.Cinema, error) {
	const query = `
		SELECT id, name, city, timezone, created_at
		FROM cinemas
		ORDER BY name, id
		LIMIT $1 OFFSET $2`

	rows, err := q.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list cinemas: %w", err)
	}
	defer rows.Close()

	cinemas := make([]domain.Cinema, 0, limit)
	for rows.Next() {
		var c domain.Cinema
		if err := rows.Scan(&c.ID, &c.Name, &c.City, &c.Timezone, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan cinema: %w", err)
		}
		cinemas = append(cinemas, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list cinemas: %w", err)
	}
	return cinemas, nil
}

func (s *CatalogStore) CountCinemas(ctx context.Context, q Querier) (int, error) {
	return count(ctx, q, "SELECT count(*) FROM cinemas")
}

// ---------------------------------------------------------------------------
// movies
// ---------------------------------------------------------------------------

func (s *CatalogStore) ListMovies(ctx context.Context, q Querier, limit, offset int) ([]domain.Movie, error) {
	const query = `
		SELECT id, title, duration_minutes, COALESCE(certificate, ''), COALESCE(synopsis, ''), created_at
		FROM movies
		ORDER BY title, id
		LIMIT $1 OFFSET $2`

	rows, err := q.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list movies: %w", err)
	}
	defer rows.Close()

	movies := make([]domain.Movie, 0, limit)
	for rows.Next() {
		var m domain.Movie
		if err := rows.Scan(&m.ID, &m.Title, &m.DurationMinutes, &m.Certificate, &m.Synopsis, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan movie: %w", err)
		}
		movies = append(movies, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list movies: %w", err)
	}
	return movies, nil
}

func (s *CatalogStore) CountMovies(ctx context.Context, q Querier) (int, error) {
	return count(ctx, q, "SELECT count(*) FROM movies")
}

// ---------------------------------------------------------------------------
// screenings
// ---------------------------------------------------------------------------

const screeningFrom = `
	FROM screenings AS s
	JOIN halls   AS h ON h.id = s.hall_id
	JOIN cinemas AS c ON c.id = h.cinema_id
	JOIN movies  AS m ON m.id = s.movie_id`

const screeningColumns = `
	s.id, s.movie_id, s.hall_id, s.starts_at, s.ends_at, s.base_price_cents, s.status, s.created_at,
	m.title, m.duration_minutes, COALESCE(m.certificate, ''),
	h.name,
	c.id, c.name, c.city, c.timezone,
	(SELECT count(*) FROM screening_seats AS ss WHERE ss.screening_id = s.id)`

// ListScreenings runs one query, not one per row: the movie, hall and cinema
// names are joined in, and the seat count is a correlated subquery.
func (s *CatalogStore) ListScreenings(
	ctx context.Context, q Querier, f domain.ScreeningFilter, limit, offset int,
) ([]domain.ScreeningView, error) {
	where, args := screeningCondition(f)
	args = append(args, limit, offset)

	query := fmt.Sprintf(`
		SELECT %s
		%s
		%s
		ORDER BY s.starts_at, s.id
		LIMIT $%d OFFSET $%d`,
		screeningColumns, screeningFrom, where, len(args)-1, len(args))

	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list screenings: %w", err)
	}
	defer rows.Close()

	screenings := make([]domain.ScreeningView, 0, limit)
	for rows.Next() {
		var v domain.ScreeningView
		if err := rows.Scan(screeningViewTargets(&v)...); err != nil {
			return nil, fmt.Errorf("scan screening: %w", err)
		}
		screenings = append(screenings, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list screenings: %w", err)
	}
	return screenings, nil
}

// CountScreenings uses the same filter builder as ListScreenings, so the page
// total can never disagree with the filters.
func (s *CatalogStore) CountScreenings(ctx context.Context, q Querier, f domain.ScreeningFilter) (int, error) {
	where, args := screeningCondition(f)

	query := fmt.Sprintf("SELECT count(*) %s %s", screeningFrom, where)
	return count(ctx, q, query, args...)
}

func (s *CatalogStore) GetScreening(ctx context.Context, q Querier, id int64) (domain.ScreeningView, error) {
	query := fmt.Sprintf(`
		SELECT %s
		%s
		WHERE s.id = $1`, screeningColumns, screeningFrom)

	var v domain.ScreeningView
	if err := q.QueryRow(ctx, query, id).Scan(screeningViewTargets(&v)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ScreeningView{}, ErrNotFound
		}
		return domain.ScreeningView{}, fmt.Errorf("get screening: %w", err)
	}
	return v, nil
}

// screeningCondition renders the filter as a parameterised WHERE clause.
//
// Only static clause strings are formatted; every user value goes through
// $n placeholders. This is the safe way to build dynamic SQL.
func screeningCondition(f domain.ScreeningFilter) (string, []any) {
	var (
		clauses []string
		args    []any
	)

	add := func(clause string, value any) {
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf(clause, len(args)))
	}

	if f.CinemaID != nil {
		add("c.id = $%d", *f.CinemaID)
	}
	if f.HallID != nil {
		add("h.id = $%d", *f.HallID)
	}
	if f.MovieID != nil {
		add("m.id = $%d", *f.MovieID)
	}
	if f.From != nil {
		add("s.starts_at >= $%d", *f.From)
	}
	if f.To != nil {
		// Exclusive upper bound: a screening starting exactly at "to" is not
		// included, which keeps day pagination clean.
		add("s.starts_at < $%d", *f.To)
	}
	if f.Status != nil {
		add("s.status = $%d", string(*f.Status))
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func screeningViewTargets(v *domain.ScreeningView) []any {
	return []any{
		&v.ID, &v.MovieID, &v.HallID, &v.StartsAt, &v.EndsAt, &v.BasePriceCents, &v.Status, &v.CreatedAt,
		&v.MovieTitle, &v.MovieDurationMinutes, &v.MovieCertificate,
		&v.HallName,
		&v.CinemaID, &v.CinemaName, &v.CinemaCity, &v.CinemaTimezone,
		&v.SeatsTotal,
	}
}

func count(ctx context.Context, q Querier, query string, args ...any) (int, error) {
	var n int
	if err := q.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count: %w", err)
	}
	return n, nil
}
