package main

// The daily plan, read from site/plan.json (the same file the app uses), so the
// Claude connector sees exactly what the Plan tab shows. dayPlan mirrors the
// app's planItems() and mealFoods() in site/app.js: keep the two in step.

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
)

type Food struct {
	N  string  `json:"n"`
	K  float64 `json:"k"`
	P  float64 `json:"p"`
	C  float64 `json:"c"`
	F  float64 `json:"f"`
	S  float64 `json:"s"`
	Fi float64 `json:"fi"`
}

type Plan struct {
	Foods map[string]Food `json:"foods"`
	Meals []struct {
		ID      string     `json:"id"`
		Name    string     `json:"name"`
		Base    []string   `json:"base"`
		Choices []string   `json:"choices"`
		Options []struct { // breakfast options; the first is the plan's own (base)
			ID    string   `json:"id"`
			Name  string   `json:"name"`
			Foods []string `json:"foods"`
		} `json:"options"`
	} `json:"meals"`
	// Library: typical portions of everyday foods, for logging what was really
	// eaten. Only the app uses it; the server just checks it is well formed.
	Library []struct {
		ID string  `json:"id"`
		N  string  `json:"n"`
		K  float64 `json:"k"`
	} `json:"library"`
	Supplements []struct {
		ID    string `json:"id"`
		Label string `json:"l"`
		At    string `json:"at"`   // when the plan has it; "wake" = on waking
		Step  string `json:"step"` // the plan step it belongs to, a planItems() id
	} `json:"supplements"`
	// Reminders the server sends as notifications (push.go), with default times.
	Reminders []struct {
		ID string `json:"id"`
		At string `json:"at"` // HH:MM, or "wake"
	} `json:"reminders"`
	NonVeg    []string           `json:"nonVeg"` // meat, fish, eggs
	LightDays []string           `json:"lightDays"`
	Defaults  map[string]float64 `json:"defaults"`
	Week      []struct {
		Wake      string `json:"wake"`
		Shake     string `json:"shake"`
		Train     string `json:"train"`
		TrainAt   string `json:"trainAt"`
		TrainNote string `json:"trainNote"`
		Rest      bool   `json:"rest"`
	} `json:"week"`
	Rotation [][]string `json:"rotation"` // [lunch food, lunch label, dinner food, dinner label]
	// Periods change the plan for a date range (inclusive): wake-up time and food swaps.
	Periods []Period `json:"periods"`
	// Shop drives the app's shopping list; the server only checks it is complete.
	Shop struct {
		Items map[string]struct {
			N string `json:"n"`
		} `json:"items"`
		Uses map[string][][2]any `json:"uses"` // food or supplement id -> [item, amount]
	} `json:"shop"`
}

type Period struct {
	From string            `json:"from"`
	To   string            `json:"to"`
	Name string            `json:"name"`
	Wake string            `json:"wake"`
	Swap map[string]string `json:"swap"` // plan food -> food eaten instead
}

// periodOn returns the period covering date, or nil. Dates are YYYY-MM-DD, so they compare as strings.
func (p *Plan) periodOn(date string) *Period {
	for i := range p.Periods {
		if date >= p.Periods[i].From && date <= p.Periods[i].To {
			return &p.Periods[i]
		}
	}
	return nil
}

func loadPlan(staticDir string) (*Plan, error) {
	b, err := os.ReadFile(filepath.Join(staticDir, "plan.json"))
	if err != nil {
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("plan.json: %w", err)
	}
	if len(p.Week) != 7 || len(p.Rotation) != 7 || len(p.Foods) == 0 {
		return nil, fmt.Errorf("plan.json: need 7 week days, 7 rotation rows and a food table")
	}
	for _, m := range p.Meals {
		for _, id := range append(append([]string{}, m.Base...), m.Choices...) {
			if _, ok := p.Foods[id]; !ok {
				return nil, fmt.Errorf("plan.json: meal %s uses unknown food %q", m.ID, id)
			}
		}
	}
	for _, m := range p.Meals {
		seen := map[string]bool{}
		for _, o := range m.Options {
			if o.ID == "" || o.Name == "" || len(o.Foods) == 0 || seen[o.ID] {
				return nil, fmt.Errorf("plan.json: meal %s has a bad or repeated option %q", m.ID, o.ID)
			}
			seen[o.ID] = true
			for _, id := range o.Foods {
				if _, ok := p.Foods[id]; !ok {
					return nil, fmt.Errorf("plan.json: option %s of meal %s uses unknown food %q", o.ID, m.ID, id)
				}
			}
		}
	}
	libSeen := map[string]bool{}
	for _, l := range p.Library {
		if l.ID == "" || l.N == "" || l.K < 0 || libSeen[l.ID] {
			return nil, fmt.Errorf("plan.json: bad or repeated library food %q", l.ID)
		}
		libSeen[l.ID] = true
	}
	for id := range p.Foods {
		if len(p.Shop.Uses[id]) == 0 {
			return nil, fmt.Errorf("plan.json: food %q has no shop.uses entry (shopping list)", id)
		}
	}
	for id, uses := range p.Shop.Uses {
		for _, u := range uses {
			item, _ := u[0].(string)
			_, isNum := u[1].(float64)
			if _, ok := p.Shop.Items[item]; !ok || !isNum {
				return nil, fmt.Errorf("plan.json: shop.uses[%q] has a bad entry %v", id, u)
			}
		}
	}
	for _, q := range p.Periods {
		from, err1 := time.Parse(dateLayout, q.From)
		to, err2 := time.Parse(dateLayout, q.To)
		if err1 != nil || err2 != nil || to.Before(from) || q.Name == "" {
			return nil, fmt.Errorf("plan.json: bad period %q (%s to %s)", q.Name, q.From, q.To)
		}
		for a, b := range q.Swap {
			if _, ok := p.Foods[a]; !ok {
				return nil, fmt.Errorf("plan.json: period %q swaps unknown food %q", q.Name, a)
			}
			if _, ok := p.Foods[b]; !ok {
				return nil, fmt.Errorf("plan.json: period %q swaps in unknown food %q", q.Name, b)
			}
		}
	}
	for _, r := range p.Reminders {
		_, ok := clockOn(time.Now(), r.At)
		if r.ID != "weigh" && r.ID != "noon" && r.ID != "evening" || !ok && r.At != "wake" {
			return nil, fmt.Errorf("plan.json: bad reminder %q at %q", r.ID, r.At)
		}
	}
	for _, id := range p.NonVeg {
		if _, ok := p.Foods[id]; !ok {
			return nil, fmt.Errorf("plan.json: nonVeg lists unknown food %q", id)
		}
	}
	return &p, nil
}

// Macros are per portion; all in grams except kcal.
type Macros struct {
	Kcal    float64 `json:"kcal"`
	Protein float64 `json:"protein_g"`
	Carbs   float64 `json:"carbs_g"`
	Fat     float64 `json:"fat_g"`
	SatFat  float64 `json:"sat_fat_g"`
	Fiber   float64 `json:"fiber_g"`
}

func (m *Macros) add(o Macros) {
	m.Kcal += o.Kcal
	m.Protein += o.Protein
	m.Carbs += o.Carbs
	m.Fat += o.Fat
	m.SatFat += o.SatFat
	m.Fiber += o.Fiber
}

func (m Macros) rounded() Macros {
	r := func(v float64) float64 { return math.Round(v*10) / 10 }
	return Macros{r(m.Kcal), r(m.Protein), r(m.Carbs), r(m.Fat), r(m.SatFat), r(m.Fiber)}
}

func (f Food) macros(servings float64) Macros {
	return Macros{f.K * servings, f.P * servings, f.C * servings, f.F * servings, f.S * servings, f.Fi * servings}
}

// FoodLine is one food in a planned meal.
type FoodLine struct {
	FoodID   string  `json:"food_id,omitempty"`
	Name     string  `json:"name"`
	Estimate bool    `json:"estimate,omitempty"` // macros guessed, not from the food table
	Macros   Macros  `json:"macros"`
	Servings float64 `json:"servings,omitempty"`
}

type PlannedMeal struct {
	Meal    string     `json:"meal"` // id: pre, bf, lunch, dinner, night
	Name    string     `json:"name"`
	Time    string     `json:"time"`
	Foods   []FoodLine `json:"foods"`
	Totals  Macros     `json:"totals"`
	Changed bool       `json:"changed"`          // true: not the standard plan for this day
	Option  string     `json:"option,omitempty"` // breakfast option picked in the app, e.g. "Ragi malt"
	By      string     `json:"by,omitempty"`     // who changed it: claude, or app (breakfast option, rebalance)
	Note    string     `json:"note,omitempty"`
}

type DayPlan struct {
	Date        string        `json:"date"`
	Weekday     string        `json:"weekday"`
	Training    string        `json:"training"`
	TrainingAt  string        `json:"training_at"`
	RestDayCut  bool          `json:"rest_day_cut"`     // no banana, 100 g rice on rest days
	Period      string        `json:"period,omitempty"` // plan.json period in force, e.g. a no-rice stretch
	WakeAt      string        `json:"wake_at,omitempty"`
	Meals       []PlannedMeal `json:"meals"`
	Planned     Macros        `json:"planned_totals"`
	Supplements []string      `json:"supplements"` // read-only: never changed by the connector
}

// planChange is what a plan_changes row holds. Items empty = back to the plan.
type planChange struct {
	Items []changeItem `json:"items,omitempty"`
	Note  string       `json:"note,omitempty"`
	By    string       `json:"by,omitempty"`
	Opt   string       `json:"opt,omitempty"` // breakfast option id (plan.json meals[].options)
}

// changeItem uses the app's short macro names, as day log entries do.
type changeItem struct {
	FoodID string  `json:"food,omitempty"`
	Name   string  `json:"name"`
	K      float64 `json:"k"`
	P      float64 `json:"p"`
	C      float64 `json:"c"`
	F      float64 `json:"f"`
	S      float64 `json:"s"`
	Fi     float64 `json:"fi"`
	Est    bool    `json:"est,omitempty"`
}

// mealTimes mirrors the fixed times in planItems(); the shake follows the week.
var mealTimes = map[string]string{"bf": "9:00", "lunch": "12:00", "dinner": "17:00", "night": "21:00"}

func (p *Plan) dayPlan(date time.Time, changes map[string]json.RawMessage) DayPlan {
	wd := int(date.Weekday())
	w, rot := p.Week[wd], p.Rotation[wd]
	d := DayPlan{
		Date: date.Format(dateLayout), Weekday: date.Weekday().String(),
		Training: w.Train, TrainingAt: w.TrainAt, RestDayCut: w.Rest,
	}
	per := p.periodOn(d.Date)
	if per != nil {
		d.Period, d.WakeAt = per.Name, per.Wake
	}
	for _, m := range p.Meals {
		var ch planChange
		if raw, ok := changes[m.ID]; ok {
			json.Unmarshal(raw, &ch) //nolint:errcheck // a bad row just means "no change"
		}
		t := mealTimes[m.ID]
		if m.ID == "pre" {
			if w.Shake == "" && len(ch.Items) == 0 {
				continue // no pre-workout shake on this weekday
			}
			t = w.Shake
			if t == "" {
				t = w.TrainAt // a shake added on a day without one, as in planItems()
			}
		}
		pm := PlannedMeal{Meal: m.ID, Name: m.Name, Time: t}
		if len(ch.Items) > 0 {
			pm.Changed, pm.Note, pm.By = true, ch.Note, ch.By
			for _, o := range m.Options {
				if o.ID == ch.Opt {
					pm.Option = o.Name
				}
			}
			for _, it := range ch.Items {
				pm.Foods = append(pm.Foods, FoodLine{FoodID: it.FoodID, Name: it.Name, Estimate: it.Est,
					Macros: Macros{it.K, it.P, it.C, it.F, it.S, it.Fi}.rounded()})
			}
		} else {
			ids := append([]string{}, m.Base...)
			if w.Rest { // the plan's rest-day cut, as mealFoods(..., fromPlan=true)
				out := ids[:0]
				for _, id := range ids {
					switch id {
					case "banana":
						continue
					case "rice":
						id = "rice100"
					}
					out = append(out, id)
				}
				ids = out
			}
			if per != nil {
				for i, id := range ids {
					if to, ok := per.Swap[id]; ok {
						ids[i] = to
					}
				}
			}
			switch m.ID {
			case "lunch":
				ids = append(ids, rot[0])
			case "dinner":
				ids = append(ids, rot[2])
			}
			for _, id := range ids {
				f := p.Foods[id]
				pm.Foods = append(pm.Foods, FoodLine{FoodID: id, Name: f.N, Macros: f.macros(1).rounded()})
			}
		}
		for _, fl := range pm.Foods {
			pm.Totals.add(fl.Macros)
		}
		pm.Totals = pm.Totals.rounded()
		d.Planned.add(pm.Totals)
		d.Meals = append(d.Meals, pm)
	}
	d.Planned = d.Planned.rounded()
	for _, s := range p.Supplements {
		d.Supplements = append(d.Supplements, s.Label)
	}
	return d
}
