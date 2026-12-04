package store_test

// These tests prove that the DATABASE, not the application, enforces the
// business invariants. Each case runs inside its own transaction that is
// always rolled back, so the suite never leaves rows behind and cases cannot
// interfere with each other.
//
// We assert on SQLSTATE codes and constraint names, which is exactly how the
// booking service will translate database failures into HTTP responses later:
//
//   23505 unique_violation        -> 409 Conflict
//   23514 check_violation         -> 400 Bad Request
//   23503 foreign_key_violation   -> 409 Conflict / 400
//   23P01 exclusion_violation     -> 409 Conflict
//   23001 restrict_violation      -> 409 Conflict (ON DELETE RESTRICT)
//   23502 not_null_violation      -> 400 Bad Request

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Falasefemi2/ticket/migrations"
)

const (
	codeUnique     = "23505"
	codeCheck      = "23514"
	codeForeignKey = "23503"
	codeExclusion  = "23P01"
	// RESTRICT (unlike NO ACTION) fires immediately and reports 23001.
	codeRestrict = "23001"
)

var (
	poolOnce sync.Once
	testDB   *pgxpool.Pool
	poolErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if testDB != nil {
		testDB.Close()
	}
	os.Exit(code)
}

// testPool connects to TEST_DATABASE_URL and applies migrations once per
// process, so the schema under test is always the one in migrations/.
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

// fixture is the smallest valid world: one cinema with two halls, one seat in
// each hall, and one movie. Cases add whatever they need on top.
type fixture struct {
	cinemaID int64
	hallA    int64
	hallB    int64
	seatA1   int64 // hall A, row A, number 1
	seatB1   int64 // hall B, row B, number 1
	movieID  int64
}

func newFixture(t *testing.T, ctx context.Context, tx pgx.Tx) fixture {
	t.Helper()

	var f fixture

	f.cinemaID = mustID(t, ctx, tx,
		`INSERT INTO cinemas (name, city) VALUES ('Test Cinema', 'Lagos') RETURNING id`)

	f.hallA = mustID(t, ctx, tx,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Hall A') RETURNING id`, f.cinemaID)
	f.hallB = mustID(t, ctx, tx,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Hall B') RETURNING id`, f.cinemaID)

	f.seatA1 = mustID(t, ctx, tx,
		`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'A', 1) RETURNING id`, f.hallA)

	// Same-ish label in a DIFFERENT hall is legal: 'B1' here, 'A1' above.
	// If this ever failed, seat uniqueness would be wrongly global.
	f.seatB1 = mustID(t, ctx, tx,
		`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'B', 1) RETURNING id`, f.hallB)

	f.movieID = mustID(t, ctx, tx,
		`INSERT INTO movies (title, duration_minutes) VALUES ('Test Movie', 120) RETURNING id`)

	return f
}

func mustID(t *testing.T, ctx context.Context, tx pgx.Tx, sql string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := tx.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
		t.Fatalf("fixture statement failed: %v\nSQL: %s", err, sql)
	}
	return id
}

func TestSchemaConstraints(t *testing.T) {
	// Fixed instants, far from anything else the suite touches.
	const (
		baseStart = "2030-01-01 18:00:00+00"
		baseEnd   = "2030-01-01 20:00:00+00"
	)

	tests := []struct {
		name           string
		run            func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error
		wantCode       string // "" means the statement must succeed
		wantConstraint string
	}{
		{
			name: "email uniqueness ignores case",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx,
					`INSERT INTO users (email, password_hash, full_name) VALUES ('ada@example.test','x','Ada')`,
				); err != nil {
					return err
				}
				_, err := tx.Exec(ctx,
					`INSERT INTO users (email, password_hash, full_name) VALUES ('Ada@Example.Test','x','Ada Two')`)
				return err
			},
			wantCode:       codeUnique,
			wantConstraint: "users_email_lower_key",
		},
		{
			name: "same seat label in the same hall is rejected",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'A', 1)`, f.hallA)
				return err
			},
			wantCode:       codeUnique,
			wantConstraint: "seats_hall_row_number_key",
		},
		{
			name: "same seat label in another hall is allowed",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'A', 1)`, f.hallB)
				return err
			},
		},
		{
			name: "seat number must be positive",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO seats (hall_id, row_label, seat_number) VALUES ($1, 'Z', 0)`, f.hallA)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "seats_number_positive",
		},
		{
			name: "invalid seat type is rejected",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO seats (hall_id, row_label, seat_number, seat_type)
					 VALUES ($1, 'Z', 2, 'recliner')`, f.hallA)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "seats_type_check",
		},
		{
			name: "movie duration must be positive",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO movies (title, duration_minutes) VALUES ('Zero', 0)`)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "movies_duration_positive",
		},
		{
			name: "invalid user role is rejected",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO users (email, password_hash, full_name, role)
					 VALUES ('x@example.test','x','X','superuser')`)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "users_role_check",
		},
		{
			name: "screening cannot end before it starts",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $3, 500000)`,
					f.movieID, f.hallA, baseStart)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "screenings_window_check",
		},
		{
			name: "screening price cannot be negative",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, -1)`,
					f.movieID, f.hallA, baseStart, baseEnd)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "screenings_price_check",
		},
		{
			name: "invalid screening status is rejected",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents, status)
					 VALUES ($1, $2, $3, $4, 500000, 'sold_out')`,
					f.movieID, f.hallA, baseStart, baseEnd)
				return err
			},
			wantCode:       codeCheck,
			wantConstraint: "screenings_status_check",
		},
		{
			name: "overlapping screenings in the same hall are rejected",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000)`,
					f.movieID, f.hallA, baseStart, baseEnd); err != nil {
					return err
				}
				// Starts 30 minutes before the first one ends.
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, '2030-01-01 19:30:00+00', '2030-01-01 21:30:00+00', 500000)`,
					f.movieID, f.hallA)
				return err
			},
			wantCode:       codeExclusion,
			wantConstraint: "screenings_no_overlap",
		},
		{
			name: "back-to-back screenings are allowed",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000)`,
					f.movieID, f.hallA, baseStart, baseEnd); err != nil {
					return err
				}
				// Starts exactly when the first ends: the range is '[)'.
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, '2030-01-01 20:00:00+00', '2030-01-01 22:00:00+00', 500000)`,
					f.movieID, f.hallA)
				return err
			},
		},
		{
			name: "the same slot in another hall is allowed",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000)`,
					f.movieID, f.hallA, baseStart, baseEnd); err != nil {
					return err
				}
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000)`,
					f.movieID, f.hallB, baseStart, baseEnd)
				return err
			},
		},
		{
			name: "a cancelled screening may overlap a scheduled one",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000)`,
					f.movieID, f.hallA, baseStart, baseEnd); err != nil {
					return err
				}
				_, err := tx.Exec(ctx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents, status)
					 VALUES ($1, $2, '2030-01-01 19:00:00+00', '2030-01-01 21:00:00+00', 500000, 'cancelled')`,
					f.movieID, f.hallA)
				return err
			},
		},
		{
			name: "inventory cannot borrow a seat from another hall",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				screeningID := mustID(t, ctx, tx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000) RETURNING id`,
					f.movieID, f.hallA, baseStart, baseEnd)

				// seatB1 physically lives in hallB, but we claim hallA.
				_, err := tx.Exec(ctx,
					`INSERT INTO screening_seats (screening_id, seat_id, hall_id)
					 VALUES ($1, $2, $3)`,
					screeningID, f.seatB1, f.hallA)
				return err
			},
			wantCode:       codeForeignKey,
			wantConstraint: "screening_seats_seat_hall_fkey",
		},
		{
			name: "inventory accepts a seat from the screening's own hall",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				screeningID := mustID(t, ctx, tx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000) RETURNING id`,
					f.movieID, f.hallA, baseStart, baseEnd)

				_, err := tx.Exec(ctx,
					`INSERT INTO screening_seats (screening_id, seat_id, hall_id)
					 VALUES ($1, $2, $3)`,
					screeningID, f.seatA1, f.hallA)
				return err
			},
		},
		{
			name: "a hall with screenings cannot be deleted",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				mustID(t, ctx, tx,
					`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
					 VALUES ($1, $2, $3, $4, 500000) RETURNING id`,
					f.movieID, f.hallA, baseStart, baseEnd)

				_, err := tx.Exec(ctx, `DELETE FROM halls WHERE id = $1`, f.hallA)
				return err
			},
			wantCode:       codeRestrict,
			wantConstraint: "screenings_hall_id_fkey",
		},
		{
			name: "deleting an unused hall removes its seats",
			run: func(t *testing.T, ctx context.Context, tx pgx.Tx, f fixture) error {
				if _, err := tx.Exec(ctx, `DELETE FROM halls WHERE id = $1`, f.hallB); err != nil {
					return err
				}

				var remaining int
				if err := tx.QueryRow(ctx,
					`SELECT count(*) FROM seats WHERE hall_id = $1`, f.hallB).Scan(&remaining); err != nil {
					return err
				}
				if remaining != 0 {
					t.Errorf("%d seats survived their hall; want 0 (ON DELETE CASCADE)", remaining)
				}
				return nil
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			tx, err := testPool(t).Begin(ctx)
			if err != nil {
				t.Fatalf("begin: %v", err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()

			f := newFixture(t, ctx, tx)

			err = tc.run(t, ctx, tx, f)
			assertPgError(t, err, tc.wantCode, tc.wantConstraint)
		})
	}
}

// TestScreeningInventoryFanOut proves the creation pattern: a new screening
// gets exactly one inventory row per seat in its hall, and none from others.
func TestScreeningInventoryFanOut(t *testing.T) {
	ctx := context.Background()

	tx, err := testPool(t).Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	cinemaID := mustID(t, ctx, tx,
		`INSERT INTO cinemas (name, city) VALUES ('Fanout Cinema', 'Abuja') RETURNING id`)
	hallID := mustID(t, ctx, tx,
		`INSERT INTO halls (cinema_id, name) VALUES ($1, 'Big Hall') RETURNING id`, cinemaID)

	// 5 rows x 8 seats = 40 seats.
	if _, err := tx.Exec(ctx, `
		INSERT INTO seats (hall_id, row_label, seat_number)
		SELECT $1, chr(64 + r), s
		FROM generate_series(1, 5) AS r, generate_series(1, 8) AS s`, hallID); err != nil {
		t.Fatalf("insert seats: %v", err)
	}

	movieID := mustID(t, ctx, tx,
		`INSERT INTO movies (title, duration_minutes) VALUES ('Fanout Movie', 100) RETURNING id`)

	screeningID := mustID(t, ctx, tx,
		`INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
		 VALUES ($1, $2, '2031-06-01 18:00:00+00', '2031-06-01 20:00:00+00', 500000)
		 RETURNING id`, movieID, hallID)

	// The fan-out: copy the hall's seats into this screening's inventory.
	if _, err := tx.Exec(ctx, `
		INSERT INTO screening_seats (screening_id, seat_id, hall_id)
		SELECT $1, seat.id, $2
		FROM seats AS seat
		WHERE seat.hall_id = $2`, screeningID, hallID); err != nil {
		t.Fatalf("fan out inventory: %v", err)
	}

	var got, want int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM screening_seats WHERE screening_id = $1`, screeningID).Scan(&got); err != nil {
		t.Fatalf("count inventory: %v", err)
	}
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM seats WHERE hall_id = $1`, hallID).Scan(&want); err != nil {
		t.Fatalf("count seats: %v", err)
	}

	if got != want {
		t.Errorf("inventory has %d rows, want %d (one per seat)", got, want)
	}
	if want != 40 {
		t.Errorf("fixture built %d seats, want 40", want)
	}
}

func assertPgError(t *testing.T, err error, wantCode, wantConstraint string) {
	t.Helper()

	if wantCode == "" {
		if err != nil {
			t.Fatalf("statement failed but should have succeeded: %v", err)
		}
		return
	}

	if err == nil {
		t.Fatalf("statement succeeded but should have failed with %s", wantCode)
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error is not a *pgconn.PgError: %v", err)
	}
	if pgErr.Code != wantCode {
		t.Errorf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, wantCode)
	}
	if wantConstraint != "" && pgErr.ConstraintName != wantConstraint {
		t.Errorf("constraint = %q, want %q", pgErr.ConstraintName, wantConstraint)
	}
}
