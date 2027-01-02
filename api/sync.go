package main

// Diet sync (step 5). The phone stays the primary copy and works offline; this
// endpoint lets every device push what it changed and pull what it is missing.
//
//   POST /api/sync  {"cursor": 41, "days": [{"date", "data", "updatedAt"}],
//                    "changes": [{"date", "meal", "data", "updatedAt"}], "settings": {...}|null}
//   200             {"cursor": 57, "days": [...], "changes": [...], "settings": {...}|null, "more": false}
//
// days:    the log of one day (what was eaten, supplements, weight...).
// changes: a change to one meal of one day's plan (api/mcp.go, the Claude connector).
// The response carries every row with rev > cursor, plus the current row of
// everything pushed in this request, so a device whose push was not taken learns
// the stored row immediately.
//
// Conflicts, days: a pushed day names the revision it was edited from ("base";
// 0 = the device knows of no stored copy). If the stored day has another
// revision, someone else changed it meanwhile: the push is not written, the
// device merges both edits (mergeDay in site/app.js) and pushes the result. A
// day without "base" (app versions before 2026-12-22, and a device's first upload) falls
// back to last write wins by updatedAt.
// Conflicts, plan changes and settings: last write wins per row, by updatedAt.
// Except settings.foods (the user's own foods and saved meals): those merge one
// by one, by their `at`, so two devices can't erase each other's (mergeFoods).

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
	syncMaxBody     = 2 << 20   // a first upload of about a year of days fits
	syncMaxRows     = 400       // days + changes per request; the app sends at most 200 of each
	syncMaxDayBytes = 64 << 10  // one day's JSON
	syncMaxSettings = 256 << 10 // settings hold the user's own foods and saved meals
	syncPullLimit   = 500       // rows per response; "more" says ask again
	syncLockID      = 7_270_302
)

// The meals a plan change may touch (ids from site/plan.json). Supplements and
// everything else in the plan are never changed through sync or the connector.
var planMeals = map[string]bool{"pre": true, "bf": true, "lunch": true, "dinner": true, "night": true}

type SyncDay struct {
	Date      string          `json:"date"`
	Data      json.RawMessage `json:"data"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Base      *int64          `json:"base,omitempty"` // pushes only: the rev this edit started from
	Rev       int64           `json:"rev,omitempty"`  // responses only: the stored rev
}

type SyncChange struct {
	Date      string          `json:"date"`
	Meal      string          `json:"meal"`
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
	Changes  []SyncChange  `json:"changes"`
	Settings *SyncSettings `json:"settings"`
}

type syncResponse struct {
	Cursor   int64         `json:"cursor"`
	Days     []SyncDay     `json:"days"`
	Changes  []SyncChange  `json:"changes"`
	Settings *SyncSettings `json:"settings"`
	More     bool          `json:"more"`
}

// isObject reports whether raw is a JSON object (the only shape a day, a plan
// change or the settings can have), without decoding it.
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
	if in.Cursor < 0 || len(in.Days)+len(in.Changes) > syncMaxRows {
		writeError(w, http.StatusBadRequest, "bad cursor or too many rows")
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
	okData := func(raw json.RawMessage, t time.Time) bool {
		return isObject(raw) && len(raw) <= syncMaxDayBytes && !t.IsZero()
	}
	seen := map[string]bool{}
	for i, d := range in.Days {
		if _, ok := validDate(d.Date); !ok || seen[d.Date] {
			writeError(w, http.StatusBadRequest, "each day needs a unique date YYYY-MM-DD")
			return
		}
		seen[d.Date] = true
		if !okData(d.Data, d.UpdatedAt) {
			writeError(w, http.StatusBadRequest, "each day needs data (a JSON object, at most 64 KB) and updatedAt")
			return
		}
		in.Days[i].UpdatedAt = clamp(d.UpdatedAt)
	}
	seen = map[string]bool{}
	for i, c := range in.Changes {
		key := c.Date + "|" + c.Meal
		if _, ok := validDate(c.Date); !ok || !planMeals[c.Meal] || seen[key] {
			writeError(w, http.StatusBadRequest, "each plan change needs a date, a meal (pre, bf, lunch, dinner, night), once each")
			return
		}
		seen[key] = true
		if !okData(c.Data, c.UpdatedAt) {
			writeError(w, http.StatusBadRequest, "each plan change needs data (a JSON object) and updatedAt")
			return
		}
		in.Changes[i].UpdatedAt = clamp(c.UpdatedAt)
	}
	if s := in.Settings; s != nil {
		if !isObject(s.Data) || len(s.Data) > syncMaxSettings || s.UpdatedAt.IsZero() {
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
	out := syncResponse{Cursor: in.Cursor, Days: []SyncDay{}, Changes: []SyncChange{}}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if len(in.Days) > 0 || len(in.Changes) > 0 || in.Settings != nil {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, syncLockID); err != nil {
				return err
			}
		}
		pushedDays := make([]string, 0, len(in.Days))
		for _, d := range in.Days {
			pushedDays = append(pushedDays, d.Date)
			// With a base, updated_at still only moves forward, so a device on the
			// old app can't win with an edit older than the merged one.
			if _, err := tx.Exec(ctx, `
				INSERT INTO diet_days (day, data, updated_at) VALUES ($1, $2, $3)
				ON CONFLICT (day) DO UPDATE
				SET data = EXCLUDED.data, rev = nextval('diet_rev'),
				    updated_at = GREATEST(EXCLUDED.updated_at, diet_days.updated_at + interval '1 millisecond')
				WHERE CASE WHEN $4::bigint IS NULL THEN diet_days.updated_at < EXCLUDED.updated_at
				           ELSE diet_days.rev = $4 END`,
				d.Date, d.Data, d.UpdatedAt, d.Base); err != nil {
				return err
			}
		}
		pushedChanges := make([]string, 0, len(in.Changes))
		for _, c := range in.Changes {
			pushedChanges = append(pushedChanges, c.Date+"|"+c.Meal)
			if err := upsertPlanChange(ctx, tx, c); err != nil {
				return err
			}
		}
		if st := in.Settings; st != nil {
			if err := upsertSettings(ctx, tx, *st); err != nil {
				return err
			}
		}

		// Days and plan changes share one rev sequence; reading them as one list
		// ordered by rev keeps the cursor correct when a response is cut short.
		rows, err := tx.Query(ctx, `
			SELECT 'day', to_char(day, 'YYYY-MM-DD'), '', data, updated_at, rev FROM diet_days
			WHERE rev > $1 OR day = ANY($2::date[])
			UNION ALL
			SELECT 'change', to_char(day, 'YYYY-MM-DD'), meal, data, updated_at, rev FROM plan_changes
			WHERE rev > $1 OR (to_char(day, 'YYYY-MM-DD') || '|' || meal) = ANY($3::text[])
			ORDER BY 6 LIMIT $4`, in.Cursor, pushedDays, pushedChanges, syncPullLimit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var kind, date, meal string
			var data json.RawMessage
			var at time.Time
			var rev int64
			if err := rows.Scan(&kind, &date, &meal, &data, &at, &rev); err != nil {
				return err
			}
			if n == syncPullLimit {
				out.More = true
				break
			}
			n++
			if kind == "day" {
				out.Days = append(out.Days, SyncDay{Date: date, Data: data, UpdatedAt: at.UTC(), Rev: rev})
			} else {
				out.Changes = append(out.Changes, SyncChange{Date: date, Meal: meal, Data: data, UpdatedAt: at.UTC()})
			}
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

// upsertSettings stores the settings if they are newer than the stored ones.
// Either way the user's own foods of both sides are kept. Callers hold the sync
// lock (see Sync).
func upsertSettings(ctx context.Context, tx pgx.Tx, in SyncSettings) error {
	var stored json.RawMessage
	err := tx.QueryRow(ctx, `SELECT data FROM diet_settings WHERE id = 1`).Scan(&stored)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	data, _ := mergeFoods(in.Data, stored)
	tag, err := tx.Exec(ctx, `
		INSERT INTO diet_settings (id, data, updated_at) VALUES (1, $1, $2)
		ON CONFLICT (id) DO UPDATE
		SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at, rev = nextval('diet_rev')
		WHERE diet_settings.updated_at < EXCLUDED.updated_at`, data, in.UpdatedAt)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	if data, added := mergeFoods(stored, in.Data); added {
		_, err = tx.Exec(ctx, `UPDATE diet_settings SET data = $1, rev = nextval('diet_rev') WHERE id = 1`, data)
	}
	return err
}

// mergeFoods returns the settings `into` with the foods of `from` that are
// missing there or changed later (`at`, in ms), and whether there were any. The
// app does the same (mergeFoods in site/app.js).
func mergeFoods(into, from json.RawMessage) (json.RawMessage, bool) {
	foodsOf := func(raw json.RawMessage) (all, foods map[string]json.RawMessage) {
		if json.Unmarshal(raw, &all) != nil || json.Unmarshal(all["foods"], &foods) != nil {
			foods = nil
		}
		return all, foods
	}
	at := func(f json.RawMessage) float64 {
		var v struct {
			At float64 `json:"at"`
		}
		if json.Unmarshal(f, &v) != nil {
			return 0
		}
		return v.At
	}
	all, foods := foodsOf(into)
	_, other := foodsOf(from)
	added := false
	for id, f := range other {
		if have, ok := foods[id]; !ok || at(f) > at(have) {
			if foods == nil {
				foods = map[string]json.RawMessage{}
			}
			foods[id], added = f, true
		}
	}
	if !added || all == nil {
		return into, false
	}
	var err error
	if all["foods"], err = json.Marshal(foods); err != nil {
		return into, false
	}
	out, err := json.Marshal(all)
	if err != nil {
		return into, false
	}
	return out, true
}

// upsertPlanChange writes one meal change if it is newer than the stored one.
// Callers hold the sync lock (see Sync).
func upsertPlanChange(ctx context.Context, tx pgx.Tx, c SyncChange) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO plan_changes (day, meal, data, updated_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (day, meal) DO UPDATE
		SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at, rev = nextval('diet_rev')
		WHERE plan_changes.updated_at < EXCLUDED.updated_at`,
		c.Date, c.Meal, c.Data, c.UpdatedAt)
	return err
}

// SetPlanChange writes a plan change made on the server (the Claude connector)
// under the sync lock, so devices pick it up. A server write is always the
// newest: its time is at least 1 ms after the stored one, even if two writes
// land in the same millisecond or a device's clock ran ahead (pushes are
// clamped to server time, so that gap is small). Returns the time stored.
func (s *Store) SetPlanChange(ctx context.Context, c SyncChange) (time.Time, error) {
	var at time.Time
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, syncLockID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO plan_changes (day, meal, data, updated_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (day, meal) DO UPDATE
			SET data = EXCLUDED.data, rev = nextval('diet_rev'),
			    updated_at = GREATEST(EXCLUDED.updated_at, plan_changes.updated_at + interval '1 millisecond')
			RETURNING updated_at`,
			c.Date, c.Meal, c.Data, c.UpdatedAt.Truncate(time.Millisecond)).Scan(&at)
	})
	return at.UTC(), err
}

// DayLog returns one day's log (nil if nothing logged), the plan changes for
// that day by meal, and the synced settings (nil if never synced).
func (s *Store) DayLog(ctx context.Context, day string) (log json.RawMessage, changes map[string]json.RawMessage, settings json.RawMessage, err error) {
	err = s.db.QueryRow(ctx, `SELECT data FROM diet_days WHERE day = $1`, day).Scan(&log)
	if errors.Is(err, pgx.ErrNoRows) {
		log, err = nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	changes = map[string]json.RawMessage{}
	rows, err := s.db.Query(ctx, `SELECT meal, data FROM plan_changes WHERE day = $1`, day)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var meal string
		var data json.RawMessage
		if err := rows.Scan(&meal, &data); err != nil {
			return nil, nil, nil, err
		}
		changes[meal] = data
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	err = s.db.QueryRow(ctx, `SELECT data FROM diet_settings WHERE id = 1`).Scan(&settings)
	if errors.Is(err, pgx.ErrNoRows) {
		settings, err = nil, nil
	}
	return log, changes, settings, err
}
