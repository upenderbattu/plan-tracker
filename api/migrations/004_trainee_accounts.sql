-- Trainee accounts (feature flag "trainee_accounts"). Only adds tables:
-- nothing existing changes, so rolling the code back stays safe.

-- One row per person the coach invites. username and password_hash stay
-- NULL until the person opens the invite link and chooses them.
CREATE TABLE trainees (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    username      text UNIQUE CHECK (username ~ '^[a-z0-9._-]{3,30}$'),
    password_hash text,
    pilot         boolean NOT NULL DEFAULT false,
    disabled_at   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX trainees_name ON trainees (lower(name));

-- One-time links to set (or reset) a password. Only a SHA-256 hash is stored.
CREATE TABLE trainee_invites (
    token_hash bytea PRIMARY KEY,
    trainee_id bigint NOT NULL REFERENCES trainees (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX trainee_invites_trainee ON trainee_invites (trainee_id);

-- Trainee logins. A separate table from the coach's `sessions` on purpose:
-- a trainee session can never pass the coach check, whatever the code does.
CREATE TABLE trainee_sessions (
    token_hash bytea PRIMARY KEY,
    trainee_id bigint NOT NULL REFERENCES trainees (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX trainee_sessions_trainee ON trainee_sessions (trainee_id);
CREATE INDEX trainee_sessions_expires_at ON trainee_sessions (expires_at);

-- "Done" and a note, per trainee per workout day. Visible to every trainee.
CREATE TABLE workout_done (
    day        date NOT NULL,
    trainee_id bigint NOT NULL REFERENCES trainees (id) ON DELETE CASCADE,
    done       boolean NOT NULL DEFAULT false,
    note       text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (day, trainee_id)
);

-- Feature flags, switched in the Coach tab without a release. A missing row means "off".
CREATE TABLE feature_flags (
    name       text PRIMARY KEY,
    state      text NOT NULL CHECK (state IN ('off', 'pilot', 'on')),
    updated_at timestamptz NOT NULL DEFAULT now()
);
