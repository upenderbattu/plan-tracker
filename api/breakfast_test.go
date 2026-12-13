package main

import (
	"os"
	"strings"
	"testing"
)

// A breakfast option picked in the app reaches the connector by name.
func TestBreakfastOptionInDayPlan(t *testing.T) {
	e := setup(t)
	e.login()
	if code := e.do("POST", "/api/sync", `{"cursor":0,"days":[],"changes":[{"date":"2026-12-03","meal":"bf","data":{"items":[{"food":"ragi40","name":"Ragi","k":136,"p":2.9}],"opt":"ragi","note":"Ragi malt","by":"app"},"updatedAt":"2026-12-03T12:00:00Z"}]}`, nil); code != 200 {
		t.Fatalf("push = %d", code)
	}
	bf := meal(mustPlan(e), "bf")
	if bf["option"] != "Ragi malt" || bf["by"] != "app" || bf["changed"] != true {
		t.Fatalf("bf = %v", bf)
	}
}

// The plan's own options and library pass the startup check; broken ones don't.
func TestPlanOptionsValidated(t *testing.T) {
	src, err := os.ReadFile("../site/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := loadPlan("../site")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Library) < 40 {
		t.Fatalf("library has %d foods", len(p.Library))
	}
	for name, bad := range map[string]string{
		"unknown option food": strings.Replace(string(src), `"bread2",`, `"nope",`, 1),
		"repeated library id": strings.Replace(string(src), `"id": "naan"`, `"id": "roti"`, 1),
	} {
		dir := t.TempDir()
		os.WriteFile(dir+"/plan.json", []byte(bad), 0o644) //nolint:errcheck
		if _, err := loadPlan(dir); err == nil {
			t.Errorf("%s: loadPlan accepted it", name)
		}
	}
}
