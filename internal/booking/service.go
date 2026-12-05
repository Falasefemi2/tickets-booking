package booking

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

const (
	MaxSeatsPerHold   = 10
	referenceAttempts = 3
	defaultListLimit  = 20
	maxListLimit      = 100
)

var (
	ErrNotFound             = store.ErrNotFound
	ErrSeatsUnavailable     = errors.New("booking: one or more seats are unavailable")
	ErrHoldExpired          = errors.New("booking: hold is unknown, expired or already used")
	ErrScreeningNotBookable = errors.New("booking: this screening is not open for booking")
)

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

type Service struct {
	pool    *pgxpool.Pool
	store   *store.BookingStore
	catalog *store.CatalogStore
	holdTTL time.Duration
}

func NewService(pool *pgxpool.Pool, holdTTL time.Duration) *Service {
	return &Service{
		pool:    pool,
		store:   store.NewBookingStore(),
		catalog: store.NewCatalogStore(),
		holdTTL: holdTTL,
	}
}

func (s *Service) SeatMap(ctx context.Context, screeningID int64) (domain.SeatMap, error) {
	if screeningID <= 0 {
		return domain.SeatMap{}, &ValidationError{Message: "screening id must be positive"}
	}

	screening, err := s.catalog.GetScreening(ctx, s.pool, screeningID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.SeatMap{}, ErrNotFound
	}
	if err != nil {
		return domain.SeatMap{}, err
	}

	seats, err := s.store.ListScreeningSeats(ctx, s.pool, screeningID)
	if err != nil {
		return domain.SeatMap{}, err
	}

	return domain.SeatMap{
		ScreeningID:    screening.ID,
		MovieTitle:     screening.MovieTitle,
		HallName:       screening.HallName,
		CinemaName:     screening.CinemaName,
		StartsAt:       screening.StartsAt,
		BasePriceCents: screening.BasePriceCents,
		Seats:          seats,
	}, nil
}

func (s *Service) Hold(
	ctx context.Context,
	userID int64,
	screeningID int64,
	rawSeatIDs []int64,
) (domain.Hold, error) {
	if userID <= 0 {
		return domain.Hold{}, &ValidationError{Message: "authentication required"}
	}
	if screeningID <= 0 {
		return domain.Hold{}, &ValidationError{Message: "screening_id must be a positive integer"}
	}

	seatIDs, err := normalizeSeatIDs(rawSeatIDs)
	if err != nil {
		return domain.Hold{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Hold{}, fmt.Errorf("begin hold: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	screening, err := s.catalog.GetScreening(ctx, tx, screeningID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Hold{}, ErrNotFound
	}
	if err != nil {
		return domain.Hold{}, err
	}
	if screening.Status != domain.ScreeningScheduled {
		return domain.Hold{}, ErrScreeningNotBookable
	}
	if !screening.StartsAt.After(time.Now()) {
		return domain.Hold{}, ErrScreeningNotBookable
	}

	locks, err := s.store.LockSeats(ctx, tx, screeningID, seatIDs)
	if err != nil {
		return domain.Hold{}, err
	}

	if len(locks) != len(seatIDs) {
		return domain.Hold{}, ErrSeatsUnavailable
	}

	for _, lock := range locks {
		if lock.Sold {
			return domain.Hold{}, ErrSeatsUnavailable
		}
		if lock.HoldActive {
			if lock.HeldBy == nil || *lock.HeldBy != userID {
				return domain.Hold{}, ErrSeatsUnavailable
			}
		}
	}

	holdID, err := newHoldID()
	if err != nil {
		return domain.Hold{}, err
	}

	expiresAt, updated, err := s.store.TakeHold(
		ctx, tx, screeningID, seatIDs, holdID, userID, s.holdTTL,
	)
	if err != nil {
		return domain.Hold{}, err
	}
	if updated != len(seatIDs) {
		return domain.Hold{}, ErrSeatsUnavailable
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Hold{}, fmt.Errorf("commit hold: %w", err)
	}

	return domain.Hold{
		ID:          holdID,
		UserID:      userID,
		ScreeningID: screeningID,
		SeatIDs:     seatIDs,
		TotalCents:  screening.BasePriceCents * int64(len(seatIDs)),
		ExpiresAt:   expiresAt,
	}, nil
}

func (s *Service) ReleaseHold(ctx context.Context, userID int64, holdID string) error {
	if strings.TrimSpace(holdID) == "" {
		return &ValidationError{Message: "hold id is required"}
	}

	released, err := s.store.ReleaseHold(ctx, s.pool, holdID, userID)
	if err != nil {
		return err
	}
	if released == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Confirm(
	ctx context.Context,
	userID int64,
	holdID string,
) (domain.Booking, bool, error) {
	if userID <= 0 {
		return domain.Booking{}, false, &ValidationError{Message: "authentication required"}
	}
	if strings.TrimSpace(holdID) == "" {
		return domain.Booking{}, false, &ValidationError{Message: "hold_id is required"}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Booking{}, false, fmt.Errorf("begin confirm: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	seats, err := s.store.LockHoldSeats(ctx, tx, holdID, userID)
	if err != nil {
		return domain.Booking{}, false, err
	}

	if len(seats) == 0 {
		_ = tx.Rollback(context.Background())

		existing, lookupErr := s.store.GetBookingByHoldID(ctx, s.pool, holdID, userID)
		if lookupErr == nil {
			return existing, false, nil
		}
		if errors.Is(lookupErr, store.ErrNotFound) {
			return domain.Booking{}, false, ErrHoldExpired
		}
		return domain.Booking{}, false, lookupErr
	}

	screeningID := seats[0].ScreeningID
	seatIDs := make([]int64, 0, len(seats))
	for _, seat := range seats {
		if seat.ScreeningID != screeningID || !seat.Active {
			return domain.Booking{}, false, ErrHoldExpired
		}
		seatIDs = append(seatIDs, seat.SeatID)
	}

	screening, err := s.catalog.GetScreening(ctx, tx, screeningID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Booking{}, false, ErrHoldExpired
	}
	if err != nil {
		return domain.Booking{}, false, err
	}

	total := screening.BasePriceCents * int64(len(seats))

	bookingID, err := s.createBooking(ctx, tx, store.CreateBookingParams{
		UserID:      userID,
		ScreeningID: screeningID,
		TotalCents:  total,
		HoldID:      holdID,
	})
	if errors.Is(err, store.ErrHoldAlreadyBooked) {
		_ = tx.Rollback(context.Background())

		existing, lookupErr := s.store.GetBookingByHoldID(ctx, s.pool, holdID, userID)
		if lookupErr != nil {
			return domain.Booking{}, false, lookupErr
		}
		return existing, false, nil
	}
	if err != nil {
		return domain.Booking{}, false, err
	}

	if err := s.store.InsertBookingSeats(
		ctx, tx, bookingID, screeningID, seatIDs, screening.BasePriceCents,
	); err != nil {
		return domain.Booking{}, false, err
	}

	sold, err := s.store.SetSeatsSold(ctx, tx, holdID, userID, bookingID)
	if err != nil {
		return domain.Booking{}, false, err
	}
	if sold != int64(len(seats)) {
		return domain.Booking{}, false, fmt.Errorf(
			"confirm: marked %d of %d seats sold", sold, len(seats))
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Booking{}, false, fmt.Errorf("commit confirm: %w", err)
	}

	booked, err := s.store.GetBookingByID(ctx, s.pool, bookingID, userID)
	if err != nil {
		return domain.Booking{}, false, err
	}
	return booked, true, nil
}

func (s *Service) createBooking(
	ctx context.Context,
	q store.Querier,
	p store.CreateBookingParams,
) (int64, error) {
	var lastErr error

	for range referenceAttempts {
		reference, err := newReference()
		if err != nil {
			return 0, err
		}
		p.Reference = reference

		id, err := s.store.CreateBooking(ctx, q, p)
		if err == nil {
			return id, nil
		}
		lastErr = err
		if !errors.Is(err, store.ErrReferenceTaken) {
			return 0, err
		}
	}
	return 0, lastErr
}

func (s *Service) ListBookings(
	ctx context.Context,
	userID int64,
	limit, offset int,
) ([]domain.Booking, int, error) {
	limit, offset = normalizePage(limit, offset)

	bookings, err := s.store.ListBookings(ctx, s.pool, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.store.CountBookings(ctx, s.pool, userID)
	if err != nil {
		return nil, 0, err
	}
	return bookings, total, nil
}

func (s *Service) GetBooking(ctx context.Context, userID, id int64) (domain.Booking, error) {
	if id <= 0 {
		return domain.Booking{}, &ValidationError{Message: "booking id must be positive"}
	}

	booking, err := s.store.GetBookingByID(ctx, s.pool, id, userID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Booking{}, ErrNotFound
	}
	return booking, err
}

func normalizeSeatIDs(raw []int64) ([]int64, error) {
	if len(raw) == 0 {
		return nil, &ValidationError{Message: "seat_ids must contain at least one seat"}
	}

	seen := make(map[int64]struct{}, len(raw))
	seatIDs := make([]int64, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			return nil, &ValidationError{Message: "seat_ids must all be positive integers"}
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		seatIDs = append(seatIDs, id)
	}

	if len(seatIDs) > MaxSeatsPerHold {
		return nil, &ValidationError{
			Message: fmt.Sprintf("at most %d seats may be held at once", MaxSeatsPerHold),
		}
	}

	sort.Slice(seatIDs, func(i, j int) bool { return seatIDs[i] < seatIDs[j] })
	return seatIDs, nil
}

func normalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func newHoldID() (string, error) {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate hold id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func newReference() (string, error) {
	raw := make([]byte, 5)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate booking reference: %w", err)
	}
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	return "TKT-" + code, nil
}
