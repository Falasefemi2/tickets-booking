package booking_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Falasefemi2/ticket/internal/booking"
	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/migrations"
)

const testPriceCents = 500000

var userSeq atomic.Int64

var (
	poolOnce sync.Once
	testDB   *pgxpool.Pool
	poolErr  error
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping database-backed test")
	}

	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		testDB, poolErr = pgxpool.New(ctx, dsn)
		if poolErr != nil {
			return
		}
		if poolErr = testDB.Ping(ctx); poolErr != nil {
			return
		}
		poolErr = migrations.Apply(ctx, testDB)
	})

	if poolErr != nil {
		t.Fatalf("prepare test database: %v", poolErr)
	}
	return testDB
}

type world struct {
	userID      int64
	cinemaID    int64
	hallID      int64
	movieID     int64
	screeningID int64
	seatIDs     []int64
}

func newWorld(t *testing.T, ctx context.Context, pool *pgxpool.Pool, seatCount int) world {
	t.Helper()

	var w world

	w.userID = insertUser(t, ctx, pool)
	w.cinemaID = queryID(t, ctx, pool,
		`INSERT INTO cinemas (name, city) VALUES ('Booking Cinema', 'Lagos') RETURNING id`)
	w.hallID = queryID(t, ctx, pool,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Booking Hall') RETURNING id`, w.cinemaID)
	w.movieID = queryID(t, ctx, pool,
		`INSERT INTO movies (title, duration_minutes) VALUES ('Booking Movie', 120) RETURNING id`)
	w.screeningID = queryID(t, ctx, pool,
		`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
		 VALUES ($1, $2, now() + interval '1 day', now() + interval '1 day 2 hours', $3)
		 RETURNING id`,
		w.movieID, w.hallID, testPriceCents)

	for i := 1; i <= seatCount; i++ {
		w.seatIDs = append(w.seatIDs, queryID(t, ctx, pool,
			`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'A', $2) RETURNING id`,
			w.hallID, i))
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screening_seats (screening_id, seat_id, hall_id)
		SELECT $1, seat.id, $2 FROM seats AS seat WHERE seat.hall_id = $2`,
		w.screeningID, w.hallID); err != nil {
		t.Fatalf("fan out inventory: %v", err)
	}

	t.Cleanup(func() {
		bg := context.Background()
		statements := []struct {
			sql  string
			args []any
		}{
			{`DELETE FROM bookings WHERE screening_id = $1`, []any{w.screeningID}},
			{`DELETE FROM screenings WHERE id = $1`, []any{w.screeningID}},
			// halls -> cinemas is ON DELETE RESTRICT, so halls must go first.
			// Seats cascade from their hall.
			{`DELETE FROM halls WHERE cinema_id = $1`, []any{w.cinemaID}},
			{`DELETE FROM cinemas WHERE id = $1`, []any{w.cinemaID}},
			{`DELETE FROM movies WHERE id = $1`, []any{w.movieID}},
			{`DELETE FROM users WHERE id = $1`, []any{w.userID}},
		}
		for _, stmt := range statements {
			if _, err := pool.Exec(bg, stmt.sql, stmt.args...); err != nil {
				t.Logf("cleanup %q: %v", stmt.sql, err)
			}
		}
	})

	return w
}

func insertUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int64 {
	t.Helper()

	email := fmt.Sprintf("booking-%s-%d-%d@example.test",
		strings.ReplaceAll(strings.ToLower(t.Name()), "/", "-"),
		time.Now().UnixNano(), userSeq.Add(1))

	return queryID(t, ctx, pool,
		`INSERT INTO users (email, password_hash, full_name)
		 VALUES ($1, 'x', 'Booking User') RETURNING id`, email)
}

func queryID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()

	var id int64
	if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
		t.Fatalf("fixture query failed: %v\nSQL: %s", err, sql)
	}
	return id
}

func cleanupUser(pool *pgxpool.Pool, userID int64) {
	bg := context.Background()
	_, _ = pool.Exec(bg,
		`UPDATE screening_seats
		 SET hold_id = NULL, held_by = NULL, hold_expires_at = NULL
		 WHERE held_by = $1`, userID)
	_, _ = pool.Exec(bg,
		`UPDATE screening_seats
		 SET sold_booking_id = NULL
		 WHERE sold_booking_id IN (SELECT id FROM bookings WHERE user_id = $1)`, userID)
	_, _ = pool.Exec(bg, `DELETE FROM bookings WHERE user_id = $1`, userID)
	_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1`, userID)
}

func TestSeatMap(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 4)

	svc := booking.NewService(pool, time.Minute)

	seatMap, err := svc.SeatMap(ctx, w.screeningID)
	if err != nil {
		t.Fatalf("SeatMap() error: %v", err)
	}
	if seatMap.MovieTitle != "Booking Movie" || seatMap.CinemaName != "Booking Cinema" {
		t.Errorf("labels = %q / %q", seatMap.MovieTitle, seatMap.CinemaName)
	}
	if len(seatMap.Seats) != 4 {
		t.Fatalf("got %d seats, want 4", len(seatMap.Seats))
	}
	for _, seat := range seatMap.Seats {
		if seat.Status != domain.SeatAvailable {
			t.Errorf("seat %s/%d = %q, want available", seat.RowLabel, seat.SeatNumber, seat.Status)
		}
	}
}

func TestHoldAndConfirm(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 4)

	svc := booking.NewService(pool, time.Minute)
	wantSeats := []int64{w.seatIDs[0], w.seatIDs[1]}

	hold, err := svc.Hold(ctx, w.userID, w.screeningID, wantSeats)
	if err != nil {
		t.Fatalf("Hold() error: %v", err)
	}
	if hold.ID == "" {
		t.Error("hold id is empty")
	}
	if hold.TotalCents != testPriceCents*2 {
		t.Errorf("hold total = %d, want %d", hold.TotalCents, testPriceCents*2)
	}
	if !hold.ExpiresAt.After(time.Now()) {
		t.Errorf("hold expiry %v is not in the future", hold.ExpiresAt)
	}

	seatMap, err := svc.SeatMap(ctx, w.screeningID)
	if err != nil {
		t.Fatalf("SeatMap() error: %v", err)
	}
	held := 0
	for _, seat := range seatMap.Seats {
		if seat.Status == domain.SeatHeld {
			held++
		}
	}
	if held != 2 {
		t.Errorf("seat map shows %d held seats, want 2", held)
	}

	booked, created, err := svc.Confirm(ctx, w.userID, hold.ID)
	if err != nil {
		t.Fatalf("Confirm() error: %v", err)
	}
	if !created {
		t.Error("first Confirm() reported created=false")
	}
	if booked.Status != domain.BookingConfirmed {
		t.Errorf("booking status = %q, want confirmed", booked.Status)
	}
	if booked.TotalCents != testPriceCents*2 {
		t.Errorf("booking total = %d, want %d", booked.TotalCents, testPriceCents*2)
	}
	if len(booked.Seats) != 2 {
		t.Errorf("booking has %d seats, want 2", len(booked.Seats))
	}
	if !strings.HasPrefix(booked.Reference, "TKT-") {
		t.Errorf("reference %q does not start with TKT-", booked.Reference)
	}

	seatMap, err = svc.SeatMap(ctx, w.screeningID)
	if err != nil {
		t.Fatalf("SeatMap() error: %v", err)
	}
	sold := 0
	for _, seat := range seatMap.Seats {
		if seat.Status == domain.SeatSold {
			sold++
		}
	}
	if sold != 2 {
		t.Errorf("seat map shows %d sold seats, want 2", sold)
	}

	again, created, err := svc.Confirm(ctx, w.userID, hold.ID)
	if err != nil {
		t.Fatalf("second Confirm() error: %v", err)
	}
	if created {
		t.Error("second Confirm() reported created=true")
	}
	if again.ID != booked.ID {
		t.Errorf("retry returned booking %d, want %d", again.ID, booked.ID)
	}

	list, total, err := svc.ListBookings(ctx, w.userID, 20, 0)
	if err != nil {
		t.Fatalf("ListBookings() error: %v", err)
	}
	if total != 1 || len(list) != 1 || list[0].ID != booked.ID {
		t.Errorf("ListBookings() = %d items / total %d", len(list), total)
	}

	got, err := svc.GetBooking(ctx, w.userID, booked.ID)
	if err != nil {
		t.Fatalf("GetBooking() error: %v", err)
	}
	if got.ID != booked.ID {
		t.Errorf("GetBooking() id = %d, want %d", got.ID, booked.ID)
	}
}

func TestHoldConflictAndOwnership(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 4)

	svc := booking.NewService(pool, time.Minute)
	other := insertUser(t, ctx, pool)
	t.Cleanup(func() { cleanupUser(pool, other) })

	first, err := svc.Hold(ctx, w.userID, w.screeningID, []int64{w.seatIDs[0]})
	if err != nil {
		t.Fatalf("first Hold() error: %v", err)
	}

	if _, err := svc.Hold(
		ctx,
		other,
		w.screeningID,
		[]int64{w.seatIDs[0]},
	); !errors.Is(
		err,
		booking.ErrSeatsUnavailable,
	) {
		t.Errorf("conflicting Hold() = %v, want ErrSeatsUnavailable", err)
	}

	if _, err := svc.Hold(ctx, other, w.screeningID, []int64{w.seatIDs[1]}); err != nil {
		t.Errorf("Hold(other seat) error: %v", err)
	}

	if err := svc.ReleaseHold(ctx, other, first.ID); !errors.Is(err, booking.ErrNotFound) {
		t.Errorf("ReleaseHold(other) = %v, want ErrNotFound", err)
	}
}

func TestHoldExpiry(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 4)

	svc := booking.NewService(pool, time.Minute)

	hold, err := svc.Hold(ctx, w.userID, w.screeningID, []int64{w.seatIDs[0]})
	if err != nil {
		t.Fatalf("Hold() error: %v", err)
	}

	if _, err := pool.Exec(ctx,
		`UPDATE screening_seats SET hold_expires_at = now() - interval '1 second'
		 WHERE hold_id = $1`, hold.ID); err != nil {
		t.Fatalf("expire hold: %v", err)
	}

	if _, _, err := svc.Confirm(ctx, w.userID, hold.ID); !errors.Is(err, booking.ErrHoldExpired) {
		t.Errorf("Confirm(expired) = %v, want ErrHoldExpired", err)
	}

	other := insertUser(t, ctx, pool)
	t.Cleanup(func() { cleanupUser(pool, other) })
	if _, err := svc.Hold(ctx, other, w.screeningID, []int64{w.seatIDs[0]}); err != nil {
		t.Errorf("Hold(after expiry) error: %v", err)
	}
}

func TestReleaseHold(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 2)

	svc := booking.NewService(pool, time.Minute)

	hold, err := svc.Hold(ctx, w.userID, w.screeningID, w.seatIDs)
	if err != nil {
		t.Fatalf("Hold() error: %v", err)
	}

	if err := svc.ReleaseHold(ctx, w.userID, hold.ID); err != nil {
		t.Fatalf("ReleaseHold() error: %v", err)
	}

	if _, _, err := svc.Confirm(ctx, w.userID, hold.ID); !errors.Is(err, booking.ErrHoldExpired) {
		t.Errorf("Confirm(released) = %v, want ErrHoldExpired", err)
	}
	if err := svc.ReleaseHold(ctx, w.userID, hold.ID); !errors.Is(err, booking.ErrNotFound) {
		t.Errorf("second ReleaseHold() = %v, want ErrNotFound", err)
	}

	seatMap, err := svc.SeatMap(ctx, w.screeningID)
	if err != nil {
		t.Fatalf("SeatMap() error: %v", err)
	}
	for _, seat := range seatMap.Seats {
		if seat.Status != domain.SeatAvailable {
			t.Errorf("seat %s/%d = %q, want available", seat.RowLabel, seat.SeatNumber, seat.Status)
		}
	}
}

func TestScreeningNotBookable(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	svc := booking.NewService(pool, time.Minute)

	t.Run("already started", func(t *testing.T) {
		w := newWorld(t, ctx, pool, 2)
		if _, err := pool.Exec(ctx,
			`UPDATE screenings SET starts_at = now() - interval '2 hours',
			                        ends_at = now() - interval '1 hour'
			 WHERE id = $1`, w.screeningID); err != nil {
			t.Fatalf("age screening: %v", err)
		}
		if _, err := svc.Hold(
			ctx,
			w.userID,
			w.screeningID,
			[]int64{w.seatIDs[0]},
		); !errors.Is(
			err,
			booking.ErrScreeningNotBookable,
		) {
			t.Errorf("Hold(started) = %v, want ErrScreeningNotBookable", err)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		w := newWorld(t, ctx, pool, 2)
		if _, err := pool.Exec(ctx,
			`UPDATE screenings SET status = 'cancelled' WHERE id = $1`, w.screeningID); err != nil {
			t.Fatalf("cancel screening: %v", err)
		}
		if _, err := svc.Hold(
			ctx,
			w.userID,
			w.screeningID,
			[]int64{w.seatIDs[0]},
		); !errors.Is(
			err,
			booking.ErrScreeningNotBookable,
		) {
			t.Errorf("Hold(cancelled) = %v, want ErrScreeningNotBookable", err)
		}
	})
}

func TestConcurrentHolds(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	w := newWorld(t, ctx, pool, 1)

	svc := booking.NewService(pool, time.Minute)

	const buyers = 8
	users := make([]int64, buyers)
	for i := range users {
		users[i] = insertUser(t, ctx, pool)
	}
	t.Cleanup(func() {
		for _, id := range users {
			cleanupUser(pool, id)
		}
	})

	start := make(chan struct{})
	results := make([]error, buyers)

	var wg sync.WaitGroup
	for i := range buyers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := svc.Hold(ctx, users[i], w.screeningID, []int64{w.seatIDs[0]})
			results[i] = err
		}(i)
	}

	close(start)
	wg.Wait()

	var wins, losses int
	for i, err := range results {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, booking.ErrSeatsUnavailable):
			losses++
		default:
			t.Errorf("buyer %d got unexpected error: %v", i, err)
		}
	}

	if wins != 1 {
		t.Errorf("%d buyers won the seat, want exactly 1", wins)
	}
	if losses != buyers-1 {
		t.Errorf("%d buyers lost, want %d", losses, buyers-1)
	}

	var held int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM screening_seats
		 WHERE screening_id = $1 AND hold_id IS NOT NULL`, w.screeningID).Scan(&held); err != nil {
		t.Fatalf("count holds: %v", err)
	}
	if held != 1 {
		t.Errorf("database has %d held inventory rows, want 1", held)
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	svc := booking.NewService(nil, time.Minute)

	tooMany := make([]int64, booking.MaxSeatsPerHold+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}

	tests := []struct {
		name  string
		seats []int64
	}{
		{name: "empty", seats: nil},
		{name: "non-positive id", seats: []int64{0}},
		{name: "too many", seats: tooMany},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Hold(ctx, 1, 1, tc.seats)
			if err == nil {
				t.Fatal("Hold() succeeded, want ValidationError")
			}

			var validation *booking.ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("Hold() = %v, want ValidationError", err)
			}
		})
	}

	if _, _, err := svc.Confirm(ctx, 1, ""); err == nil {
		t.Error("Confirm(empty hold id) succeeded, want ValidationError")
	} else {
		var validation *booking.ValidationError
		if !errors.As(err, &validation) {
			t.Errorf("Confirm(empty hold id) = %v, want ValidationError", err)
		}
	}

	if err := svc.ReleaseHold(ctx, 1, "  "); err == nil {
		t.Error("ReleaseHold(blank id) succeeded, want ValidationError")
	}
}
