-- 0002_catalog.sql
--
-- The "catalog": who can book, and what exists to be booked.
-- No bookings yet. This file is about identity, relationships and the
-- invariants that must never be violated, whatever code writes to the DB.
--
-- Conventions used throughout the project:
--   * BIGINT identity keys. Cheap, ordered, index-friendly.
--   * TIMESTAMPTZ everywhere, never TIMESTAMP. Storage is UTC.
--   * Money in integer cents. Never FLOAT.
--   * Every constraint is named explicitly so Go tests can assert on
--     pgconn.PgError.ConstraintName instead of parsing error text.

-- ---------------------------------------------------------------------------
-- users
-- ---------------------------------------------------------------------------
CREATE TABLE users (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email         TEXT        NOT NULL,
    password_hash TEXT        NOT NULL,
    full_name     TEXT        NOT NULL,
    role          TEXT        NOT NULL DEFAULT 'customer',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- Empty strings are almost always a bug upstream, not real data.
    CONSTRAINT users_email_not_blank     CHECK (btrim(email) <> ''),
    CONSTRAINT users_full_name_not_blank CHECK (btrim(full_name) <> ''),
    CONSTRAINT users_role_check          CHECK (role IN ('customer', 'admin'))
);

-- Case-insensitive uniqueness.
-- A UNIQUE(email) constraint would happily accept 'Ada@x.com' and 'ada@x.com'
-- as two different people. The functional index makes lower(email) the key.
-- Note: a unique INDEX (not constraint) still reports its name in
-- ConstraintName when it raises 23505, so this is assertable from Go.
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));

-- ---------------------------------------------------------------------------
-- cinemas
-- ---------------------------------------------------------------------------
CREATE TABLE cinemas (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       TEXT        NOT NULL,
    city       TEXT        NOT NULL,
    -- A cinema's local timezone. Screenings are stored as instants (UTC), but
    -- humans reason in local time; keep the zone with the venue, not globally.
    timezone   TEXT        NOT NULL DEFAULT 'Africa/Lagos',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT cinemas_name_not_blank CHECK (btrim(name) <> ''),
    CONSTRAINT cinemas_city_not_blank CHECK (btrim(city) <> '')
);

-- ---------------------------------------------------------------------------
-- halls
-- ---------------------------------------------------------------------------
CREATE TABLE halls (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    cinema_id  BIGINT      NOT NULL,
    name       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- RESTRICT: a cinema with halls cannot be deleted by accident.
    CONSTRAINT halls_cinema_id_fkey
        FOREIGN KEY (cinema_id) REFERENCES cinemas (id) ON DELETE RESTRICT,

    -- Hall names are unique inside a cinema, not globally.
    CONSTRAINT halls_cinema_name_key UNIQUE (cinema_id, name)
);

-- ---------------------------------------------------------------------------
-- seats
-- ---------------------------------------------------------------------------
CREATE TABLE seats (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hall_id     BIGINT NOT NULL,
    row_label   TEXT   NOT NULL,
    seat_number INT    NOT NULL,
    seat_type   TEXT   NOT NULL DEFAULT 'standard',

    -- CASCADE: seats are part of a hall, not an independent entity.
    CONSTRAINT seats_hall_id_fkey
        FOREIGN KEY (hall_id) REFERENCES halls (id) ON DELETE CASCADE,

    CONSTRAINT seats_number_positive CHECK (seat_number > 0),
    CONSTRAINT seats_row_label_not_blank CHECK (btrim(row_label) <> ''),
    CONSTRAINT seats_type_check CHECK (seat_type IN ('standard', 'premium', 'accessible')),

    -- The physical seat identity: one "A5" per hall.
    CONSTRAINT seats_hall_row_number_key UNIQUE (hall_id, row_label, seat_number),

    -- Redundant with the primary key, but required as the target of the
    -- COMPOSITE foreign key in 0003. That is what stops a screening in Hall A
    -- from offering a seat that physically lives in Hall B.
    CONSTRAINT seats_id_hall_key UNIQUE (id, hall_id)
);

-- ---------------------------------------------------------------------------
-- movies
-- ---------------------------------------------------------------------------
CREATE TABLE movies (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title            TEXT        NOT NULL,
    duration_minutes INT         NOT NULL,
    certificate      TEXT,
    synopsis         TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT movies_title_not_blank      CHECK (btrim(title) <> ''),
    CONSTRAINT movies_duration_positive    CHECK (duration_minutes > 0)
);
