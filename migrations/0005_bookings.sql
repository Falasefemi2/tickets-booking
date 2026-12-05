-- 0005_bookings.sql
--
-- Selling a seat.
--
-- The whole point of this schema is one invariant:
--
--   A seat in a screening is sold or held by AT MOST ONE person at a time,
--   and that must remain true when a hundred people press "buy" at once.
--
-- The application cannot enforce that with a read-then-write ("is it free?" ->
-- "yes" -> "take it"): between the two statements another transaction can take
-- the seat. So the decision is made by a conditional UPDATE under a row lock,
-- and this file provides the state those statements operate on.
--
-- A seat's life:
--
--   available --(POST /v1/holds)--> held --(POST /v1/bookings)--> sold
--       ^                              |
--       +------ expiry / DELETE -------+
--
-- "Held" is not a status column. It is derived: hold_id IS NOT NULL AND
-- hold_expires_at > now(). Expiry therefore needs no background job; an
-- abandoned hold simply stops matching the "is held" predicate, and the next
-- customer's conditional UPDATE can claim the row.
--
-- Nothing here creates a hold row in a separate table. A hold is an opaque
-- token stamped onto the inventory rows it covers, which keeps the lock target
-- and the held state in the same row.

-- ---------------------------------------------------------------------------
-- bookings
-- ---------------------------------------------------------------------------
CREATE TABLE bookings (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Customer-facing code. Random, not sequential: the id must not leak how
    -- many tickets have been sold.
    reference    TEXT        NOT NULL,
    user_id      BIGINT      NOT NULL,
    screening_id BIGINT      NOT NULL,
    status       TEXT        NOT NULL DEFAULT 'confirmed',
    total_cents  BIGINT      NOT NULL,
    -- The hold this booking was created from. UNIQUE is the idempotency key:
    -- a retried confirmation hits this constraint instead of selling twice.
    hold_id      TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    cancelled_at TIMESTAMPTZ,

    CONSTRAINT bookings_user_id_fkey
        FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE RESTRICT,
    CONSTRAINT bookings_screening_id_fkey
        FOREIGN KEY (screening_id) REFERENCES screenings (id) ON DELETE RESTRICT,

    CONSTRAINT bookings_reference_key UNIQUE (reference),
    CONSTRAINT bookings_hold_id_key    UNIQUE (hold_id),

    CONSTRAINT bookings_reference_not_blank CHECK (btrim(reference) <> ''),
    CONSTRAINT bookings_status_check        CHECK (status IN ('confirmed', 'cancelled')),
    CONSTRAINT bookings_total_check         CHECK (total_cents >= 0),

    -- Cancelled and cancelled_at must agree. A booking is either live (no
    -- timestamp) or cancelled (timestamp), never "cancelled but undated".
    CONSTRAINT bookings_cancelled_at_check
        CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL))
);

-- "my bookings", newest first.
CREATE INDEX bookings_user_created_idx ON bookings (user_id, created_at DESC, id DESC);
-- "sales for this screening"; also needed by the FK.
CREATE INDEX bookings_screening_id_idx ON bookings (screening_id);

-- ---------------------------------------------------------------------------
-- booking_seats
-- ---------------------------------------------------------------------------
-- The price is SNAPSHOTTED here at confirmation time. If a screening's price
-- changes later, an existing ticket must not change with it.
CREATE TABLE booking_seats (
    booking_id       BIGINT NOT NULL,
    screening_id     BIGINT NOT NULL,
    seat_id          BIGINT NOT NULL,
    unit_price_cents BIGINT NOT NULL,

    CONSTRAINT booking_seats_pkey PRIMARY KEY (booking_id, seat_id),

    CONSTRAINT booking_seats_booking_id_fkey
        FOREIGN KEY (booking_id) REFERENCES bookings (id) ON DELETE CASCADE,

    -- A booking may only contain seats that were in that screening's
    -- inventory. (screening_id, seat_id) is exactly screening_seats' PK, so
    -- this also proves the seat belongs to the same hall.
    CONSTRAINT booking_seats_screening_seat_fkey
        FOREIGN KEY (screening_id, seat_id)
        REFERENCES screening_seats (screening_id, seat_id) ON DELETE RESTRICT,

    CONSTRAINT booking_seats_unit_price_check CHECK (unit_price_cents >= 0)
);

-- Supports the FK and "who booked this seat for this screening?" history.
CREATE INDEX booking_seats_screening_seat_idx ON booking_seats (screening_id, seat_id);

-- ---------------------------------------------------------------------------
-- inventory gains the sellable state
-- ---------------------------------------------------------------------------
ALTER TABLE screening_seats
    -- Opaque token shared by every seat in one hold.
    ADD COLUMN hold_id         TEXT,
    -- Who owns the hold. Lets a customer re-take their own hold and blocks
    -- everyone else.
    ADD COLUMN held_by         BIGINT,
    -- When the hold stops counting. There is deliberately no default: a hold
    -- without an expiry is a seat blocked forever.
    ADD COLUMN hold_expires_at TIMESTAMPTZ,
    -- Which booking (if any) owns this seat permanently.
    ADD COLUMN sold_booking_id BIGINT,

    -- All three hold columns move together, or none of them do.
    ADD CONSTRAINT screening_seats_hold_state_check CHECK (
        (hold_id IS NULL AND held_by IS NULL AND hold_expires_at IS NULL)
        OR (hold_id IS NOT NULL AND held_by IS NOT NULL AND hold_expires_at IS NOT NULL)
    ),

    -- A seat cannot be simultaneously held and sold.
    ADD CONSTRAINT screening_seats_not_held_and_sold CHECK (
        sold_booking_id IS NULL OR hold_id IS NULL
    ),

    ADD CONSTRAINT screening_seats_held_by_fkey
        FOREIGN KEY (held_by) REFERENCES users (id) ON DELETE RESTRICT,
    ADD CONSTRAINT screening_seats_sold_booking_fkey
        FOREIGN KEY (sold_booking_id) REFERENCES bookings (id) ON DELETE RESTRICT;

-- Both lookups are partial: most rows are simple available/sold inventory.
CREATE INDEX screening_seats_hold_id_idx
    ON screening_seats (hold_id) WHERE hold_id IS NOT NULL;
CREATE INDEX screening_seats_sold_booking_id_idx
    ON screening_seats (sold_booking_id) WHERE sold_booking_id IS NOT NULL;
