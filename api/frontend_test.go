package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The front end has no build step, so nothing else would catch a typo in
// site/*.js. testdata/frontend.mjs runs the real files in Node, and checks that
// planItems() in app.js and dayPlan() here agree, day by day.
// NODE picks another node binary. Without Node the test is skipped, except in CI.
func TestFrontEnd(t *testing.T) {
	node := os.Getenv("NODE")
	if node == "" {
		node = "node"
	}
	if out, err := exec.Command(node, "--version").CombinedOutput(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("node does not run: %v %s", err, out)
		}
		t.Skipf("node does not run (set NODE to one that does): %v", err)
	}
	p, err := loadPlan("../site")
	if err != nil {
		t.Fatal(err)
	}

	type testCase struct {
		Plan    DayPlan                    `json:"plan"`
		Changes map[string]json.RawMessage `json:"changes,omitempty"`
	}
	var cases []testCase
	add := func(day time.Time, changes map[string]json.RawMessage) {
		cases = append(cases, testCase{p.dayPlan(day, changes), changes})
	}
	// Two plain weeks, then every day of each period with a week either side.
	from := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	for i := range 14 {
		add(from.AddDate(0, 0, i), nil)
	}
	for _, per := range p.Periods {
		a, _ := time.Parse(dateLayout, per.From)
		b, _ := time.Parse(dateLayout, per.To)
		for d := a.AddDate(0, 0, -7); !d.After(b.AddDate(0, 0, 7)); d = d.AddDate(0, 0, 1) {
			add(d, nil)
		}
	}
	// A week where Claude changed two meals; on rest days that adds a shake.
	change := json.RawMessage(`{"items":[{"name":"Dosa","k":210,"p":5,"c":38,"f":4,"s":1,"fi":2,"est":true},{"name":"Curd, 100 g","k":61,"p":3.5,"c":4.7,"f":3.3,"s":2.1,"fi":0}],"note":"test","by":"claude"}`)
	for i := range 7 {
		add(from.AddDate(0, 1, i), map[string]json.RawMessage{"pre": change, "lunch": change})
	}

	raw, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "cases.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "testdata/frontend.mjs", "../site", file).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
