-- Diet sync (step 5): the app's own JSON for each logged day, and its settings.
-- updated_at: when the day was last edited, by the editing device's clock
--             (clamped to the server's); the newer edit wins ("last write wins").
-- rev:        server-assigned and increasing on every write; a device asks for
--             "rev > the highest rev I have seen" to get what it is missing.
CREATE SEQUENCE diet_rev;

CREATE TABLE diet_days (
    day        date PRIMARY KEY,
    data       jsonb NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    updated_at timestamptz NOT NULL,
    rev        bigint NOT NULL DEFAULT nextval('diet_rev')
);
CREATE INDEX diet_days_rev ON diet_days (rev);

-- One row only (id = 1): targets and other settings.
CREATE TABLE diet_settings (
    id         smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    data       jsonb NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    updated_at timestamptz NOT NULL,
    rev        bigint NOT NULL DEFAULT nextval('diet_rev')
);
