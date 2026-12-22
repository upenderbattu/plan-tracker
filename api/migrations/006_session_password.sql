-- Which coach password a session was opened with (SHA-256 of its bcrypt hash).
-- A session only counts while that is still the current password, so changing
-- the password logs every device out. NULL: opened before this column existed;
-- the app adopts those once at start (Store.AdoptSessions). Nullable, so the
-- previous version keeps working during a rollout or after a rollback.
ALTER TABLE sessions ADD COLUMN password_id bytea;
