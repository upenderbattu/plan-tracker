package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"
)

// Marks: on the Plan tab Upen can mark a step as missed or only partly done and
// add a note on why. They live in the day object as marks[itemId] = {s, n}
// (s: "missed", "partly" or "", n: the note), keyed by planItems() ids in app.js.

type itemMark struct {
	S string `json:"s"`
	N string `json:"n"`
}

// planItemNames names the trackable plan steps, by planItems() id.
var planItemNames = map[string]string{
	"wake": "Wake-up water + haleem seeds", "shake": "Pre-workout shake", "train": "Training",
	"bf": "Breakfast + supplements", "psy1": "Psyllium (11:00)", "lunch": "Lunch",
	"psy2": "Psyllium (16:30)", "dinner": "Dinner", "night": "Golden milk + night supplements",
}

// mealItem maps a meal id to its plan step id (the shake step logs the "pre" meal).
func mealItem(meal string) string {
	if meal == "pre" {
		return "shake"
	}
	return meal
}

type MarkOut struct {
	Item   string `json:"item"`
	Status string `json:"status,omitempty"` // missed, partly, or empty for a note only
	Note   string `json:"note,omitempty"`
}

// marksOut lists a day's marks in a stable order, skipping empty ones.
func marksOut(m map[string]itemMark) []MarkOut {
	out := []MarkOut{}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		mk := m[id]
		st, note := clean(mk.S, 10), clean(mk.N, 300)
		if st != "missed" && st != "partly" {
			st = ""
		}
		if st == "" && note == "" {
			continue
		}
		name := planItemNames[id]
		if name == "" {
			name = clean(id, 20)
		}
		out = append(out, MarkOut{Item: name, Status: st, Note: note})
	}
	return out
}

type ReviewMeal struct {
	Meal    string `json:"meal"`
	Changed bool   `json:"changed,omitempty"` // the plan for it was changed that day
	Status  string `json:"status"`            // eaten, partly, missed, not_logged
	Note    string `json:"note,omitempty"`
	Kcal    int    `json:"logged_kcal"`
	Protein int    `json:"logged_protein_g"`
}

type ReviewDay struct {
	Date            string       `json:"date"`
	Weekday         string       `json:"weekday"`
	PlannedTraining string       `json:"planned_training"`
	LoggedTraining  string       `json:"logged_training,omitempty"`
	Logged          bool         `json:"logged"`
	Incomplete      bool         `json:"incomplete,omitempty"` // today, or a half-logged day: not for averages
	Totals          Macros       `json:"totals"`
	Planned         Macros       `json:"planned_totals"`
	Meals           []ReviewMeal `json:"meals"`
	OtherMarks      []MarkOut    `json:"other_marks"` // missed or noted non-meal steps
	SuppsMissed     []string     `json:"supplements_not_taken"`
	Weight          string       `json:"weight,omitempty"`
	Notes           string       `json:"notes,omitempty"`
}

type ReviewOut struct {
	From         string         `json:"from"`
	To           string         `json:"to"`
	Days         []ReviewDay    `json:"days"`
	MissedCounts map[string]int `json:"missed_or_partly_counts"` // step name -> days missed or partly done
	Targets      TargetsOut     `json:"targets"`
}

func (a *App) toolWeekReview(ctx context.Context, in dateArg) (ReviewOut, error) {
	end, err := a.date(in.Date, mcpReadDays, 0)
	if err != nil {
		return ReviewOut{}, err
	}
	tg, err := a.toolTargets(ctx, struct{}{})
	if err != nil {
		return ReviewOut{}, err
	}
	out := ReviewOut{To: end.Format(dateLayout), MissedCounts: map[string]int{}, Targets: tg}
	for i := 6; i >= 0; i-- {
		t := end.AddDate(0, 0, -i)
		rd, err := a.reviewDay(ctx, t, tg, out.MissedCounts)
		if err != nil {
			return ReviewOut{}, err
		}
		out.Days = append(out.Days, rd)
	}
	out.From = out.Days[0].Date
	return out, nil
}

// incomplete tells whether a logged day should be left out of averages: today,
// or a day under 60% of its calorie target unless the user said it is complete.
// Mirrors dayState() in site/app.js.
func (a *App) incomplete(d appDay, date, planned string, kcal float64, tg TargetsOut) bool {
	if len(d.Entries) == 0 {
		return false
	}
	if date >= a.today().Format(dateLayout) {
		return true
	}
	if d.Full != "" {
		return d.Full != "y"
	}
	training, target := d.Train, tg.Kcal
	if training == "" {
		training = planned
	}
	if slices.Contains(tg.LightDays, training) {
		target -= tg.LightDayCut
	}
	return kcal < target*0.6
}

func (a *App) reviewDay(ctx context.Context, t time.Time, tg TargetsOut, counts map[string]int) (ReviewDay, error) {
	ds := t.Format(dateLayout)
	raw, changes, _, err := a.store.DayLog(ctx, ds)
	if err != nil {
		return ReviewDay{}, err
	}
	dp := a.plan.dayPlan(t, changes)
	rd := ReviewDay{Date: ds, Weekday: dp.Weekday, PlannedTraining: dp.Training, Planned: dp.Planned,
		Meals: []ReviewMeal{}, OtherMarks: []MarkOut{}, SuppsMissed: []string{}}
	var d appDay
	if raw != nil {
		if err := json.Unmarshal(raw, &d); err != nil {
			return ReviewDay{}, fmt.Errorf("day %s: %w", ds, err)
		}
	}
	byMeal := map[string]Macros{}
	for _, e := range d.Entries {
		m := Macros{e.K, e.P, e.C, e.F, e.S, e.Fi}
		rd.Totals.add(m)
		mm := byMeal[e.Meal]
		mm.add(m)
		byMeal[e.Meal] = mm
	}
	rd.Incomplete = a.incomplete(d, ds, dp.Training, rd.Totals.Kcal, tg)
	rd.Totals = rd.Totals.rounded()
	rd.Logged = len(d.Entries) > 0
	rd.LoggedTraining, rd.Weight, rd.Notes = d.Train, str(d.Weight), clean(d.Notes, 1000)

	used := map[string]bool{}
	for _, pm := range dp.Meals {
		id := mealItem(pm.Meal)
		used[id] = true
		lm, eaten := byMeal[pm.Name]
		rm := ReviewMeal{Meal: pm.Name, Changed: pm.Changed, Kcal: int(lm.Kcal + .5), Protein: int(lm.Protein + .5)}
		mk := d.Marks[id]
		switch st := clean(mk.S, 10); {
		case st == "missed" || st == "partly":
			rm.Status = st
			counts[pm.Name]++
		case eaten:
			rm.Status = "eaten"
		default:
			rm.Status = "not_logged"
		}
		rm.Note = clean(mk.N, 300)
		rd.Meals = append(rd.Meals, rm)
	}
	rest := map[string]itemMark{}
	for id, mk := range d.Marks {
		if !used[id] {
			rest[id] = mk
		}
	}
	rd.OtherMarks = marksOut(rest)
	for _, m := range rd.OtherMarks {
		if m.Status != "" {
			counts[m.Item]++
		}
	}
	if rd.Logged {
		for _, s := range a.plan.Supplements {
			if !d.Supps[s.ID] {
				rd.SuppsMissed = append(rd.SuppsMissed, s.Label)
			}
		}
	}
	return rd, nil
}

// weekReviewHint is added to the connector instructions.
const weekReviewHint = `For a weekly review, call get_week_review: per day it shows each meal as eaten, ` +
	`partly, missed or not_logged, Upen's notes on why, other missed steps and ` +
	`supplements not taken. Leave days marked incomplete (today, or half-logged) out of averages. Summarize patterns (what keeps getting missed and why), ` +
	`then propose concrete changes for the coming days and ask before calling set_meal.`
