-- Workouts the coach posts, one per calendar day (same workout for every trainee).
CREATE TABLE workouts (
    day        date PRIMARY KEY,
    title      text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    body       text NOT NULL DEFAULT '' CHECK (char_length(body) <= 5000),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- The private trainee link. Exactly one active (not revoked) link at a time.
CREATE TABLE share_links (
    token      text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE UNIQUE INDEX share_links_one_active ON share_links ((true)) WHERE revoked_at IS NULL;

-- Coach login sessions. Only a SHA-256 hash of the cookie value is stored.
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_expires_at ON sessions (expires_at);
