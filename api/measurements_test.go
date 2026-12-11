package main

import (
	"strings"
	"testing"
)

type measList struct{ Measurements []Measurement }

func TestMeasurementsFlagAndPrivacy(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on") // trainee accounts
	ravi := e.invite("Ravi")
	priya := e.invite("Priya")
	rb, _ := e.accept(ravi, "ravi", "long enough pw")
	pb, _ := e.accept(priya, "priya", "long enough pw")

	var flags map[string]string
	e.do("GET", "/api/flags", "", &flags)
	if flags["measurements"] != "off" || flags["trainee_accounts"] != "on" {
		t.Fatalf("flags = %v", flags)
	}
	var v struct{ Features map[string]bool }
	rb.do("GET", "/api/t/today", "", &v)
	if v.Features["measurements"] {
		t.Fatal("measurements feature shown while the flag is off")
	}
	if code := rb.do("GET", "/api/t/measurements", "", nil); code != 403 {
		t.Fatalf("measurements with flag off = %d, want 403", code)
	}

	// Pilot: only ticked trainees.
	if code := e.do("PUT", "/api/flags/measurements", `{"state":"pilot"}`, nil); code != 200 {
		t.Fatalf("set measurements flag = %d", code)
	}
	if code := rb.do("GET", "/api/t/measurements", "", nil); code != 403 {
		t.Fatalf("non-pilot during pilot = %d, want 403", code)
	}
	e.setPilot(ravi.Trainee.ID, true)
	rb.do("GET", "/api/t/today", "", &v)
	if !v.Features["measurements"] {
		t.Fatal("pilot trainee should see measurements")
	}

	// Save, with rounding to one decimal.
	var got measList
	if code := rb.do("PUT", "/api/t/measurements/2026-12-03", `{"weightKg":81.25,"waistCm":90}`, &got); code != 200 {
		t.Fatalf("put = %d", code)
	}
	if len(got.Measurements) != 1 || *got.Measurements[0].WeightKg != 81.3 || got.Measurements[0].ChestCm != nil || got.Measurements[0].EnteredBy != "trainee" {
		t.Fatalf("saved = %+v", got.Measurements)
	}
	rb.do("PUT", "/api/t/measurements/2026-11-26", `{"weightKg":83}`, nil)
	rb.do("GET", "/api/t/measurements", "", &got)
	if len(got.Measurements) != 2 || got.Measurements[0].Date != "2026-12-03" {
		t.Fatalf("list must be newest first: %+v", got.Measurements)
	}

	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/api/t/measurements/2026-12-03", `{}`, 400},                       // nothing entered
		{"/api/t/measurements/2026-12-03", `{"weightKg":5}`, 400},           // out of range
		{"/api/t/measurements/2026-12-03", `{"chestCm":400}`, 400},          // out of range
		{"/api/t/measurements/2026-12-04", `{"weightKg":80}`, 400},          // tomorrow
		{"/api/t/measurements/2025-11-01", `{"weightKg":80}`, 400},          // over a year back
		{"/api/t/measurements/2026-12-03", `{"weightKg":80,"bmi":22}`, 400}, // unknown field
	} {
		if code := rb.do("PUT", c.path, c.body, nil); code != c.want {
			t.Errorf("PUT %s %s = %d, want %d", c.path, c.body, code, c.want)
		}
	}

	// Nobody else sees Ravi's numbers: Priya is not in the pilot yet, and once
	// she is, her list is her own.
	e.setPilot(priya.Trainee.ID, true)
	var pl measList
	if code := pb.do("GET", "/api/t/measurements", "", &pl); code != 200 || len(pl.Measurements) != 0 {
		t.Fatalf("priya sees %d %+v", code, pl.Measurements)
	}
	raw := rawGet(t, pb, "/api/t/today")
	if strings.Contains(raw, "81.3") || strings.Contains(raw, "weightKg") {
		t.Fatalf("team view leaks measurements: %s", raw)
	}
	// A trainee cannot use the coach's routes to read someone else's.
	if code := pb.do("GET", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/measurements", "", nil); code != 401 {
		t.Fatalf("trainee on coach measurements route = %d, want 401", code)
	}

	// The coach reads, adds and deletes for anyone, whatever the flag says.
	e.do("PUT", "/api/flags/measurements", `{"state":"off"}`, nil)
	var cl measList
	if code := e.do("GET", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/measurements", "", &cl); code != 200 || len(cl.Measurements) != 2 {
		t.Fatalf("coach list = %d %+v", code, cl.Measurements)
	}
	if code := e.do("PUT", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/measurements/2026-12-03", `{"weightKg":81,"chestCm":102.5}`, &cl); code != 200 {
		t.Fatalf("coach put = %d", code)
	}
	if cl.Measurements[0].EnteredBy != "coach" || *cl.Measurements[0].ChestCm != 102.5 || cl.Measurements[0].WaistCm != nil {
		t.Fatalf("coach entry = %+v (a save replaces the whole day)", cl.Measurements[0])
	}
	if code := e.do("DELETE", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/measurements/2026-11-26", "", &cl); code != 200 || len(cl.Measurements) != 1 {
		t.Fatalf("coach delete = %d %+v", code, cl.Measurements)
	}
	if code := e.do("DELETE", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/measurements/2026-11-26", "", nil); code != 404 {
		t.Fatalf("second delete = %d, want 404", code)
	}
	if code := e.do("GET", "/api/trainees/999/measurements", "", nil); code != 404 {
		t.Fatalf("unknown trainee = %d, want 404", code)
	}
	if code := e.do("PUT", "/api/flags/nope", `{"state":"on"}`, nil); code != 404 {
		t.Fatalf("unknown flag = %d, want 404", code)
	}
}

func rawGet(t *testing.T, e *testEnv, path string) string {
	t.Helper()
	r, err := e.client.Get(e.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}
