package main

// Diet sync (step 5). The phone stays the primary copy and works offline; this
// endpoint lets every device push its changed days and pull what it is missing.
//
//   POST /api/sync  {"cursor": 41, "days": [{"date", "data", "updatedAt"}], "settings": {...}|null}
//   200             {"cursor": 57, "days": [...], "settings": {...}|null, "more": false}
//
// Conflicts: last write wins per day, by updatedAt (the edit time). The response
// carries every row with rev > cursor, plus the current row of every day pushed
// in this request, so a device whose push lost learns the winner immediately.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	syncMaxBody     = 2 << 20  // a first upload of about a year of days fits
	syncMaxDays     = 400      // per request; the app sends at most 200
	syncMaxDayBytes = 64 << 10 // one day's JSON
	syncPullLimit   = 500      // rows per response; "more" says ask again
	syncLockID      = 7_270_302
)

type SyncDay struct {
	Date      string          `json:"date"`
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

type SyncSettings struct {
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

type syncRequest struct {
	Cursor   int64         `json:"cursor"`
	Days     []SyncDay     `json:"days"`
	Settings *SyncSettings `json:"settings"`
}

type syncResponse struct {
	Cursor   int64         `json:"cursor"`
	Days     []SyncDay     `json:"days"`
	Settings *SyncSettings `json:"settings"`
	More     bool          `json:"more"`
}

// isObject reports whether raw is a JSON object (the only shape a day or the
// settings can have), without decoding it.
func isObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) >= 2 && t[0] == '{' && json.Valid(t)
}

func (a *App) sync(w http.ResponseWriter, r *http.Request) {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "send JSON with Content-Type: application/json")
		return
	}
	var in syncRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, syncMaxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON")
		}
		return
	}
	if in.Cursor < 0 || len(in.Days) > syncMaxDays {
		writeError(w, http.StatusBadRequest, "bad cursor or too many days")
		return
	}
	// A device whose clock runs ahead must not win every future conflict.
	now := a.now()
	clamp := func(t time.Time) time.Time {
		if t.After(now) {
			return now
		}
		return t
	}
	seen := map[string]bool{}
	for i, d := range in.Days {
		if _, ok := validDate(d.Date); !ok || seen[d.Date] {
			writeError(w, http.StatusBadRequest, "each day needs a unique date YYYY-MM-DD")
			return
		}
		seen[d.Date] = true
		if !isObject(d.Data) || len(d.Data) > syncMaxDayBytes || d.UpdatedAt.IsZero() {
			writeError(w, http.StatusBadRequest, "each day needs data (a JSON object, at most 64 KB) and updatedAt")
			return
		}
		in.Days[i].UpdatedAt = clamp(d.UpdatedAt)
	}
	if s := in.Settings; s != nil {
		if !isObject(s.Data) || len(s.Data) > syncMaxDayBytes || s.UpdatedAt.IsZero() {
			writeError(w, http.StatusBadRequest, "settings need data (a JSON object) and updatedAt")
			return
		}
		s.UpdatedAt = clamp(s.UpdatedAt)
	}
	out, err := a.store.Sync(r.Context(), in)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// Sync applies the pushed rows (newer updatedAt wins) and returns what the
// device is missing, in one transaction.
//
// Writers take a transaction-level advisory lock, so revs are assigned and
// committed in order: a reader can never see rev 12 committed while rev 11 is
// still in flight, which would make a device skip rev 11 forever.
func (s *Store) Sync(ctx context.Context, in syncRequest) (syncResponse, error) {
	out := syncResponse{Cursor: in.Cursor, Days: []SyncDay{}}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		pushed := make([]string, 0, len(in.Days))
		if len(in.Days) > 0 || in.Settings != nil {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, syncLockID); err != nil {
				return err
			}
		}
		for _, d := range in.Days {
			pushed = append(pushed, d.Date)
			if _, err := tx.Exec(ctx, `
				INSERT INTO diet_days (day, data, updated_at) VALUES ($1, $2, $3)
				ON CONFLICT (day) DO UPDATE
				SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at, rev = nextval('diet_rev')
				WHERE diet_days.updated_at < EXCLUDED.updated_at`,
				d.Date, d.Data, d.UpdatedAt); err != nil {
				return err
			}
		}
		if st := in.Settings; st != nil {
			if _, err := tx.Exec(ctx, `
				INSERT INTO diet_settings (id, data, updated_at) VALUES (1, $1, $2)
				ON CONFLICT (id) DO UPDATE
				SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at, rev = nextval('diet_rev')
				WHERE diet_settings.updated_at < EXCLUDED.updated_at`,
				st.Data, st.UpdatedAt); err != nil {
				return err
			}
		}

		rows, err := tx.Query(ctx, `
			SELECT to_char(day, 'YYYY-MM-DD'), data, updated_at, rev FROM diet_days
			WHERE rev > $1 OR day = ANY($2::date[])
			ORDER BY rev LIMIT $3`, in.Cursor, pushed, syncPullLimit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d SyncDay
			var rev int64
			if err := rows.Scan(&d.Date, &d.Data, &d.UpdatedAt, &rev); err != nil {
				return err
			}
			d.UpdatedAt = d.UpdatedAt.UTC()
			if len(out.Days) == syncPullLimit {
				out.More = true
				break
			}
			out.Days = append(out.Days, d)
			if rev > out.Cursor {
				out.Cursor = rev
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		var st SyncSettings
		var rev int64
		err = tx.QueryRow(ctx, `SELECT data, updated_at, rev FROM diet_settings WHERE id = 1 AND (rev > $1 OR $2)`,
			in.Cursor, in.Settings != nil).Scan(&st.Data, &st.UpdatedAt, &rev)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			st.UpdatedAt = st.UpdatedAt.UTC()
			out.Settings = &st
			// With "more" set, the cursor must stay below the rows not yet sent.
			if rev > out.Cursor && !out.More {
				out.Cursor = rev
			}
		}
		return nil
	})
	return out, err
}
