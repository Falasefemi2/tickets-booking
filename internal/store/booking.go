package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Falasefemi2/ticket/internal/domain"
)

type BookingStore struct{}

func NewBookingStore() *BookingStore { return &BookingStore{} }

func (s *BookingStore) ListScreeningSeats(
	ctx context.Context,
	q Querier,
	screeningID int64,
) ([]domain.ScreeningSeatView, error) {
	const query = `
		SELECT seat.id,
		       seat.row_label,
		       seat.seat_number,
		       seat.seat_type,
		       CASE
		           WHEN ss.sold_booking_id IS NOT NULL THEN 'sold'
		           WHEN ss.hold_id IS NOT NULL AND ss.hold_expires_at > now() THEN 'held'
		           ELSE 'available'
		       END AS status,
		       screen.base_price_cents
		FROM screening_seats AS ss
		JOIN seats      AS seat   ON seat.id = ss.seat_id
		JOIN screenings AS screen ON screen.id = ss.screening_id
		WHERE ss.screening_id = $1
		ORDER BY seat.row_label, seat.seat_number`

	rows, err := q.Query(ctx, query, screeningID)
	if err != nil {
		return nil, fmt.Errorf("list screening seats: %w", err)
	}
	defer rows.Close()

	seats := make([]domain.ScreeningSeatView, 0, 64)
	for rows.Next() {
		var (
			v      domain.ScreeningSeatView
			typ    string
			status string
		)
		if err := rows.Scan(
			&v.SeatID, &v.RowLabel, &v.SeatNumber, &typ, &status, &v.PriceCents,
		); err != nil {
			return nil, fmt.Errorf("scan screening seat: %w", err)
		}
		v.SeatType = domain.SeatType(typ)
		v.Status = domain.SeatStatus(status)
		seats = append(seats, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list screening seats: %w", err)
	}
	return seats, nil
}

type SeatLock struct {
	SeatID        int64
	Sold          bool
	HoldID        *string
	HeldBy        *int64
	HoldExpiresAt *time.Time
	HoldActive    bool
}

func (s *BookingStore) LockSeats(
	ctx context.Context,
	q Querier,
	screeningID int64,
	seatIDs []int64,
) ([]SeatLock, error) {
	const query = `
		SELECT ss.seat_id,
		       (ss.sold_booking_id IS NOT NULL) AS sold,
		       ss.hold_id,
		       ss.held_by,
		       ss.hold_expires_at,
		       (ss.hold_id IS NOT NULL AND ss.hold_expires_at > now()) AS hold_active
		FROM screening_seats AS ss
		WHERE ss.screening_id = $1
		  AND ss.seat_id = ANY($2::bigint[])
		ORDER BY ss.seat_id
		FOR UPDATE`

	rows, err := q.Query(ctx, query, screeningID, seatIDs)
	if err != nil {
		return nil, fmt.Errorf("lock seats: %w", err)
	}
	defer rows.Close()

	locks := make([]SeatLock, 0, len(seatIDs))
	for rows.Next() {
		var l SeatLock
		if err := rows.Scan(
			&l.SeatID, &l.Sold, &l.HoldID, &l.HeldBy, &l.HoldExpiresAt, &l.HoldActive,
		); err != nil {
			return nil, fmt.Errorf("scan seat lock: %w", err)
		}
		locks = append(locks, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock seats: %w", err)
	}
	return locks, nil
}

func (s *BookingStore) TakeHold(
	ctx context.Context,
	q Querier,
	screeningID int64,
	seatIDs []int64,
	holdID string,
	userID int64,
	ttl time.Duration,
) (expiresAt time.Time, updated int, err error) {
	const query = `
		UPDATE screening_seats
		SET hold_id         = $3,
		    held_by         = $4,
		    hold_expires_at = now() + make_interval(secs => $5)
		WHERE screening_id = $1
		  AND seat_id = ANY($2::bigint[])
		  AND sold_booking_id IS NULL
		  -- Free, expired, or already mine: a retry by the same customer
		  -- refreshes their own hold instead of failing.
		  AND (hold_id IS NULL OR hold_expires_at <= now() OR held_by = $4)
		RETURNING hold_expires_at`

	rows, err := q.Query(ctx, query, screeningID, seatIDs, holdID, userID, ttl.Seconds())
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("take hold: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return time.Time{}, 0, fmt.Errorf("scan hold expiry: %w", err)
		}
		if updated == 0 {
			expiresAt = t
		}
		updated++
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, 0, fmt.Errorf("take hold: %w", err)
	}
	return expiresAt, updated, nil
}

func (s *BookingStore) ReleaseHold(
	ctx context.Context,
	q Querier,
	holdID string,
	userID int64,
) (int64, error) {
	const query = `
		UPDATE screening_seats
		SET hold_id = NULL, held_by = NULL, hold_expires_at = NULL
		WHERE hold_id = $1 AND held_by = $2 AND sold_booking_id IS NULL`

	tag, err := q.Exec(ctx, query, holdID, userID)
	if err != nil {
		return 0, fmt.Errorf("release hold: %w", err)
	}
	return tag.RowsAffected(), nil
}

type HoldSeat struct {
	ScreeningID   int64
	SeatID        int64
	HoldExpiresAt time.Time
	Active        bool
}

func (s *BookingStore) LockHoldSeats(
	ctx context.Context,
	q Querier,
	holdID string,
	userID int64,
) ([]HoldSeat, error) {
	const query = `
		SELECT screening_id,
		       seat_id,
		       hold_expires_at,
		       (hold_expires_at > now()) AS active
		FROM screening_seats
		WHERE hold_id = $1 AND held_by = $2
		ORDER BY seat_id
		FOR UPDATE`

	rows, err := q.Query(ctx, query, holdID, userID)
	if err != nil {
		return nil, fmt.Errorf("lock hold seats: %w", err)
	}
	defer rows.Close()

	seats := make([]HoldSeat, 0, 8)
	for rows.Next() {
		var hs HoldSeat
		if err := rows.Scan(
			&hs.ScreeningID,
			&hs.SeatID,
			&hs.HoldExpiresAt,
			&hs.Active,
		); err != nil {
			return nil, fmt.Errorf("scan hold seat: %w", err)
		}
		seats = append(seats, hs)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lock hold seats: %w", err)
	}
	return seats, nil
}

type CreateBookingParams struct {
	Reference   string
	UserID      int64
	ScreeningID int64
	TotalCents  int64
	HoldID      string
}

func (s *BookingStore) CreateBooking(
	ctx context.Context,
	q Querier,
	p CreateBookingParams,
) (int64, error) {
	const query = `
		INSERT INTO bookings (reference, user_id, screening_id, status, total_cents, hold_id)
		VALUES ($1, $2, $3, 'confirmed', $4, $5)
		RETURNING id`

	var id int64
	err := q.QueryRow(ctx, query,
		p.Reference, p.UserID, p.ScreeningID, p.TotalCents, p.HoldID,
	).Scan(&id)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "bookings_hold_id_key":
			return 0, ErrHoldAlreadyBooked
		case "bookings_reference_key":
			return 0, ErrReferenceTaken
		}
	}
	if err != nil {
		return 0, fmt.Errorf("create booking: %w", err)
	}
	return id, nil
}

func (s *BookingStore) InsertBookingSeats(
	ctx context.Context,
	q Querier,
	bookingID int64,
	screeningID int64,
	seatIDs []int64,
	unitPriceCents int64,
) error {
	const query = `
		INSERT INTO booking_seats (booking_id, screening_id, seat_id, unit_price_cents)
		SELECT $1, $2, t.seat_id, $4
		FROM unnest($3::bigint[]) AS t(seat_id)`

	if _, err := q.Exec(ctx, query, bookingID, screeningID, seatIDs, unitPriceCents); err != nil {
		return fmt.Errorf("insert booking seats: %w", err)
	}
	return nil
}

func (s *BookingStore) SetSeatsSold(
	ctx context.Context,
	q Querier,
	holdID string,
	userID int64,
	bookingID int64,
) (int64, error) {
	const query = `
		UPDATE screening_seats
		SET sold_booking_id = $3,
		    hold_id         = NULL,
		    held_by         = NULL,
		    hold_expires_at = NULL
		WHERE hold_id = $1 AND held_by = $2`

	tag, err := q.Exec(ctx, query, holdID, userID, bookingID)
	if err != nil {
		return 0, fmt.Errorf("mark seats sold: %w", err)
	}
	return tag.RowsAffected(), nil
}

const bookingSelect = `
	SELECT b.id, b.reference, b.user_id, b.screening_id, b.status, b.total_cents,
	       b.created_at, b.cancelled_at,
	       m.title, h.name, c.name, s.starts_at
	FROM bookings AS b
	JOIN screenings AS s ON s.id = b.screening_id
	JOIN movies     AS m ON m.id = s.movie_id
	JOIN halls      AS h ON h.id = s.hall_id
	JOIN cinemas    AS c ON c.id = h.cinema_id`

func (s *BookingStore) GetBookingByID(
	ctx context.Context,
	q Querier,
	id int64,
	userID int64,
) (domain.Booking, error) {
	query := bookingSelect + ` WHERE b.id = $1 AND b.user_id = $2`

	booking, err := scanBooking(q.QueryRow(ctx, query, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Booking{}, ErrNotFound
	}
	if err != nil {
		return domain.Booking{}, fmt.Errorf("get booking: %w", err)
	}

	if err := loadBookingSeats(ctx, q, []*domain.Booking{&booking}); err != nil {
		return domain.Booking{}, err
	}
	return booking, nil
}

func (s *BookingStore) GetBookingByHoldID(
	ctx context.Context,
	q Querier,
	holdID string,
	userID int64,
) (domain.Booking, error) {
	query := bookingSelect + ` WHERE b.hold_id = $1 AND b.user_id = $2`

	booking, err := scanBooking(q.QueryRow(ctx, query, holdID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Booking{}, ErrNotFound
	}
	if err != nil {
		return domain.Booking{}, fmt.Errorf("get booking by hold: %w", err)
	}

	if err := loadBookingSeats(ctx, q, []*domain.Booking{&booking}); err != nil {
		return domain.Booking{}, err
	}
	return booking, nil
}

func (s *BookingStore) ListBookings(
	ctx context.Context,
	q Querier,
	userID int64,
	limit, offset int,
) ([]domain.Booking, error) {
	query := bookingSelect + `
		WHERE b.user_id = $1
		ORDER BY b.created_at DESC, b.id DESC
		LIMIT $2 OFFSET $3`

	rows, err := q.Query(ctx, query, userID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list bookings: %w", err)
	}
	defer rows.Close()

	bookings := make([]domain.Booking, 0, limit)
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, fmt.Errorf("scan booking: %w", err)
		}
		bookings = append(bookings, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bookings: %w", err)
	}

	pointers := make([]*domain.Booking, len(bookings))
	for i := range bookings {
		pointers[i] = &bookings[i]
	}
	if err := loadBookingSeats(ctx, q, pointers); err != nil {
		return nil, err
	}
	return bookings, nil
}

func (s *BookingStore) CountBookings(ctx context.Context, q Querier, userID int64) (int, error) {
	var n int
	if err := q.QueryRow(ctx,
		`SELECT count(*) FROM bookings WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count bookings: %w", err)
	}
	return n, nil
}

func scanBooking(row pgx.Row) (domain.Booking, error) {
	var (
		b      domain.Booking
		status string
	)
	if err := row.Scan(
		&b.ID, &b.Reference, &b.UserID, &b.ScreeningID, &status, &b.TotalCents,
		&b.CreatedAt, &b.CancelledAt,
		&b.MovieTitle, &b.HallName, &b.CinemaName, &b.StartsAt,
	); err != nil {
		return domain.Booking{}, err
	}
	b.Status = domain.BookingStatus(status)
	return b, nil
}

func loadBookingSeats(ctx context.Context, q Querier, bookings []*domain.Booking) error {
	if len(bookings) == 0 {
		return nil
	}

	ids := make([]int64, len(bookings))
	for i, b := range bookings {
		ids[i] = b.ID
	}

	const query = `
		SELECT bs.booking_id, bs.seat_id, seat.row_label, seat.seat_number, bs.unit_price_cents
		FROM booking_seats AS bs
		JOIN seats AS seat ON seat.id = bs.seat_id
		WHERE bs.booking_id = ANY($1::bigint[])
		ORDER BY seat.row_label, seat.seat_number`

	rows, err := q.Query(ctx, query, ids)
	if err != nil {
		return fmt.Errorf("load booking seats: %w", err)
	}
	defer rows.Close()

	byBooking := make(map[int64][]domain.BookingSeat, len(bookings))
	for rows.Next() {
		var (
			bookingID int64
			seat      domain.BookingSeat
		)
		if err := rows.Scan(
			&bookingID, &seat.SeatID, &seat.RowLabel, &seat.SeatNumber, &seat.UnitPriceCents,
		); err != nil {
			return fmt.Errorf("scan booking seat: %w", err)
		}
		byBooking[bookingID] = append(byBooking[bookingID], seat)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load booking seats: %w", err)
	}

	for _, b := range bookings {
		b.Seats = byBooking[b.ID]
		if b.Seats == nil {
			b.Seats = []domain.BookingSeat{}
		}
	}
	return nil
}
