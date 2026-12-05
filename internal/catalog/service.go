package catalog

import (
	"context"
	"errors"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

const (
	DefaultLimit = 20
	MaxLimit     = 100
)

var ErrNotFound = store.ErrNotFound

type Page struct {
	Limit  int
	Offset int
}

func NormalizePage(limit, offset int) Page {
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return Page{Limit: limit, Offset: offset}
}

type Service struct {
	db    store.Querier
	store *store.CatalogStore
}

func NewService(db store.Querier) *Service {
	return &Service{db: db, store: store.NewCatalogStore()}
}

func (s *Service) ListCinemas(
	ctx context.Context,
	limit, offset int,
) ([]domain.Cinema, int, error) {
	p := NormalizePage(limit, offset)

	items, err := s.store.ListCinemas(ctx, s.db, p.Limit, p.Offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.store.CountCinemas(ctx, s.db)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Service) ListMovies(ctx context.Context, limit, offset int) ([]domain.Movie, int, error) {
	p := NormalizePage(limit, offset)

	items, err := s.store.ListMovies(ctx, s.db, p.Limit, p.Offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.store.CountMovies(ctx, s.db)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Service) ListScreenings(
	ctx context.Context, f domain.ScreeningFilter, limit, offset int,
) ([]domain.ScreeningView, int, error) {
	p := NormalizePage(limit, offset)

	items, err := s.store.ListScreenings(ctx, s.db, f, p.Limit, p.Offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.store.CountScreenings(ctx, s.db, f)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Service) GetScreening(ctx context.Context, id int64) (domain.ScreeningView, error) {
	screening, err := s.store.GetScreening(ctx, s.db, id)
	if errors.Is(err, store.ErrNotFound) {
		return domain.ScreeningView{}, ErrNotFound
	}
	if err != nil {
		return domain.ScreeningView{}, err
	}
	return screening, nil
}

func ScheduledFilter() domain.ScreeningFilter {
	status := domain.ScreeningScheduled
	return domain.ScreeningFilter{Status: &status}
}
