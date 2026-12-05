-- scripts/seed.sql
--
-- DEV ONLY. This truncates the catalog and inventory tables in whatever
-- database you point it at, then inserts a small, realistic dataset.
--
--   psql "postgres://cinema:cinema@localhost:5432/cinema_dev?sslmode=disable" -f scripts/seed.sql
--
-- It is re-runnable: TRUNCATE ... RESTART IDENTITY resets the data and the
-- identity sequences, and no explicit IDs are used, so sequences stay correct.
--
-- Sizes: Hall A = 5 rows x 8 seats = 40 seats. Hall B = 4 rows x 6 = 24 seats.

BEGIN;

TRUNCATE TABLE
    booking_seats,
    bookings,
    screening_seats,
    screenings,
    seats,
    halls,
    movies,
    cinemas,
    users
RESTART IDENTITY CASCADE;

-- ---------------------------------------------------------------------------
-- users (password_hash is a placeholder: authentication is M3)
-- ---------------------------------------------------------------------------
INSERT INTO users (email, password_hash, full_name, role) VALUES
    ('admin@cinema.test', 'placeholder-not-a-real-hash', 'Cinema Admin', 'admin'),
    ('ada@example.test',  'placeholder-not-a-real-hash', 'Ada Okafor',   'customer'),
    ('bola@example.test', 'placeholder-not-a-real-hash', 'Bola Adeyemi', 'customer');

-- ---------------------------------------------------------------------------
-- cinema and halls
-- ---------------------------------------------------------------------------
INSERT INTO cinemas (name, city, timezone) VALUES
    ('Silverbird Ikeja', 'Lagos', 'Africa/Lagos');

INSERT INTO halls (cinema_id, name)
SELECT id, 'Hall A' FROM cinemas WHERE name = 'Silverbird Ikeja';

INSERT INTO halls (cinema_id, name)
SELECT id, 'Hall B' FROM cinemas WHERE name = 'Silverbird Ikeja';

-- ---------------------------------------------------------------------------
-- seats
-- ---------------------------------------------------------------------------
-- chr(64 + r) turns 1..5 into 'A'..'E'.
INSERT INTO seats (hall_id, row_label, seat_number)
SELECT h.id, chr(64 + r), s
FROM halls AS h
CROSS JOIN generate_series(1, 5) AS r
CROSS JOIN generate_series(1, 8) AS s
WHERE h.name = 'Hall A';

INSERT INTO seats (hall_id, row_label, seat_number)
SELECT h.id, chr(64 + r), s
FROM halls AS h
CROSS JOIN generate_series(1, 4) AS r
CROSS JOIN generate_series(1, 6) AS s
WHERE h.name = 'Hall B';

-- ---------------------------------------------------------------------------
-- movies
-- ---------------------------------------------------------------------------
INSERT INTO movies (title, duration_minutes, certificate, synopsis) VALUES
    ('The Lagos Heist',   120, 'PG-13', 'A crew plans one last job in Victoria Island.'),
    ('Midnight in Surulere', 118, 'R',   'Two strangers share a night taxi across Lagos.'),
    ('Ada of the Delta',   95, 'PG',     'A young engineer fights to save her village.');

-- ---------------------------------------------------------------------------
-- screenings
-- ---------------------------------------------------------------------------
-- Times are relative to today so the data never goes stale. Screenings are
-- stored as instants; the session timezone decides how "18:00" is rendered.
--
-- Hall A, day +1: 18:00-20:00 then 20:30-22:30 (no overlap).
-- Hall B, day +1: 19:00-20:35.
-- Hall B, day +2: 18:00-20:00.
-- Hall A, day +2: 19:00-20:58 then 21:30-23:05 (back-to-back-ish).
INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '1 day 18 hours',
       date_trunc('day', now()) + interval '1 day 20 hours',
       500000
FROM movies m, halls h
WHERE m.title = 'The Lagos Heist' AND h.name = 'Hall A';

INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '1 day 20 hours 30 minutes',
       date_trunc('day', now()) + interval '1 day 22 hours 30 minutes',
       500000
FROM movies m, halls h
WHERE m.title = 'Midnight in Surulere' AND h.name = 'Hall A';

INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '1 day 19 hours',
       date_trunc('day', now()) + interval '1 day 20 hours 35 minutes',
       450000
FROM movies m, halls h
WHERE m.title = 'Ada of the Delta' AND h.name = 'Hall B';

INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '2 days 18 hours',
       date_trunc('day', now()) + interval '2 days 20 hours',
       450000
FROM movies m, halls h
WHERE m.title = 'The Lagos Heist' AND h.name = 'Hall B';

INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '2 days 19 hours',
       date_trunc('day', now()) + interval '2 days 20 hours 58 minutes',
       500000
FROM movies m, halls h
WHERE m.title = 'Midnight in Surulere' AND h.name = 'Hall A';

INSERT INTO screenings (movie_id, hall_id, starts_at, ends_at, base_price_cents)
SELECT m.id, h.id,
       date_trunc('day', now()) + interval '2 days 21 hours 30 minutes',
       date_trunc('day', now()) + interval '2 days 23 hours 5 minutes',
       500000
FROM movies m, halls h
WHERE m.title = 'Ada of the Delta' AND h.name = 'Hall A';

-- ---------------------------------------------------------------------------
-- inventory: one sellable row per (screening, seat in that screening's hall)
-- ---------------------------------------------------------------------------
INSERT INTO screening_seats (screening_id, seat_id, hall_id)
SELECT s.id, seat.id, s.hall_id
FROM screenings AS s
JOIN seats AS seat ON seat.hall_id = s.hall_id;

COMMIT;

-- Sanity check output.
SELECT 'cinemas'         AS table_name, count(*) FROM cinemas
UNION ALL SELECT 'halls',            count(*) FROM halls
UNION ALL SELECT 'seats',            count(*) FROM seats
UNION ALL SELECT 'movies',           count(*) FROM movies
UNION ALL SELECT 'screenings',       count(*) FROM screenings
UNION ALL SELECT 'screening_seats',  count(*) FROM screening_seats;
