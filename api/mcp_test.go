package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const testMCPToken = "test-mcp-token-0123456789abcdef"

// mcpCall sends one JSON-RPC request to /mcp, as the claude.ai connector does.
func (e *testEnv) mcpCall(token, method string, params any) (int, map[string]any) {
	e.t.Helper()
	p, _ := json.Marshal(params)
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, p)
	req, _ := http.NewRequest("POST", e.srv.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req) // no cookie jar: the coach login must not matter
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out) //nolint:errcheck
	return resp.StatusCode, out
}

// tool calls a tool and returns its structured result, or its error text.
func (e *testEnv) tool(name string, args map[string]any) (map[string]any, string) {
	e.t.Helper()
	code, out := e.mcpCall(testMCPToken, "tools/call", map[string]any{"name": name, "arguments": args})
	if code != 200 || out["result"] == nil {
		e.t.Fatalf("%s: status %d, %v", name, code, out)
	}
	res := out["result"].(map[string]any)
	if res["isError"] == true {
		return nil, res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	return res["structuredContent"].(map[string]any), ""
}

func meal(plan map[string]any, id string) map[string]any {
	for _, m := range plan["meals"].([]any) {
		if mm := m.(map[string]any); mm["meal"] == id {
			return mm
		}
	}
	return nil
}

func TestMCPAuth(t *testing.T) {
	e := setup(t)
	for _, tok := range []string{"", "wrong", testMCPToken + "x"} {
		if code, _ := e.mcpCall(tok, "tools/list", map[string]any{}); code != 401 {
			t.Errorf("token %q: status %d, want 401", tok, code)
		}
	}
	// A coach login cookie is not enough either.
	e.login()
	req, _ := http.NewRequest("POST", e.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	if resp, _ := e.client.Do(req); resp.StatusCode != 401 {
		t.Errorf("cookie only: status %d, want 401", resp.StatusCode)
	}
	// Guessing is slowed down like password guessing (5 per minute per IP).
	e2 := setup(t)
	codes := []int{}
	for range 7 {
		c, _ := e2.mcpCall("guess", "tools/list", map[string]any{})
		codes = append(codes, c)
	}
	if codes[5] != 429 || codes[6] != 429 {
		t.Errorf("guess statuses = %v, want 429 after 5", codes)
	}
	// Without a configured token the endpoint does not exist.
	e.app.mcpTokenHash = nil
	if code, _ := e.mcpCall(testMCPToken, "tools/list", map[string]any{}); code != 404 {
		t.Errorf("unconfigured: status %d, want 404", code)
	}
}

// Requests without the token must not use up the connector's own allowance.
func TestMCPLimitCountsOnlyValidCalls(t *testing.T) {
	e := setup(t)
	e.app.mcpLimiter = newLimiter(2, time.Minute)
	for range 10 {
		e.mcpCall("guess", "tools/list", map[string]any{})
	}
	for i, want := range []int{200, 200, 429} {
		if code, _ := e.mcpCall(testMCPToken, "tools/list", map[string]any{}); code != want {
			t.Errorf("valid call %d: status %d, want %d", i+1, code, want)
		}
	}
}

func TestMCPListsTools(t *testing.T) {
	e := setup(t)
	code, out := e.mcpCall(testMCPToken, "tools/list", map[string]any{})
	if code != 200 {
		t.Fatalf("tools/list = %d %v", code, out)
	}
	names := map[string]bool{}
	for _, tl := range out["result"].(map[string]any)["tools"].([]any) {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, n := range []string{"get_day_plan", "get_day_log", "get_targets", "list_foods", "set_meal", "reset_meal", "get_week_review"} {
		if !names[n] {
			t.Errorf("missing tool %s (have %v)", n, names)
		}
	}
}

// The fake clock makes "today" Thursday 2026-12-03 in New York.
func TestMCPPlanAndChangeMeal(t *testing.T) {
	e := setup(t)
	plan, errText := e.tool("get_day_plan", map[string]any{})
	if errText != "" || plan["date"] != "2026-12-03" || plan["weekday"] != "Thursday" {
		t.Fatalf("get_day_plan = %v %s", plan, errText)
	}
	lunch := meal(plan, "lunch")
	if lunch == nil || lunch["changed"] != false || len(lunch["foods"].([]any)) == 0 {
		t.Fatalf("lunch = %v", lunch)
	}

	// "No non-veg today": lunch becomes tofu plus a custom item.
	got, errText := e.tool("set_meal", map[string]any{"meal": "lunch", "note": "Veg today", "items": []any{
		map[string]any{"food_id": "rice"}, map[string]any{"food_id": "tofu200", "servings": 1.5},
		map[string]any{"name": "Paneer tikka, 100 g", "kcal": 270, "protein_g": 18, "carbs_g": 6, "fat_g": 20},
	}})
	if errText != "" || got["changed"] != true || got["note"] != "Veg today" || len(got["foods"].([]any)) != 3 {
		t.Fatalf("set_meal = %v %s", got, errText)
	}
	if f := got["foods"].([]any)[2].(map[string]any); f["estimate"] != true {
		t.Errorf("custom item not marked estimate: %v", f)
	}

	// The change reaches the app through sync, and leaves the day log alone.
	e.login()
	var s syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[]}`, &s)
	ch := s.change("2026-12-03", "lunch")
	if ch == nil || ch["by"] != "claude" || len(ch["items"].([]any)) != 3 || len(s.Days) != 0 {
		t.Fatalf("synced change = %v, days %v", ch, s.Days)
	}
	plan, _ = e.tool("get_day_plan", map[string]any{"date": "2026-12-03"})
	if meal(plan, "lunch")["changed"] != true {
		t.Fatalf("plan after change = %v", meal(plan, "lunch"))
	}

	// A second change in the same instant (the test clock is frozen) still wins.
	e.tool("set_meal", map[string]any{"meal": "lunch", "items": []any{map[string]any{"food_id": "tofu200"}}})
	if got := meal(mustPlan(e), "lunch"); len(got["foods"].([]any)) != 1 {
		t.Fatalf("second change lost: %v", got)
	}

	// reset_meal puts the plan back.
	if _, errText := e.tool("reset_meal", map[string]any{"meal": "lunch"}); errText != "" {
		t.Fatal(errText)
	}
	if meal(mustPlan(e), "lunch")["changed"] != false {
		t.Fatal("lunch still changed after reset_meal")
	}
}

func mustPlan(e *testEnv) map[string]any {
	p, errText := e.tool("get_day_plan", map[string]any{})
	if errText != "" {
		e.t.Fatal(errText)
	}
	return p
}

func TestMCPSetMealGuardrails(t *testing.T) {
	e := setup(t)
	food := []any{map[string]any{"food_id": "tofu200"}}
	for name, args := range map[string]map[string]any{
		"bad meal":       {"meal": "snack", "items": food},
		"too far ahead":  {"meal": "lunch", "date": "2026-12-11", "items": food},
		"too far back":   {"meal": "lunch", "date": "2026-12-01", "items": food},
		"bad date":       {"meal": "lunch", "date": "Dec 3", "items": food},
		"no items":       {"meal": "lunch", "items": []any{}},
		"unknown food":   {"meal": "lunch", "items": []any{map[string]any{"food_id": "pizza"}}},
		"huge servings":  {"meal": "lunch", "items": []any{map[string]any{"food_id": "tofu200", "servings": 10}}},
		"no macros":      {"meal": "lunch", "items": []any{map[string]any{"name": "Dal"}}},
		"silly kcal":     {"meal": "lunch", "items": []any{map[string]any{"name": "Dal", "kcal": 99999}}},
		"negative":       {"meal": "lunch", "items": []any{map[string]any{"name": "Dal", "kcal": 200, "protein_g": -5}}},
		"too many items": {"meal": "lunch", "items": []any{food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0], food[0]}},
	} {
		if _, errText := e.tool("set_meal", args); errText == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	// Nothing was written.
	e.login()
	var s syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[]}`, &s)
	if len(s.Changes) != 0 {
		t.Fatalf("rejected calls wrote %v", s.Changes)
	}
	// Edge of the window: yesterday and a week ahead are fine; names are cleaned.
	for _, d := range []string{"2026-12-02", "2026-12-10"} {
		got, errText := e.tool("set_meal", map[string]any{"meal": "dinner", "date": d,
			"items": []any{map[string]any{"name": "Dal\n<b>x</b>" + strings.Repeat("y", 200), "kcal": 300, "protein_g": 15}}})
		if errText != "" {
			t.Fatalf("%s: %s", d, errText)
		}
		n := got["foods"].([]any)[0].(map[string]any)["name"].(string)
		if strings.Contains(n, "\n") || len([]rune(n)) > mcpMaxName {
			t.Errorf("name not cleaned: %q", n)
		}
	}
}

func TestMCPDayLogAndTargets(t *testing.T) {
	e := setup(t)
	e.login()
	day := `{"entries":[{"meal":"Breakfast","name":"Oats","k":300,"p":10,"c":50,"f":5,"s":1,"fi":8}],"supps":{"d3k2":true},"water":2.5,"weight":"81.2","notes":"ok"}`
	e.do("POST", "/api/sync", `{"cursor":0,"days":[{"date":"2026-12-03","data":`+day+`,"updatedAt":"2026-12-03T14:00:00Z"}],"settings":{"data":{"kcal":2000,"p":140},"updatedAt":"2026-12-03T14:00:00Z"}}`, nil)

	log, errText := e.tool("get_day_log", map[string]any{})
	if errText != "" || log["logged"] != true || log["weight"] != "81.2" || log["water_liters"] != 2.5 {
		t.Fatalf("get_day_log = %v %s", log, errText)
	}
	if tot := log["totals"].(map[string]any); tot["kcal"] != 300.0 || len(log["supplements_taken"].([]any)) != 1 {
		t.Fatalf("log totals/supps = %v", log)
	}
	if _, errText := e.tool("get_day_log", map[string]any{"date": "2026-12-04"}); errText == "" {
		t.Error("get_day_log accepted a future day")
	}
	tg, _ := e.tool("get_targets", map[string]any{})
	if tg["kcal"] != 2000.0 || tg["protein_g"] != 140.0 || tg["fiber_g"] == 0.0 {
		t.Fatalf("get_targets = %v (want saved kcal/protein, default fiber)", tg)
	}
	foods, _ := e.tool("list_foods", map[string]any{})
	if len(foods["foods"].([]any)) < 20 || len(foods["meals"].([]any)) != 5 {
		t.Fatalf("list_foods = %v", foods)
	}
	for _, f := range foods["foods"].([]any) {
		f := f.(map[string]any)
		if want := f["food_id"] == "egg" || f["food_id"] == "fish120"; f["non_veg"] != want && (f["food_id"] == "egg" || f["food_id"] == "fish120" || f["food_id"] == "tofu200" || f["food_id"] == "cottage") {
			t.Errorf("%s non_veg = %v", f["food_id"], f["non_veg"])
		}
	}
}

func TestNoOAuthDiscovery(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server", "/register"} {
		if code := e.do("GET", p, "", nil); code != 404 {
			t.Errorf("GET %s = %d, want 404", p, code)
		}
	}
}

func TestMCPWeekReview(t *testing.T) {
	e := setup(t)
	e.login()
	// Dec 3: breakfast logged; lunch marked missed with a note; dinner logged but marked partly; psyllium noted.
	day := `{"entries":[{"meal":"Breakfast","name":"Oats","k":300,"p":10},{"meal":"Dinner","name":"Trout","k":250,"p":30}],"supps":{},` +
		`"marks":{"lunch":{"s":"missed","n":"stuck in meetings"},"dinner":{"s":"partly","n":"not hungry"},"psy1":{"s":"","n":"forgot bottle"},"bf":{"s":"bogus","n":""}}}`
	e.do("POST", "/api/sync", `{"cursor":0,"days":[{"date":"2026-12-03","data":`+day+`,"updatedAt":"2026-12-03T14:00:00Z"}]}`, nil)

	r, errText := e.tool("get_week_review", map[string]any{})
	if errText != "" {
		t.Fatal(errText)
	}
	days := r["days"].([]any)
	if len(days) != 7 || r["from"] != "2026-11-27" || r["to"] != "2026-12-03" {
		t.Fatalf("range = %v..%v, %d days", r["from"], r["to"], len(days))
	}
	last := days[6].(map[string]any)
	status := map[string]string{}
	for _, m := range last["meals"].([]any) {
		m := m.(map[string]any)
		note, _ := m["note"].(string)
		status[m["meal"].(string)] = m["status"].(string) + "|" + note
	}
	want := map[string]string{"Breakfast": "eaten|", "Lunch": "missed|stuck in meetings", "Dinner": "partly|not hungry", "Golden milk": "not_logged|"}
	for k, v := range want {
		if status[k] != v {
			t.Errorf("%s = %q, want %q (all: %v)", k, status[k], v, status)
		}
	}
	other := last["other_marks"].([]any)
	if len(other) != 1 || other[0].(map[string]any)["note"] != "forgot bottle" {
		t.Errorf("other_marks = %v", other)
	}
	if c := r["missed_or_partly_counts"].(map[string]any); c["Lunch"] != 1.0 || c["Dinner"] != 1.0 || len(c) != 2 {
		t.Errorf("counts = %v", c)
	}
	if len(last["supplements_not_taken"].([]any)) == 0 {
		t.Error("supplements_not_taken empty on a logged day with no supplements")
	}
	if _, errText := e.tool("get_week_review", map[string]any{"date": "2026-12-04"}); errText == "" {
		t.Error("get_week_review accepted a future end date")
	}
	log, _ := e.tool("get_day_log", map[string]any{})
	if len(log["marked_steps"].([]any)) != 3 {
		t.Errorf("get_day_log marked_steps = %v", log["marked_steps"])
	}
}

// A half-logged day is marked so averages can leave it out; your own say wins.
func TestMCPReviewIncompleteDays(t *testing.T) {
	e := setup(t)
	e.login()
	day := func(date, kcal, extra string) string {
		return `{"date":"` + date + `","data":{"entries":[{"meal":"Lunch","name":"Food","k":` + kcal + `}],"supps":{}` + extra + `},"updatedAt":"2026-12-03T14:00:00Z"}`
	}
	// Target 2100, 1950 on light days; 60% is 1260 and 1170. Dec 2 is a Wednesday (Zone 2 in the plan).
	days := strings.Join([]string{day("2026-11-27", "1200", ""), day("2026-11-28", "1300", ""), day("2026-11-30", "800", `,"full":"y"`),
		day("2026-12-01", "2000", `,"full":"n"`), day("2026-12-02", "1200", ""), day("2026-12-03", "2000", "")}, ",")
	e.do("POST", "/api/sync", `{"cursor":0,"days":[`+days+`]}`, nil)
	r, errText := e.tool("get_week_review", map[string]any{})
	if errText != "" {
		t.Fatal(errText)
	}
	want := map[string]bool{"2026-11-27": true, "2026-11-28": false, "2026-11-29": false, "2026-11-30": false, "2026-12-01": true, "2026-12-02": false, "2026-12-03": true}
	for _, d := range r["days"].([]any) {
		d := d.(map[string]any)
		if got := d["incomplete"] == true; got != want[d["date"].(string)] {
			t.Errorf("%v incomplete = %v, want %v", d["date"], got, !got)
		}
	}
}
