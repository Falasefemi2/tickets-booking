-- 0003_screenings.sql
--
-- The "scheduling + inventory" layer.
--
-- Two ideas carry this file:
--
--  1. A hall cannot host two *scheduled* screenings at the same time.
--     Expressed as an EXCLUDE constraint over a half-open time range, so
--     back-to-back screenings (18:00-20:00, 20:00-22:00) are legal.
--
--  2. A screening's inventory may only contain seats from the screening's own
--     hall. Plain foreign keys cannot say that; a pair of COMPOSITE foreign
--     keys sharing hall_id can.

-- ---------------------------------------------------------------------------
-- screenings
-- ---------------------------------------------------------------------------
CREATE TABLE screenings (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    movie_id         BIGINT      NOT NULL,
    hall_id          BIGINT      NOT NULL,
    starts_at        TIMESTAMPTZ NOT NULL,
    ends_at          TIMESTAMPTZ NOT NULL,
    base_price_cents BIGINT      NOT NULL,
    status           TEXT        NOT NULL DEFAULT 'scheduled',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT screenings_movie_id_fkey
        FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE RESTRICT,
    CONSTRAINT screenings_hall_id_fkey
        FOREIGN KEY (hall_id) REFERENCES halls (id) ON DELETE RESTRICT,

    CONSTRAINT screenings_window_check CHECK (ends_at > starts_at),
    CONSTRAINT screenings_price_check  CHECK (base_price_cents >= 0),
    CONSTRAINT screenings_status_check CHECK (status IN ('scheduled', 'cancelled')),

    -- FK target for screening_seats(screening_id, hall_id).
    CONSTRAINT screenings_id_hall_key UNIQUE (id, hall_id),

    -- No two scheduled screenings in the same hall may overlap in time.
    --
    --   hall_id WITH =                      same hall
    --   tstzrange(start, end, '[)') WITH && ranges intersect
    --   WHERE status = 'scheduled'          cancelled screenings free the slot
    --
    -- '[)' is half-open: includes the start, excludes the end. That is what
    -- makes 18:00-20:00 and 20:00-22:00 non-overlapping.
    --
    -- The "=" operator on hall_id needs the btree_gist extension (0001).
    CONSTRAINT screenings_no_overlap EXCLUDE USING gist (
        hall_id WITH =,
        tstzrange(starts_at, ends_at, '[)') WITH &&
    ) WHERE (status = 'scheduled')
);

-- Supporting indexes for the queries we will actually run:
--   * "what is showing for this movie?"
--   * "what is on in this hall on this day?"
--   * "what is showing today?" (listing)
CREATE INDEX screenings_movie_id_idx    ON screenings (movie_id);
CREATE INDEX screenings_hall_starts_idx ON screenings (hall_id, starts_at);
CREATE INDEX screenings_starts_idx      ON screenings (starts_at);

-- ---------------------------------------------------------------------------
-- screening_seats  (inventory)
-- ---------------------------------------------------------------------------
-- One row per (screening, sellable seat). This is the row M5 will lock with
-- SELECT ... FOR UPDATE: it is per-screening, so two different screenings in
-- the same hall never contend for the same lock.
--
-- Created when a screening is created, by fanning out the hall's seats:
--
--   INSERT INTO screening_seats (screening_id, seat_id, hall_id)
--   SELECT s.id, seat.id, s.hall_id
--   FROM screenings s
--   JOIN seats seat ON seat.hall_id = s.hall_id
--   WHERE s.id = $1;
CREATE TABLE screening_seats (
    screening_id BIGINT NOT NULL,
    seat_id      BIGINT NOT NULL,
    hall_id      BIGINT NOT NULL,

    CONSTRAINT screening_seats_pkey PRIMARY KEY (screening_id, seat_id),

    -- Composite FK #1: the screening must really belong to this hall.
    -- Deleting a screening removes its inventory.
    CONSTRAINT screening_seats_screening_hall_fkey
        FOREIGN KEY (screening_id, hall_id)
        REFERENCES screenings (id, hall_id) ON DELETE CASCADE,

    -- Composite FK #2: the seat must really belong to the SAME hall.
    -- This is the constraint that closes the cross-hall hole. A seat from
    -- another hall has no (id, hall_id) row matching this hall_id, so the
    -- insert fails with 23503.
    CONSTRAINT screening_seats_seat_hall_fkey
        FOREIGN KEY (seat_id, hall_id)
        REFERENCES seats (id, hall_id) ON DELETE RESTRICT
);

-- The primary key covers lookups by screening_id. This index covers the
-- reverse direction, which Postgres needs to enforce the seat FK on delete.
CREATE INDEX screening_seats_seat_id_idx ON screening_seats (seat_id);
