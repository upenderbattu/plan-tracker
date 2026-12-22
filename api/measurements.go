package main

// Body measurements: weight (kg) and chest, waist, hips, arm, thigh (cm), one
// entry per trainee per day. Gated by the feature flag "measurements" (on top
// of "trainee_accounts" for the trainee side). Only the trainee and the coach
// can read a person's entries; they are never on the team list.

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"
)

const (
	flagMeasurements = "measurements"
	measurementDays  = 366 // how far back an entry may be dated
	maxMeasurements  = 400 // entries returned per person
)

// Measurement is one day's numbers; a nil field was not measured.
type Measurement struct {
	Date      string    `json:"date"`
	WeightKg  *float64  `json:"weightKg"`
	ChestCm   *float64  `json:"chestCm"`
	WaistCm   *float64  `json:"waistCm"`
	HipsCm    *float64  `json:"hipsCm"`
	ArmCm     *float64  `json:"armCm"`
	ThighCm   *float64  `json:"thighCm"`
	EnteredBy string    `json:"enteredBy"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// measurementIn is what a client sends. Unknown fields are refused by decodeJSON.
type measurementIn struct {
	WeightKg *float64 `json:"weightKg"`
	ChestCm  *float64 `json:"chestCm"`
	WaistCm  *float64 `json:"waistCm"`
	HipsCm   *float64 `json:"hipsCm"`
	ArmCm    *float64 `json:"armCm"`
	ThighCm  *float64 `json:"thighCm"`
}

// validate rounds to one decimal and checks ranges; returns an error message or "".
func (m *measurementIn) validate() string {
	type field struct {
		v        **float64
		name     string
		min, max float64
	}
	seen := false
	for _, f := range []field{
		{&m.WeightKg, "weight", 20, 400},
		{&m.ChestCm, "chest", 10, 300}, {&m.WaistCm, "waist", 10, 300}, {&m.HipsCm, "hips", 10, 300},
		{&m.ArmCm, "arm", 10, 300}, {&m.ThighCm, "thigh", 10, 300},
	} {
		if *f.v == nil {
			continue
		}
		x := math.Round(**f.v*10) / 10
		if math.IsNaN(x) || x < f.min || x > f.max {
			unit := "cm"
			if f.name == "weight" {
				unit = "kg"
			}
			return f.name + " must be between " + trimFloat(f.min) + " and " + trimFloat(f.max) + " " + unit
		}
		*f.v = &x
		seen = true
	}
	if !seen {
		return "enter at least one measurement"
	}
	return ""
}

func trimFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// ---- store ----

func (s *Store) ListMeasurements(ctx context.Context, traineeID int64, limit int) ([]Measurement, error) {
	rows, err := s.db.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), weight_kg::float8, chest_cm::float8, waist_cm::float8,
		hips_cm::float8, arm_cm::float8, thigh_cm::float8, entered_by, updated_at
		FROM measurements WHERE trainee_id = $1 ORDER BY day DESC LIMIT $2`, traineeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Measurement{}
	for rows.Next() {
		var m Measurement
		if err := rows.Scan(&m.Date, &m.WeightKg, &m.ChestCm, &m.WaistCm, &m.HipsCm, &m.ArmCm, &m.ThighCm, &m.EnteredBy, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PutMeasurement replaces the day's entry (fields left out are cleared).
func (s *Store) PutMeasurement(ctx context.Context, traineeID int64, day string, m measurementIn, by string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO measurements (trainee_id, day, weight_kg, chest_cm, waist_cm, hips_cm, arm_cm, thigh_cm, entered_by)
		VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (trainee_id, day) DO UPDATE SET weight_kg = EXCLUDED.weight_kg, chest_cm = EXCLUDED.chest_cm,
			waist_cm = EXCLUDED.waist_cm, hips_cm = EXCLUDED.hips_cm, arm_cm = EXCLUDED.arm_cm, thigh_cm = EXCLUDED.thigh_cm,
			entered_by = EXCLUDED.entered_by, updated_at = now()`,
		traineeID, day, m.WeightKg, m.ChestCm, m.WaistCm, m.HipsCm, m.ArmCm, m.ThighCm, by)
	return err
}

func (s *Store) DeleteMeasurement(ctx context.Context, traineeID int64, day string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM measurements WHERE trainee_id = $1 AND day = $2::date`, traineeID, day)
	return tag.RowsAffected() > 0, err
}

// ---- shared ----

// measurementDay checks the path date: not in the future, at most a year back.
func (a *App) measurementDay(w http.ResponseWriter, r *http.Request) (string, bool) {
	day := r.PathValue("date")
	d, ok := validDate(day)
	if !ok {
		writeError(w, http.StatusBadRequest, "date must be YYYY-MM-DD")
		return "", false
	}
	today := a.today()
	if d.After(today) || d.Before(today.AddDate(0, 0, -measurementDays)) {
		writeError(w, http.StatusBadRequest, "the date must be today or within the last year")
		return "", false
	}
	return day, true
}

func (a *App) saveMeasurement(w http.ResponseWriter, r *http.Request, traineeID int64, by string) {
	day, ok := a.measurementDay(w, r)
	if !ok {
		return
	}
	var in measurementIn
	if !decodeJSON(w, r, &in) {
		return
	}
	if msg := in.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if err := a.store.PutMeasurement(r.Context(), traineeID, day, in, by); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.respondMeasurements(w, r, traineeID)
}

func (a *App) removeMeasurement(w http.ResponseWriter, r *http.Request, traineeID int64) {
	day, ok := a.measurementDay(w, r)
	if !ok {
		return
	}
	found, err := a.store.DeleteMeasurement(r.Context(), traineeID, day)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no measurements that day")
		return
	}
	a.respondMeasurements(w, r, traineeID)
}

func (a *App) respondMeasurements(w http.ResponseWriter, r *http.Request, traineeID int64) {
	list, err := a.store.ListMeasurements(r.Context(), traineeID, maxMeasurements)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"measurements": list})
}

// ---- trainee side: own entries only, never anyone else's ----

// withMeasurements adds the measurements flag check to a trainee handler.
func (a *App) withMeasurements(next func(http.ResponseWriter, *http.Request, *traineeSession)) func(http.ResponseWriter, *http.Request, *traineeSession, string) {
	return func(w http.ResponseWriter, r *http.Request, me *traineeSession, _ string) {
		st, err := a.store.FlagState(r.Context(), flagMeasurements)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if !flagAllows(st, me.Pilot) {
			writeError(w, http.StatusForbidden, "measurements are not available yet, ask your coach")
			return
		}
		next(w, r, me)
	}
}

func (a *App) traineeMeasurements(w http.ResponseWriter, r *http.Request, me *traineeSession) {
	a.respondMeasurements(w, r, me.ID)
}

func (a *App) traineePutMeasurement(w http.ResponseWriter, r *http.Request, me *traineeSession) {
	a.saveMeasurement(w, r, me.ID, "trainee")
}

func (a *App) traineeDeleteMeasurement(w http.ResponseWriter, r *http.Request, me *traineeSession) {
	a.removeMeasurement(w, r, me.ID)
}

// measurementsOn tells the trainee page whether to show the measurements card.
func (a *App) measurementsOn(ctx context.Context, me *traineeSession) (bool, error) {
	st, err := a.store.FlagState(ctx, flagMeasurements)
	return err == nil && flagAllows(st, me.Pilot), err
}

// ---- coach side: anyone's entries, whatever the flag ----

func (a *App) coachTraineeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := a.traineeIDParam(w, r)
	if !ok {
		return 0, false
	}
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return 0, false
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "no such trainee")
		return 0, false
	}
	return id, true
}

func (a *App) coachMeasurements(w http.ResponseWriter, r *http.Request) {
	if id, ok := a.coachTraineeID(w, r); ok {
		a.respondMeasurements(w, r, id)
	}
}

func (a *App) coachPutMeasurement(w http.ResponseWriter, r *http.Request) {
	if id, ok := a.coachTraineeID(w, r); ok {
		a.saveMeasurement(w, r, id, "coach")
	}
}

func (a *App) coachDeleteMeasurement(w http.ResponseWriter, r *http.Request) {
	if id, ok := a.coachTraineeID(w, r); ok {
		a.removeMeasurement(w, r, id)
	}
}
