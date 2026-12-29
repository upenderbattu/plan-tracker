-- Reminders as web push notifications (api/push.go).

-- The server's own key pair (VAPID): phones only accept pushes signed with the
-- key they subscribed to. Made once, at first start. It lives here and not in a
-- sealed secret because it is worth nothing without the subscriptions below.
CREATE TABLE push_keys (
    id          smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    public_key  text NOT NULL,
    private_key text NOT NULL
);

-- One row per device with reminders on. It belongs to the login on that device:
-- logging out, or an expired session, ends the reminders too.
CREATE TABLE push_subs (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    endpoint     text NOT NULL UNIQUE CHECK (char_length(endpoint) <= 1000),
    p256dh       text NOT NULL,
    auth         text NOT NULL,
    session_hash bytea NOT NULL REFERENCES sessions (token_hash) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL
);
CREATE INDEX push_subs_session ON push_subs (session_hash);

-- What was sent. The primary key is what stops two replicas from both sending.
CREATE TABLE push_sent (
    sub_id bigint NOT NULL REFERENCES push_subs (id) ON DELETE CASCADE,
    day    date NOT NULL,
    slot   text NOT NULL,
    at     text NOT NULL,
    PRIMARY KEY (sub_id, day, slot, at)
);
