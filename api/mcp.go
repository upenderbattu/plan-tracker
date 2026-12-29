package main

// Remote MCP server for the claude.ai custom connector ("Plan Tracker").
//
// Claude, in Upen's normal chat (web or phone), can read the day's plan, log
// and targets, and change one meal of the plan ("no non-veg today"). The
// change lands in plan_changes, which the app syncs like any other edit, so
// the Plan tab shows it. Claude never writes the meal log itself: what was
// eaten is only ever recorded by Upen in the app.
//
// Auth: a bearer token sent by the connector ("Request headers"). Only its
// SHA-256 is configured (MCP_TOKEN_SHA256, from a sealed secret); without it
// /mcp does not exist. Stateless streamable HTTP, JSON responses.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var mcpToolCalls = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "plantracker_mcp_tool_calls_total",
	Help: "Claude connector tool calls by tool and result (ok, rejected, error).",
}, []string{"tool", "result"})

const (
	mcpMaxItems     = 12
	mcpMaxNote      = 300
	mcpMaxName      = 80
	mcpPastDays     = 1 // set_meal: yesterday ...
	mcpFutureDays   = 7 // ... through a week ahead
	mcpReadDays     = 400
	mcpMaxBodyBytes = 64 << 10
)

// parseMCPTokenHash reads MCP_TOKEN_SHA256: empty = connector off.
func parseMCPTokenHash(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("MCP_TOKEN_SHA256 must be 64 hex characters (the SHA-256 of the token)")
	}
	return b, nil
}

// mcpHandler is the /mcp endpoint: token check, then the MCP server.
func (a *App) mcpHandler() http.Handler {
	server := a.newMCPServer()
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: mcpMaxBodyBytes})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(a.mcpTokenHash) == 0 {
			http.NotFound(w, r) // connector not configured
			return
		}
		ip := a.clientIP(r)
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(strings.TrimSpace(tok)))
		if !ok || subtle.ConstantTimeCompare(sum[:], a.mcpTokenHash) != 1 {
			// Failed attempts also count against the login limiter for this IP,
			// so guessing the token is as slow as guessing the password.
			if !a.limiter.allow(ip) {
				w.Header().Set("Retry-After", "60")
				writeError(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
				return
			}
			a.log.Warn("mcp: bad token", "ip", ip)
			w.Header().Set("WWW-Authenticate", `Bearer realm="plan-tracker"`)
			writeError(w, http.StatusUnauthorized, "missing or wrong bearer token")
			return
		}
		// Shared by all valid calls, so only after the token check: before it,
		// anyone could use it up and lock the connector out.
		if !a.mcpLimiter.allow("mcp") {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		h.ServeHTTP(w, r)
	})
}

const mcpInstructions = `Plan Tracker: Upen's diet plan and food log (times are local, ` +
	`dates YYYY-MM-DD, default today). Use get_day_plan before suggesting changes. ` +
	`To change what Upen will eat, call set_meal with foods from list_foods ` +
	`(food_id + servings) where possible; use custom items with estimated macros ` +
	`only when no listed food fits. Non-veg means meat, fish, seafood and eggs ` +
	`(list_foods marks them non_veg); dairy, whey and plant foods are veg. ` +
	`Try to keep the day's protein near the target ` +
	`(get_targets). Changes show up in the app's Plan tab; reset_meal undoes one. ` +
	`You cannot log meals as eaten: Upen does that in the app. ` + weekReviewHint

func (a *App) newMCPServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "plan-tracker", Version: "1.0.0"},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}

	mcp.AddTool(s, &mcp.Tool{Name: "get_day_plan", Annotations: readOnly,
		Description: "The plan for one day: training, each meal with its time, foods and macros " +
			"(including any change already made), planned totals and the supplement list."},
		tool(a, "get_day_plan", a.toolDayPlan))
	mcp.AddTool(s, &mcp.Tool{Name: "get_day_log", Annotations: readOnly,
		Description: "What Upen logged for one day in the app: foods eaten with macros, totals, " +
			"supplements taken, water, weight, waist, training, notes and plan steps marked missed or partly (with why)."},
		tool(a, "get_day_log", a.toolDayLog))
	mcp.AddTool(s, &mcp.Tool{Name: "get_targets", Annotations: readOnly,
		Description: "Upen's daily targets (kcal, protein, carbs, fat, saturated fat, fiber, water) " +
			"and weights, as set in the app."},
		tool(a, "get_targets", a.toolTargets))
	mcp.AddTool(s, &mcp.Tool{Name: "list_foods", Annotations: readOnly,
		Description: "The app's food table (food_id, portion, macros per serving) and, per meal, " +
			"the base foods and the planned protein swaps."},
		tool(a, "list_foods", a.toolFoods))
	mcp.AddTool(s, &mcp.Tool{Name: "get_week_review", Annotations: readOnly,
		Description: "Seven days ending on date (default today): per day each meal as eaten, partly, " +
			"missed or not_logged with Upen's note on why, other missed steps, supplements not taken, " +
			"logged vs planned totals, plus how often each step was missed and the targets. " +
			"Use it to summarize the week and plan the next one."},
		tool(a, "get_week_review", a.toolWeekReview))
	mcp.AddTool(s, &mcp.Tool{Name: "set_meal",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
		Description: "Replace one meal of one day's plan (yesterday to 7 days ahead) with the given foods. " +
			"It replaces the whole meal: list every food Upen should eat for it. " +
			"Prefer food_id from list_foods; for anything else give name and estimated macros. " +
			"Shows in the app's Plan tab; nothing is logged as eaten."},
		tool(a, "set_meal", a.toolSetMeal))
	mcp.AddTool(s, &mcp.Tool{Name: "reset_meal",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
		Description: "Put one meal of one day back to the standard plan, undoing set_meal."},
		tool(a, "reset_meal", a.toolResetMeal))
	return s
}

func ptr[T any](v T) *T { return &v }

// errRejected marks a bad request from Claude: its message goes back verbatim.
// Any other error is logged and Claude sees only "internal error".
type errRejected struct{ msg string }

func (e errRejected) Error() string { return e.msg }

func reject(format string, args ...any) error { return errRejected{fmt.Sprintf(format, args...)} }

// tool wraps a handler with metrics, an audit log line and error hygiene.
func tool[In, Out any](a *App, name string, h func(context.Context, In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := h(ctx, in)
		args, _ := json.Marshal(in)
		var rej errRejected
		switch {
		case err == nil:
			mcpToolCalls.WithLabelValues(name, "ok").Inc()
			a.log.Info("mcp tool", "tool", name, "args", string(args))
			return nil, out, nil
		case errors.As(err, &rej):
			mcpToolCalls.WithLabelValues(name, "rejected").Inc()
			a.log.Info("mcp tool rejected", "tool", name, "args", string(args), "reason", rej.msg)
			return nil, out, err
		default:
			mcpToolCalls.WithLabelValues(name, "error").Inc()
			a.log.Error("mcp tool failed", "tool", name, "args", string(args), "err", err)
			return nil, out, errors.New("internal error, try again later")
		}
	}
}

// date resolves an optional date argument: empty = today in APP_TZ.
func (a *App) date(s string, back, ahead int) (time.Time, error) {
	today := a.today()
	if s == "" {
		return today, nil
	}
	t, ok := validDate(s)
	if !ok {
		return time.Time{}, reject("date must be YYYY-MM-DD, got %q", s)
	}
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, a.tz)
	if t.Before(today.AddDate(0, 0, -back)) || t.After(today.AddDate(0, 0, ahead)) {
		return time.Time{}, reject("date %s is out of range: allowed %s to %s", s,
			today.AddDate(0, 0, -back).Format(dateLayout), today.AddDate(0, 0, ahead).Format(dateLayout))
	}
	return t, nil
}

type dateArg struct {
	Date string `json:"date,omitempty" jsonschema:"day as YYYY-MM-DD; default today"`
}

func (a *App) toolDayPlan(ctx context.Context, in dateArg) (DayPlan, error) {
	t, err := a.date(in.Date, mcpReadDays, mcpReadDays)
	if err != nil {
		return DayPlan{}, err
	}
	_, changes, _, err := a.store.DayLog(ctx, t.Format(dateLayout))
	if err != nil {
		return DayPlan{}, err
	}
	return a.plan.dayPlan(t, changes), nil
}

type LogEntry struct {
	Meal   string `json:"meal"`
	Name   string `json:"name"`
	Macros Macros `json:"macros"`
}

type DayLogOut struct {
	Date         string     `json:"date"`
	Logged       bool       `json:"logged"`
	Entries      []LogEntry `json:"entries"`
	Totals       Macros     `json:"totals"`
	Supplements  []string   `json:"supplements_taken"`
	WaterLiters  float64    `json:"water_liters"`
	Weight       string     `json:"weight,omitempty"`
	Waist        string     `json:"waist,omitempty"`
	Training     string     `json:"training,omitempty"`
	Notes        string     `json:"notes,omitempty"`
	ChangedMeals []string   `json:"changed_meals"` // meals whose plan was changed for this day
	Marks        []MarkOut  `json:"marked_steps"`  // steps marked missed or partly, or with a note
}

// appDay is the app's day object (blank() in app.js).
type appDay struct {
	Entries []struct {
		Meal string  `json:"meal"`
		Name string  `json:"name"`
		K    float64 `json:"k"`
		P    float64 `json:"p"`
		C    float64 `json:"c"`
		F    float64 `json:"f"`
		S    float64 `json:"s"`
		Fi   float64 `json:"fi"`
	} `json:"entries"`
	Supps  map[string]bool     `json:"supps"`
	Water  float64             `json:"water"`
	Weight any                 `json:"weight"`
	Waist  any                 `json:"waist"`
	Train  string              `json:"train"`
	Notes  string              `json:"notes"`
	Marks  map[string]itemMark `json:"marks"`
	Full   string              `json:"full"` // "y" or "n": the user's say on whether the food log is complete
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func (a *App) toolDayLog(ctx context.Context, in dateArg) (DayLogOut, error) {
	t, err := a.date(in.Date, mcpReadDays, 0)
	if err != nil {
		return DayLogOut{}, err
	}
	raw, changes, _, err := a.store.DayLog(ctx, t.Format(dateLayout))
	if err != nil {
		return DayLogOut{}, err
	}
	out := DayLogOut{Date: t.Format(dateLayout), Entries: []LogEntry{}, Supplements: []string{}, ChangedMeals: []string{}, Marks: []MarkOut{}}
	for meal, c := range changes {
		var ch planChange
		if json.Unmarshal(c, &ch) == nil && len(ch.Items) > 0 {
			out.ChangedMeals = append(out.ChangedMeals, meal)
		}
	}
	sort.Strings(out.ChangedMeals)
	if raw == nil {
		return out, nil
	}
	var d appDay
	if err := json.Unmarshal(raw, &d); err != nil {
		return out, fmt.Errorf("day %s: %w", out.Date, err)
	}
	for _, e := range d.Entries {
		m := Macros{e.K, e.P, e.C, e.F, e.S, e.Fi}
		out.Totals.add(m)
		out.Entries = append(out.Entries, LogEntry{Meal: e.Meal, Name: e.Name, Macros: m.rounded()})
	}
	out.Totals = out.Totals.rounded()
	for _, s := range a.plan.Supplements {
		if d.Supps[s.ID] {
			out.Supplements = append(out.Supplements, s.Label)
		}
	}
	out.Logged = len(d.Entries) > 0
	out.Marks = marksOut(d.Marks)
	out.WaterLiters, out.Weight, out.Waist, out.Training, out.Notes = d.Water, str(d.Weight), str(d.Waist), d.Train, d.Notes
	return out, nil
}

type TargetsOut struct {
	Kcal          float64  `json:"kcal"`
	Protein       float64  `json:"protein_g"`
	Carbs         float64  `json:"carbs_g"`
	Fat           float64  `json:"fat_g"`
	SatFatMax     float64  `json:"sat_fat_max_g"`
	Fiber         float64  `json:"fiber_g"`
	WaterLiters   float64  `json:"water_liters"`
	LightDayCut   float64  `json:"light_day_kcal_cut"`
	LightDays     []string `json:"light_training_days"` // logged training types that get the cut
	StartWeightKg float64  `json:"start_weight_kg"`
	GoalWeightKg  float64  `json:"goal_weight_kg"`
}

func (a *App) toolTargets(ctx context.Context, _ struct{}) (TargetsOut, error) {
	_, _, raw, err := a.store.DayLog(ctx, a.today().Format(dateLayout))
	if err != nil {
		return TargetsOut{}, err
	}
	s := map[string]float64{}
	for k, v := range a.plan.Defaults {
		s[k] = v
	}
	if raw != nil {
		var saved map[string]any
		if json.Unmarshal(raw, &saved) == nil {
			for k, v := range saved {
				if f, ok := v.(float64); ok {
					s[k] = f
				}
			}
		}
	}
	return TargetsOut{Kcal: s["kcal"], Protein: s["p"], Carbs: s["c"], Fat: s["f"], SatFatMax: s["s"],
		Fiber: s["fi"], WaterLiters: s["w"], LightDayCut: s["rest"], LightDays: a.plan.LightDays,
		StartWeightKg: s["sw"], GoalWeightKg: s["gw"]}, nil
}

type FoodOut struct {
	FoodID string `json:"food_id"`
	Name   string `json:"name"`    // includes the portion
	NonVeg bool   `json:"non_veg"` // meat, fish, seafood or eggs
	Macros Macros `json:"macros_per_serving"`
}

type MealFoodsOut struct {
	Meal    string   `json:"meal"`
	Name    string   `json:"name"`
	Base    []string `json:"base_food_ids"`
	Choices []string `json:"protein_swap_food_ids,omitempty"`
}

type FoodsOut struct {
	Foods []FoodOut      `json:"foods"`
	Meals []MealFoodsOut `json:"meals"`
}

func (a *App) toolFoods(_ context.Context, _ struct{}) (FoodsOut, error) {
	out := FoodsOut{}
	nonVeg := map[string]bool{}
	for _, id := range a.plan.NonVeg {
		nonVeg[id] = true
	}
	for id, f := range a.plan.Foods {
		out.Foods = append(out.Foods, FoodOut{FoodID: id, Name: f.N, NonVeg: nonVeg[id], Macros: f.macros(1).rounded()})
	}
	sort.Slice(out.Foods, func(i, j int) bool { return out.Foods[i].FoodID < out.Foods[j].FoodID })
	for _, m := range a.plan.Meals {
		out.Meals = append(out.Meals, MealFoodsOut{Meal: m.ID, Name: m.Name, Base: m.Base, Choices: m.Choices})
	}
	return out, nil
}

type SetMealItem struct {
	FoodID   string  `json:"food_id,omitempty" jsonschema:"a food_id from list_foods; macros come from the food table"`
	Servings float64 `json:"servings,omitempty" jsonschema:"servings of food_id, 0.25 to 4; default 1"`
	Name     string  `json:"name,omitempty" jsonschema:"for a food not in list_foods: name with portion, e.g. 'Paneer bhurji, 150 g'"`
	Kcal     float64 `json:"kcal,omitempty" jsonschema:"estimated kcal (custom foods only)"`
	Protein  float64 `json:"protein_g,omitempty" jsonschema:"estimated protein in g (custom foods only)"`
	Carbs    float64 `json:"carbs_g,omitempty" jsonschema:"estimated carbs in g (custom foods only)"`
	Fat      float64 `json:"fat_g,omitempty" jsonschema:"estimated fat in g (custom foods only)"`
	SatFat   float64 `json:"sat_fat_g,omitempty" jsonschema:"estimated saturated fat in g (custom foods only)"`
	Fiber    float64 `json:"fiber_g,omitempty" jsonschema:"estimated fiber in g (custom foods only)"`
}

type SetMealIn struct {
	Date  string        `json:"date,omitempty" jsonschema:"day as YYYY-MM-DD, yesterday to 7 days ahead; default today"`
	Meal  string        `json:"meal" jsonschema:"meal id: pre, bf, lunch, dinner or night"`
	Items []SetMealItem `json:"items" jsonschema:"every food for this meal, 1 to 12 items"`
	Note  string        `json:"note,omitempty" jsonschema:"short reason shown in the app, e.g. 'Veg today'"`
}

type MealArg struct {
	Date string `json:"date,omitempty" jsonschema:"day as YYYY-MM-DD, yesterday to 7 days ahead; default today"`
	Meal string `json:"meal" jsonschema:"meal id: pre, bf, lunch, dinner or night"`
}

// clean trims s, drops control characters and caps its length.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

func (a *App) mealArg(date, meal string) (time.Time, error) {
	if !planMeals[meal] {
		return time.Time{}, reject("meal must be one of pre, bf, lunch, dinner, night; got %q", meal)
	}
	return a.date(date, mcpPastDays, mcpFutureDays)
}

// macro bounds per custom item: generous, but they catch nonsense.
func checkMacro(name string, v, max float64) error {
	if v < 0 || v > max || v != v {
		return reject("%s must be between 0 and %g", name, max)
	}
	return nil
}

func (a *App) toolSetMeal(ctx context.Context, in SetMealIn) (PlannedMeal, error) {
	t, err := a.mealArg(in.Date, in.Meal)
	if err != nil {
		return PlannedMeal{}, err
	}
	if len(in.Items) == 0 || len(in.Items) > mcpMaxItems {
		return PlannedMeal{}, reject("give 1 to %d items (to undo a change, use reset_meal)", mcpMaxItems)
	}
	ch := planChange{Note: clean(in.Note, mcpMaxNote), By: "claude"}
	for i, it := range in.Items {
		if it.FoodID != "" {
			f, ok := a.plan.Foods[it.FoodID]
			if !ok {
				return PlannedMeal{}, reject("item %d: unknown food_id %q (see list_foods)", i+1, it.FoodID)
			}
			q := it.Servings
			if q == 0 {
				q = 1
			}
			if q < 0.25 || q > 4 {
				return PlannedMeal{}, reject("item %d: servings must be 0.25 to 4", i+1)
			}
			name := f.N
			if q != 1 {
				name = fmt.Sprintf("%s ×%g", f.N, q)
			}
			m := f.macros(q).rounded()
			ch.Items = append(ch.Items, changeItem{FoodID: it.FoodID, Name: name,
				K: m.Kcal, P: m.Protein, C: m.Carbs, F: m.Fat, S: m.SatFat, Fi: m.Fiber})
			continue
		}
		name := clean(it.Name, mcpMaxName)
		if name == "" {
			return PlannedMeal{}, reject("item %d: give food_id, or name with estimated macros", i+1)
		}
		for _, c := range []struct {
			n      string
			v, max float64
		}{{"kcal", it.Kcal, 2000}, {"protein_g", it.Protein, 150}, {"carbs_g", it.Carbs, 300},
			{"fat_g", it.Fat, 150}, {"sat_fat_g", it.SatFat, 60}, {"fiber_g", it.Fiber, 60}} {
			if err := checkMacro(fmt.Sprintf("item %d: %s", i+1, c.n), c.v, c.max); err != nil {
				return PlannedMeal{}, err
			}
		}
		if it.Kcal == 0 {
			return PlannedMeal{}, reject("item %d: custom foods need estimated kcal and macros", i+1)
		}
		m := Macros{it.Kcal, it.Protein, it.Carbs, it.Fat, it.SatFat, it.Fiber}.rounded()
		ch.Items = append(ch.Items, changeItem{Name: name, Est: true,
			K: m.Kcal, P: m.Protein, C: m.Carbs, F: m.Fat, S: m.SatFat, Fi: m.Fiber})
	}
	return a.writeMeal(ctx, t, in.Meal, ch)
}

func (a *App) toolResetMeal(ctx context.Context, in MealArg) (PlannedMeal, error) {
	t, err := a.mealArg(in.Date, in.Meal)
	if err != nil {
		return PlannedMeal{}, err
	}
	return a.writeMeal(ctx, t, in.Meal, planChange{}) // {} = back to the plan
}

func (a *App) writeMeal(ctx context.Context, t time.Time, meal string, ch planChange) (PlannedMeal, error) {
	data, err := json.Marshal(ch)
	if err != nil {
		return PlannedMeal{}, err
	}
	day := t.Format(dateLayout)
	if _, err := a.store.SetPlanChange(ctx, SyncChange{Date: day, Meal: meal, Data: data, UpdatedAt: a.now().UTC()}); err != nil {
		return PlannedMeal{}, err
	}
	_, changes, _, err := a.store.DayLog(ctx, day)
	if err != nil {
		return PlannedMeal{}, err
	}
	for _, m := range a.plan.dayPlan(t, changes).Meals {
		if m.Meal == meal {
			return m, nil
		}
	}
	// The pre-workout shake is not planned every day; the change is still kept.
	return PlannedMeal{Meal: meal, Changed: len(ch.Items) > 0, Note: "no " + meal + " on " + t.Weekday().String() + "'s plan"}, nil
}
