package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Workout is one day's session. Date is YYYY-MM-DD in the app's time zone.
type Workout struct {
	Date      string    `json:"date"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Store wraps all SQL. Handlers never build queries themselves.
type Store struct{ db *pgxpool.Pool }

func (s *Store) Ping(ctx context.Context) error { return s.db.Ping(ctx) }

func scanWorkout(row pgx.Row) (Workout, error) {
	var w Workout
	err := row.Scan(&w.Date, &w.Title, &w.Body, &w.UpdatedAt)
	return w, err
}

const workoutCols = `to_char(day, 'YYYY-MM-DD'), title, body, updated_at`

func (s *Store) ListWorkouts(ctx context.Context, from, to string) ([]Workout, error) {
	rows, err := s.db.Query(ctx, `SELECT `+workoutCols+` FROM workouts WHERE day BETWEEN $1::date AND $2::date ORDER BY day`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workout{}
	for rows.Next() {
		w, err := scanWorkout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetWorkout returns nil, nil when there is no workout that day.
func (s *Store) GetWorkout(ctx context.Context, day string) (*Workout, error) {
	w, err := scanWorkout(s.db.QueryRow(ctx, `SELECT `+workoutCols+` FROM workouts WHERE day = $1::date`, day))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *Store) PutWorkout(ctx context.Context, day, title, body string) (Workout, error) {
	return scanWorkout(s.db.QueryRow(ctx, `
		INSERT INTO workouts (day, title, body) VALUES ($1::date, $2, $3)
		ON CONFLICT (day) DO UPDATE SET title = EXCLUDED.title, body = EXCLUDED.body, updated_at = now()
		RETURNING `+workoutCols, day, title, body))
}

func (s *Store) DeleteWorkout(ctx context.Context, day string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM workouts WHERE day = $1::date`, day)
	return tag.RowsAffected() > 0, err
}

// ShareToken returns the active trainee link token, creating one on first use.
func (s *Store) ShareToken(ctx context.Context) (string, error) {
	// The partial unique index makes concurrent first calls safe: one insert wins.
	if _, err := s.db.Exec(ctx, `INSERT INTO share_links (token) VALUES ($1) ON CONFLICT DO NOTHING`, newToken()); err != nil {
		return "", err
	}
	var tok string
	err := s.db.QueryRow(ctx, `SELECT token FROM share_links WHERE revoked_at IS NULL`).Scan(&tok)
	return tok, err
}

// RotateShare revokes the current link and returns a new one.
func (s *Store) RotateShare(ctx context.Context) (string, error) {
	tok := newToken()
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE share_links SET revoked_at = now() WHERE revoked_at IS NULL`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO share_links (token) VALUES ($1)`, tok)
		return err
	})
	return tok, err
}

func (s *Store) ShareValid(ctx context.Context, token string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM share_links WHERE token = $1 AND revoked_at IS NULL)`, token).Scan(&ok)
	return ok, err
}

// Sessions belong to the coach password they were opened with (passwordID, see
// App.passwordID): with another password in place they no longer count.

func (s *Store) CreateSession(ctx context.Context, hash, passwordID []byte, expires time.Time) error {
	// Housekeeping: drop expired sessions whenever someone logs in.
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (token_hash, password_id, expires_at) VALUES ($1, $2, $3)`, hash, passwordID, expires)
	return err
}

func (s *Store) SessionValid(ctx context.Context, hash, passwordID []byte) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = $1 AND password_id = $2 AND expires_at > now())`, hash, passwordID).Scan(&ok)
	return ok, err
}

// AdoptSessions ties sessions from before migration 006 to the current password,
// so that release logs nobody out, and drops those of an older password.
func (s *Store) AdoptSessions(ctx context.Context, passwordID []byte) error {
	if _, err := s.db.Exec(ctx, `UPDATE sessions SET password_id = $1 WHERE password_id IS NULL`, passwordID); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE password_id <> $1`, passwordID)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, hash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hash)
	return err
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate applies migrations/NNN_*.sql in order, each in its own transaction.
// An advisory lock keeps two replicas starting at once from racing.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	const lockID = 7_270_301
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockID); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockID) //nolint:errcheck

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		version, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("migration %s: name must start with a number: %w", e.Name(), err)
		}
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", e.Name(), err)
		}
	}
	return nil
}
