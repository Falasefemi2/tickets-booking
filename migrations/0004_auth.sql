-- 0004_auth.sql
--
-- Sessions are stored in Postgres, not Redis, because Postgres is already the
-- source of truth and this project must not add infrastructure.
--
-- Two deliberate choices:
--
--  1. We store the SHA-256 HASH of the bearer token, never the token itself.
--     If the sessions table leaks (backup, SQL injection, laptop), the hashes
--     are useless as credentials. A plain SHA-256 is fine here (unlike for
--     passwords) because tokens are 256 bits of random data, not guessable
--     human input.
--
--  2. Revocation is a timestamp, not a delete. It keeps an audit trail and
--     makes logout idempotent.

CREATE TABLE sessions (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT      NOT NULL,
    token_hash BYTEA       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,

    -- Deleting a user ends their sessions.
    CONSTRAINT sessions_user_id_fkey
        FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,

    -- One row per token; lookup by hash is the hot path.
    CONSTRAINT sessions_token_hash_key UNIQUE (token_hash),

    -- An already-expired session at creation time is a bug upstream.
    CONSTRAINT sessions_expiry_check CHECK (expires_at > created_at)
);

CREATE INDEX sessions_user_id_idx    ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);
