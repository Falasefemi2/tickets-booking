package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/store"
)

type bookingFixture struct {
	catalogFixture
	userID  int64
	seatIDs []int64
}

func newBookingFixture(t *testing.T, ctx context.Context, tx pgx.Tx) bookingFixture {
	t.Helper()

	f := bookingFixture{
		catalogFixture: newCatalogFixture(t, ctx, tx,
			time.Date(2033, 1, 1, 18, 0, 0, 0, time.UTC)),
	}

	f.userID = mustID(t, ctx, tx,
		`INSERT INTO users (email, password_hash, full_name)
		 VALUES ('booker@example.test', 'x', 'Booker') RETURNING id`)

	rows, err := tx.Query(ctx,
		`SELECT id FROM seats WHERE hall_id = $1 ORDER BY row_label, seat_number`, f.hallID)
	if err != nil {
		t.Fatalf("query seats: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan seat: %v", err)
		}
		f.seatIDs = append(f.seatIDs, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query seats: %v", err)
	}
	if len(f.seatIDs) != 2 {
		t.Fatalf("fixture produced %d seats, want 2", len(f.seatIDs))
	}
	return f
}

func TestBookingSeatMapDerivesStatus(t *testing.T) {
	ctx, tx := beginTx(t)
	bs := store.NewBookingStore()

	f := newBookingFixture(t, ctx, tx)

	seats, err := bs.ListScreeningSeats(ctx, tx, f.screeningID)
	if err != nil {
		t.Fatalf("ListScreeningSeats() error: %v", err)
	}
	if len(seats) != 2 {
		t.Fatalf("got %d seats, want 2", len(seats))
	}
	for _, seat := range seats {
		if seat.Status != domain.SeatAvailable {
			t.Errorf("seat %d status = %q, want available", seat.SeatID, seat.Status)
		}
	}

	// A live hold.
	if _, err := tx.Exec(ctx, `
		UPDATE screening_seats
		SET hold_id = 'hold-1', held_by = $3, hold_expires_at = now() + interval '5 minutes'
		WHERE screening_id = $1 AND seat_id = $2`,
		f.screeningID, f.seatIDs[0], f.userID); err != nil {
		t.Fatalf("set hold: %v", err)
	}

	seats, err = bs.ListScreeningSeats(ctx, tx, f.screeningID)
	if err != nil {
		t.Fatalf("ListScreeningSeats() error: %v", err)
	}
	if seats[0].Status != domain.SeatHeld {
		t.Errorf("held seat status = %q, want held", seats[0].Status)
	}
	if seats[1].Status != domain.SeatAvailable {
		t.Errorf("free seat status = %q, want available", seats[1].Status)
	}

	// The same row, with the hold pushed into the past, is free again.
	if _, err := tx.Exec(ctx, `
		UPDATE screening_seats SET hold_expires_at = now() - interval '1 minute'
		WHERE screening_id = $1 AND seat_id = $2`,
		f.screeningID, f.seatIDs[0]); err != nil {
		t.Fatalf("expire hold: %v", err)
	}

	seats, err = bs.ListScreeningSeats(ctx, tx, f.screeningID)
	if err != nil {
		t.Fatalf("ListScreeningSeats() error: %v", err)
	}
	if seats[0].Status != domain.SeatAvailable {
		t.Errorf("expired hold status = %q, want available", seats[0].Status)
	}

	// A sale is permanent.
	bookingID := mustID(t, ctx, tx, `
		INSERT INTO bookings (reference, user_id, screening_id, total_cents, hold_id)
		VALUES ('TKT-TEST01', $1, $2, 1000, 'hold-sold') RETURNING id`,
		f.userID, f.screeningID)
	if _, err := tx.Exec(ctx, `
		UPDATE screening_seats
		SET sold_booking_id = $3, hold_id = NULL, held_by = NULL, hold_expires_at = NULL
		WHERE screening_id = $1 AND seat_id = $2`,
		f.screeningID, f.seatIDs[0], bookingID); err != nil {
		t.Fatalf("sell seat: %v", err)
	}

	seats, err = bs.ListScreeningSeats(ctx, tx, f.screeningID)
	if err != nil {
		t.Fatalf("ListScreeningSeats() error: %v", err)
	}
	if seats[0].Status != domain.SeatSold {
		t.Errorf("sold seat status = %q, want sold", seats[0].Status)
	}
}

func TestBookingHoldCompareAndSwap(t *testing.T) {
	ctx, tx := beginTx(t)
	bs := store.NewBookingStore()

	f := newBookingFixture(t, ctx, tx)
	seatIDs := f.seatIDs

	locks, err := bs.LockSeats(ctx, tx, f.screeningID, seatIDs)
	if err != nil {
		t.Fatalf("LockSeats() error: %v", err)
	}
	if len(locks) != 2 {
		t.Fatalf("LockSeats() returned %d rows, want 2", len(locks))
	}
	for _, l := range locks {
		if l.Sold || l.HoldActive {
			t.Errorf("fresh seat reported sold=%v activeHold=%v", l.Sold, l.HoldActive)
		}
	}

	expiresAt, updated, err := bs.TakeHold(
		ctx, tx, f.screeningID, seatIDs, "hold-a", f.userID, 10*time.Minute)
	if err != nil {
		t.Fatalf("TakeHold() error: %v", err)
	}
	if updated != 2 {
		t.Fatalf("TakeHold() updated %d rows, want 2", updated)
	}
	if !expiresAt.After(time.Now()) {
		t.Errorf("hold expiry %v is not in the future", expiresAt)
	}

	// Another customer cannot take the same live hold. The conditional UPDATE
	// matches no rows.
	other := mustID(t, ctx, tx,
		`INSERT INTO users (email, password_hash, full_name)
		 VALUES ('other@example.test', 'x', 'Other') RETURNING id`)
	if _, updated, err := bs.TakeHold(
		ctx, tx, f.screeningID, seatIDs, "hold-b", other, 10*time.Minute); err != nil {
		t.Fatalf("TakeHold(other) error: %v", err)
	} else if updated != 0 {
		t.Errorf("TakeHold(other) updated %d rows, want 0", updated)
	}

	// The owner may refresh their own hold.
	if _, updated, err := bs.TakeHold(
		ctx, tx, f.screeningID, seatIDs, "hold-c", f.userID, 10*time.Minute); err != nil {
		t.Fatalf("TakeHold(owner refresh) error: %v", err)
	} else if updated != 2 {
		t.Errorf("TakeHold(owner refresh) updated %d rows, want 2", updated)
	}

	released, err := bs.ReleaseHold(ctx, tx, "hold-c", f.userID)
	if err != nil {
		t.Fatalf("ReleaseHold() error: %v", err)
	}
	if released != 2 {
		t.Errorf("ReleaseHold() released %d rows, want 2", released)
	}

	locks, err = bs.LockSeats(ctx, tx, f.screeningID, seatIDs)
	if err != nil {
		t.Fatalf("LockSeats() error: %v", err)
	}
	for _, l := range locks {
		if l.HoldActive {
			t.Error("seat still reports an active hold after release")
		}
	}
}

func TestBookingConfirmPieces(t *testing.T) {
	ctx, tx := beginTx(t)
	bs := store.NewBookingStore()

	f := newBookingFixture(t, ctx, tx)

	if _, updated, err := bs.TakeHold(
		ctx, tx, f.screeningID, f.seatIDs, "hold-confirm", f.userID, 10*time.Minute,
	); err != nil || updated != 2 {
		t.Fatalf("TakeHold() = updated %d, err %v", updated, err)
	}

	holdSeats, err := bs.LockHoldSeats(ctx, tx, "hold-confirm", f.userID)
	if err != nil {
		t.Fatalf("LockHoldSeats() error: %v", err)
	}
	if len(holdSeats) != 2 || !holdSeats[0].Active {
		t.Fatalf("LockHoldSeats() = %+v", holdSeats)
	}

	bookingID, err := bs.CreateBooking(ctx, tx, store.CreateBookingParams{
		Reference:   "TKT-TEST02",
		UserID:      f.userID,
		ScreeningID: f.screeningID,
		TotalCents:  1000,
		HoldID:      "hold-confirm",
	})
	if err != nil {
		t.Fatalf("CreateBooking() error: %v", err)
	}

	seatIDs := []int64{holdSeats[0].SeatID, holdSeats[1].SeatID}
	if err := bs.InsertBookingSeats(
		ctx, tx, bookingID, f.screeningID, seatIDs, 500,
	); err != nil {
		t.Fatalf("InsertBookingSeats() error: %v", err)
	}

	sold, err := bs.SetSeatsSold(ctx, tx, "hold-confirm", f.userID, bookingID)
	if err != nil {
		t.Fatalf("SetSeatsSold() error: %v", err)
	}
	if sold != 2 {
		t.Fatalf("SetSeatsSold() = %d, want 2", sold)
	}

	booking, err := bs.GetBookingByID(ctx, tx, bookingID, f.userID)
	if err != nil {
		t.Fatalf("GetBookingByID() error: %v", err)
	}
	if booking.MovieTitle != "Catalog Movie" || booking.HallName != "Screen 1" {
		t.Errorf("booking labels = %q / %q", booking.MovieTitle, booking.HallName)
	}
	if len(booking.Seats) != 2 {
		t.Fatalf("booking has %d seats, want 2", len(booking.Seats))
	}

	byHold, err := bs.GetBookingByHoldID(ctx, tx, "hold-confirm", f.userID)
	if err != nil {
		t.Fatalf("GetBookingByHoldID() error: %v", err)
	}
	if byHold.ID != booking.ID {
		t.Errorf("GetBookingByHoldID() id = %d, want %d", byHold.ID, booking.ID)
	}

	// Another user cannot see it.
	other := mustID(t, ctx, tx,
		`INSERT INTO users (email, password_hash, full_name)
		 VALUES ('nosy@example.test', 'x', 'Nosy') RETURNING id`)
	if _, err := bs.GetBookingByID(ctx, tx, bookingID, other); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBookingByID(other) = %v, want ErrNotFound", err)
	}
}

func TestBookingConstraints(t *testing.T) {
	t.Run("one booking per hold id", func(t *testing.T) {
		ctx, tx := beginTx(t)
		bs := store.NewBookingStore()
		f := newBookingFixture(t, ctx, tx)

		params := store.CreateBookingParams{
			Reference:   "TKT-UNIQ01",
			UserID:      f.userID,
			ScreeningID: f.screeningID,
			TotalCents:  500,
			HoldID:      "hold-once",
		}
		if _, err := bs.CreateBooking(ctx, tx, params); err != nil {
			t.Fatalf("first CreateBooking() error: %v", err)
		}

		params.Reference = "TKT-UNIQ02" // different reference, same hold
		_, err := bs.CreateBooking(ctx, tx, params)
		if !errors.Is(err, store.ErrHoldAlreadyBooked) {
			t.Fatalf("second CreateBooking() = %v, want ErrHoldAlreadyBooked", err)
		}
	})

	t.Run("hold state must be all or nothing", func(t *testing.T) {
		ctx, tx := beginTx(t)
		f := newBookingFixture(t, ctx, tx)

		_, err := tx.Exec(ctx, `
			UPDATE screening_seats SET hold_id = 'dangling'
			WHERE screening_id = $1 AND seat_id = $2`,
			f.screeningID, f.seatIDs[0])
		expectPGError(t, err, "23514", "screening_seats_hold_state_check")
	})

	t.Run("a seat cannot be held and sold at once", func(t *testing.T) {
		ctx, tx := beginTx(t)
		f := newBookingFixture(t, ctx, tx)

		bookingID := mustID(t, ctx, tx, `
			INSERT INTO bookings (reference, user_id, screening_id, total_cents, hold_id)
			VALUES ('TKT-BOTH01', $1, $2, 500, 'hold-both') RETURNING id`,
			f.userID, f.screeningID)

		_, err := tx.Exec(ctx, `
			UPDATE screening_seats
			SET sold_booking_id = $3,
			    hold_id = 'still-held', held_by = $4,
			    hold_expires_at = now() + interval '5 minutes'
			WHERE screening_id = $1 AND seat_id = $2`,
			f.screeningID, f.seatIDs[0], bookingID, f.userID)
		expectPGError(t, err, "23514", "screening_seats_not_held_and_sold")
	})

	t.Run("booking seats must exist in that screening", func(t *testing.T) {
		ctx, tx := beginTx(t)
		bs := store.NewBookingStore()
		f := newBookingFixture(t, ctx, tx)

		bookingID, err := bs.CreateBooking(ctx, tx, store.CreateBookingParams{
			Reference:   "TKT-GHOST1",
			UserID:      f.userID,
			ScreeningID: f.screeningID,
			TotalCents:  500,
			HoldID:      "hold-ghost",
		})
		if err != nil {
			t.Fatalf("CreateBooking() error: %v", err)
		}

		// A real seat id, but one that is not part of this screening.
		otherSeat := mustID(t, ctx, tx,
			`INSERT INTO seats (hall_id, row_label, seat_number)
			 VALUES ($1, 'Z', 99) RETURNING id`, f.hallID)

		err = bs.InsertBookingSeats(ctx, tx, bookingID, f.screeningID, []int64{otherSeat}, 500)
		expectPGError(t, err, "23503", "booking_seats_screening_seat_fkey")
	})
}

// expectPGError asserts a PostgreSQL error by SQLSTATE and constraint name.
func expectPGError(t *testing.T, err error, wantCode, wantConstraint string) {
	t.Helper()

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error = %v, want PostgreSQL error %s", err, wantCode)
	}
	if pgErr.Code != wantCode {
		t.Errorf("SQLSTATE = %s, want %s", pgErr.Code, wantCode)
	}
	if pgErr.ConstraintName != wantConstraint {
		t.Errorf("constraint = %q, want %q", pgErr.ConstraintName, wantConstraint)
	}
}
