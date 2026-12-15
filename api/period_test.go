package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func lunchFoods(t *testing.T, p *Plan, date string) (DayPlan, []string) {
	t.Helper()
	d, err := time.Parse(dateLayout, date)
	if err != nil {
		t.Fatal(err)
	}
	dp := p.dayPlan(d, nil)
	for _, m := range dp.Meals {
		if m.Meal == "lunch" {
			var ids []string
			for _, f := range m.Foods {
				ids = append(ids, f.FoodID)
			}
			return dp, ids
		}
	}
	t.Fatalf("%s: no lunch", date)
	return dp, nil
}

// A plan.json period swaps rice for potato and moves the wake-up, only inside its dates.
func TestPeriodSwapsRice(t *testing.T) {
	p, err := loadPlan("../site")
	if err != nil {
		t.Fatal(err)
	}
	p.Periods = []Period{{From: "2026-12-14", To: "2026-12-24", Name: "Test period", Wake: "5:00",
		Swap: map[string]string{"rice": "potato", "rice100": "potato100"}}}
	cases := map[string]string{
		"2026-12-14": "potato",    // Monday, first day
		"2026-12-20": "potato100", // Sunday: rest-day cut, then the swap
		"2026-12-24": "potato",    // last day
		"2026-12-25": "rice",      // after it
		"2026-12-13": "rice100",   // before it (Sunday)
	}
	for date, want := range cases {
		dp, ids := lunchFoods(t, p, date)
		if !strings.Contains(strings.Join(ids, ","), want) {
			t.Errorf("%s lunch = %v, want %s", date, ids, want)
		}
		in := date >= "2026-12-14" && date <= "2026-12-24"
		if (dp.Period != "") != in || (in && dp.WakeAt != "5:00") {
			t.Errorf("%s period = %q wake %q", date, dp.Period, dp.WakeAt)
		}
	}
}

func TestPeriodValidated(t *testing.T) {
	src, err := os.ReadFile("../site/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"unknown swap food": strings.Replace(string(src), `"rice": "potato"`, `"rice": "nope"`, 1),
		"end before start":  strings.Replace(string(src), `"to": "2026-12-24"`, `"to": "2026-12-01"`, 1),
	} {
		if bad == string(src) {
			t.Fatalf("%s: replacement did not apply", name)
		}
		dir := t.TempDir()
		os.WriteFile(dir+"/plan.json", []byte(bad), 0o644) //nolint:errcheck
		if _, err := loadPlan(dir); err == nil {
			t.Errorf("%s: loadPlan accepted it", name)
		}
	}
}
