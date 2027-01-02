package main

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newBrowser is another device with its own cookies, on the same server.
func (e *testEnv) newBrowser() *testEnv {
	jar, _ := cookiejar.New(nil)
	return &testEnv{t: e.t, srv: e.srv, client: &http.Client{Jar: jar}, app: e.app}
}

type invited struct {
	Trainee    Trainee
	InvitePath string
}

func (e *testEnv) setFlag(state string) {
	e.t.Helper()
	if code := e.do("PUT", "/api/flags/trainee_accounts", `{"state":"`+state+`"}`, nil); code != 200 {
		e.t.Fatalf("set flag %s = %d", state, code)
	}
}

func (e *testEnv) invite(name string) invited {
	e.t.Helper()
	var inv invited
	if code := e.do("POST", "/api/trainees", `{"name":"`+name+`"}`, &inv); code != 201 {
		e.t.Fatalf("create trainee %s = %d", name, code)
	}
	if !strings.HasPrefix(inv.InvitePath, "/t/invite/") {
		e.t.Fatalf("invite path = %q", inv.InvitePath)
	}
	return inv
}

func (e *testEnv) setPilot(id int64, on bool) {
	e.t.Helper()
	body := `{"pilot":false}`
	if on {
		body = `{"pilot":true}`
	}
	if code := e.do("PATCH", "/api/trainees/"+itoa(id), body, nil); code != 200 {
		e.t.Fatalf("pilot = %d", code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func tokenOf(inv invited) string { return strings.TrimPrefix(inv.InvitePath, "/t/invite/") }

// accept opens the invite in a new browser and sets username and password.
func (e *testEnv) accept(inv invited, username, password string) (*testEnv, int) {
	e.t.Helper()
	b := e.newBrowser()
	code := b.do("POST", "/api/t/invite", `{"token":"`+tokenOf(inv)+`","username":"`+username+`","password":"`+password+`"}`, nil)
	return b, code
}

type todayView struct {
	Name    string
	Date    string
	Workout *Workout
	Mine    struct {
		Done bool
		Note string
	}
	Team    []teamMember
	History []historyDay
}

// The flag gates everything a trainee can do; off means nothing works.
func TestTraineeFlagGates(t *testing.T) {
	e := setup(t)
	e.login()
	var flags map[string]string
	e.do("GET", "/api/flags", "", &flags)
	if flags["trainee_accounts"] != "off" {
		t.Fatalf("default flag = %v, want off", flags)
	}
	ravi := e.invite("Ravi")
	anon := e.newBrowser()
	if code := anon.do("GET", "/api/t/invite/"+tokenOf(ravi), "", nil); code != 403 {
		t.Fatalf("invite info with flag off = %d, want 403", code)
	}
	if _, code := e.accept(ravi, "ravi", "long enough pw"); code != 403 {
		t.Fatalf("accept with flag off = %d, want 403", code)
	}

	e.setFlag("pilot")
	if _, code := e.accept(ravi, "ravi", "long enough pw"); code != 403 {
		t.Fatalf("accept as non-pilot during pilot = %d, want 403", code)
	}
	e.setPilot(ravi.Trainee.ID, true)
	b, code := e.accept(ravi, "ravi", "long enough pw")
	if code != 200 {
		t.Fatalf("accept as pilot = %d", code)
	}
	if code := b.do("GET", "/api/t/today", "", nil); code != 200 {
		t.Fatalf("today as pilot = %d", code)
	}

	// Turning the flag off locks out sessions that already exist, at once.
	e.setFlag("off")
	if code := b.do("GET", "/api/t/today", "", nil); code != 403 {
		t.Fatalf("today after flag off = %d, want 403", code)
	}
	if code := b.do("POST", "/api/t/login", `{"username":"ravi","password":"long enough pw"}`, nil); code != 403 {
		t.Fatalf("login with flag off = %d, want 403", code)
	}
	e.setFlag("on")
	if code := b.do("GET", "/api/t/today", "", nil); code != 200 {
		t.Fatalf("today with flag on = %d", code)
	}
	if code := e.do("PUT", "/api/flags/trainee_accounts", `{"state":"maybe"}`, nil); code != 400 {
		t.Fatalf("bad flag state = %d, want 400", code)
	}
}

// A trainee session must never reach the tracker, the diet data or any coach endpoint.
func TestTraineeCannotActAsCoach(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on")
	b, code := e.accept(e.invite("Ravi"), "ravi", "long enough pw")
	if code != 200 {
		t.Fatalf("accept = %d", code)
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/me", ""},
		{"GET", "/api/workouts", ""},
		{"PUT", "/api/workouts/2026-12-03", `{"title":"x","body":""}`},
		{"GET", "/api/share", ""},
		{"POST", "/api/sync", `{"cursor":0,"days":[]}`},
		{"GET", "/api/flags", ""},
		{"PUT", "/api/flags/trainee_accounts", `{"state":"on"}`},
		{"GET", "/api/trainees", ""},
		{"POST", "/api/trainees", `{"name":"Mallory"}`},
		{"PATCH", "/api/trainees/1", `{"pilot":true}`},
		{"POST", "/api/trainees/1/invite", ""},
		{"GET", "/api/done?from=2026-12-01&to=2026-12-03", ""},
	} {
		if code := b.do(c.method, c.path, c.body, nil); code != 401 {
			t.Errorf("trainee %s %s = %d, want 401", c.method, c.path, code)
		}
	}
	b.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, p := range []string{"/", "/app.js", "/plan.json"} {
		r, err := b.client.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusSeeOther {
			t.Errorf("trainee GET %s = %d, want 303 to the coach login", p, r.StatusCode)
		}
	}
	// And the coach cookie does not log anyone in as a trainee.
	if code := e.do("GET", "/api/t/today", "", nil); code != 401 {
		t.Errorf("coach on trainee API = %d, want 401", code)
	}
}

func TestTraineeInviteLoginAndReset(t *testing.T) {
	e := setup(t)
	e.app.teamLimiter = newLimiter(100, time.Minute) // this test makes many login attempts on purpose
	e.login()
	e.setFlag("on")
	ravi := e.invite("Ravi")
	if code := e.do("POST", "/api/trainees", `{"name":"  ravi "}`, nil); code != 409 {
		t.Fatalf("duplicate name = %d, want 409", code)
	}
	if _, code := e.accept(ravi, "ravi", "short"); code != 400 {
		t.Fatalf("short password = %d, want 400", code)
	}
	if _, code := e.accept(ravi, "Bad Name!", "long enough pw"); code != 400 {
		t.Fatalf("bad username = %d, want 400", code)
	}
	b, code := e.accept(ravi, "Ravi", "long enough pw")
	if code != 200 {
		t.Fatalf("accept = %d", code)
	}
	if _, code := e.accept(ravi, "ravi2", "long enough pw"); code != 404 {
		t.Fatalf("reusing an invite = %d, want 404", code)
	}
	// Another trainee cannot take the same username.
	priya := e.invite("Priya")
	if _, code := e.accept(priya, "ravi", "long enough pw"); code != 409 {
		t.Fatalf("taken username = %d, want 409", code)
	}

	// Username is stored lower-case; login is case-insensitive on it.
	other := e.newBrowser()
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"username":"ravi","password":"wrong password"}`, 401},
		{`{"username":"nobody","password":"long enough pw"}`, 401},
		{`{"username":"RAVI","password":"long enough pw"}`, 200},
	} {
		if code := other.do("POST", "/api/t/login", c.body, nil); code != c.want {
			t.Errorf("login %s = %d, want %d", c.body, code, c.want)
		}
	}

	// Password reset: a new invite keeps the username, ends old sessions.
	var re invited
	if code := e.do("POST", "/api/trainees/"+itoa(ravi.Trainee.ID)+"/invite", "", &re); code != 200 {
		t.Fatalf("reinvite = %d", code)
	}
	var info map[string]any
	if code := e.newBrowser().do("GET", "/api/t/invite/"+tokenOf(re), "", &info); code != 200 || info["username"] != "ravi" || info["name"] != "Ravi" {
		t.Fatalf("reset invite info = %d %v", code, info)
	}
	if _, code := e.accept(re, "ignored", "a brand new password"); code != 200 {
		t.Fatalf("reset = %d", code)
	}
	if code := b.do("GET", "/api/t/today", "", nil); code != 401 {
		t.Fatalf("old session after reset = %d, want 401", code)
	}
	if code := other.do("POST", "/api/t/login", `{"username":"ravi","password":"a brand new password"}`, nil); code != 200 {
		t.Fatalf("login with new password = %d", code)
	}

	// Disabling ends the session and blocks login.
	if code := e.do("PATCH", "/api/trainees/"+itoa(ravi.Trainee.ID), `{"disabled":true}`, nil); code != 200 {
		t.Fatalf("disable = %d", code)
	}
	if code := other.do("GET", "/api/t/today", "", nil); code != 401 {
		t.Fatalf("session after disable = %d, want 401", code)
	}
	if code := other.do("POST", "/api/t/login", `{"username":"ravi","password":"a brand new password"}`, nil); code != 401 {
		t.Fatalf("login when disabled = %d, want 401", code)
	}
	var list struct{ Trainees []Trainee }
	e.do("GET", "/api/trainees", "", &list)
	if len(list.Trainees) != 2 || !list.Trainees[1].Disabled || list.Trainees[1].Username == nil || *list.Trainees[1].Username != "ravi" {
		t.Fatalf("list = %+v", list.Trainees)
	}
	// Logout clears the session.
	if code := other.do("POST", "/api/t/logout", "", nil); code != 204 {
		t.Fatalf("logout = %d", code)
	}
}

func TestTraineeDoneAndTeam(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on")
	// App "today" is 2026-12-03 in New York (see setup).
	for _, d := range []string{"2025-11-01", "2026-10-01", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04"} {
		e.do("PUT", "/api/workouts/"+d, `{"title":"WOD `+d+`","body":"b"}`, nil)
	}
	ravi, _ := e.accept(e.invite("Ravi"), "ravi", "long enough pw")
	priya, _ := e.accept(e.invite("Priya"), "priya", "long enough pw")
	e.invite("Sam") // invited, never set up: not on the team list

	var v todayView
	if code := ravi.do("GET", "/api/t/today", "", &v); code != 200 {
		t.Fatalf("today = %d", code)
	}
	if v.Date != "2026-12-03" || v.Workout == nil || v.Workout.Title != "WOD 2026-12-03" {
		t.Fatalf("today = %+v", v)
	}
	if len(v.Team) != 2 || v.Team[0].Name != "Priya" || v.Team[1].Name != "Ravi" || !v.Team[1].Me {
		t.Fatalf("team = %+v", v.Team)
	}
	// Past workouts of the last year, newest first, with the workout itself; only
	// the last two weeks can still be marked. Today and later are not in it.
	if len(v.History) != 3 || v.History[0].Date != "2026-12-02" || v.History[2].Date != "2026-10-01" {
		t.Fatalf("history = %+v", v.History)
	}
	if v.History[0].Body != "b" || !v.History[0].Editable || v.History[2].Editable {
		t.Fatalf("history details = %+v", v.History)
	}

	if code := ravi.do("PUT", "/api/t/done/2026-12-03", `{"done":true,"note":" knee hurt, 3 sets "}`, nil); code != 200 {
		t.Fatalf("done = %d", code)
	}
	if code := ravi.do("PUT", "/api/t/done/2026-12-02", `{"done":true,"note":""}`, nil); code != 200 {
		t.Fatalf("late done = %d", code)
	}
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/api/t/done/2026-12-04", `{"done":true}`, 400}, // tomorrow
		{"/api/t/done/2026-11-01", `{"done":true}`, 400}, // too old
		{"/api/t/done/2026-11-30", `{"done":true}`, 404}, // no workout that day
		{"/api/t/done/2026-12-03", `{"done":true,"note":"` + strings.Repeat("a", 501) + `"}`, 400},
		{"/api/t/done/2026-12-03", `{"done":true,"traineeId":2}`, 400}, // cannot mark for someone else
	} {
		if code := ravi.do("PUT", c.path, c.body, nil); code != c.want {
			t.Errorf("PUT %s %s = %d, want %d", c.path, c.body[:min(len(c.body), 30)], code, c.want)
		}
	}

	// Everyone sees who finished and the note.
	var pv todayView
	priya.do("GET", "/api/t/today", "", &pv)
	if !pv.Team[1].Done || pv.Team[1].Note != "knee hurt, 3 sets" || pv.Team[0].Done || pv.Mine.Done {
		t.Fatalf("priya's view = %+v", pv)
	}
	// Ravi's own history shows his late mark.
	ravi.do("GET", "/api/t/today", "", &v)
	if !v.Mine.Done || !v.History[0].Done {
		t.Fatalf("ravi's view = %+v", v)
	}

	// The coach sees all marks.
	var done struct{ Done []DoneMark }
	if code := e.do("GET", "/api/done?from=2026-12-01&to=2026-12-03", "", &done); code != 200 || len(done.Done) != 2 {
		t.Fatalf("coach done = %+v", done)
	}
}

// While the flag is "pilot", people outside the pilot are hidden from the team list.
func TestPilotHidesOthers(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on")
	e.do("PUT", "/api/workouts/2026-12-03", `{"title":"WOD","body":"b"}`, nil)
	me := e.invite("Upen")
	ravi := e.invite("Ravi")
	mb, _ := e.accept(me, "upen", "long enough pw")
	rb, _ := e.accept(ravi, "ravi", "long enough pw")
	rb.do("PUT", "/api/t/done/2026-12-03", `{"done":true,"note":"done"}`, nil)
	e.setPilot(me.Trainee.ID, true)
	e.setFlag("pilot")

	var v todayView
	if code := mb.do("GET", "/api/t/today", "", &v); code != 200 {
		t.Fatalf("pilot today = %d", code)
	}
	if len(v.Team) != 1 || v.Team[0].Name != "Upen" {
		t.Fatalf("pilot team = %+v, want only Upen", v.Team)
	}
	if code := rb.do("GET", "/api/t/today", "", nil); code != 403 {
		t.Fatalf("non-pilot during pilot = %d, want 403", code)
	}
}

// Trainees on the coach's network can't use up the coach's login attempts.
func TestTraineeLoginsDontLockOutCoach(t *testing.T) {
	e := setup(t)
	for range 5 {
		e.do("POST", "/api/t/login", `{"username":"ravi","password":"wrong password"}`, nil)
	}
	if code := e.do("POST", "/api/t/login", `{"username":"ravi","password":"wrong password"}`, nil); code != 429 {
		t.Fatalf("6th trainee attempt = %d, want 429", code)
	}
	e.login()
}

func TestTraineeExportAndDelete(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on")
	today := "2026-12-03"
	e.do("PUT", "/api/workouts/"+today, `{"title":"Legs","body":"squat"}`, nil)
	ravi, sam := e.invite("Ravi"), e.invite("Sam")
	rb, _ := e.accept(ravi, "ravi", "a long password")
	sb, _ := e.accept(sam, "sam", "a long password")
	for _, b := range []*testEnv{rb, sb} {
		if code := b.do("PUT", "/api/t/done/"+today, `{"done":true,"note":"good"}`, nil); code != 200 {
			t.Fatalf("done = %d", code)
		}
	}
	path := "/api/trainees/" + itoa(ravi.Trainee.ID)
	if code := e.do("PUT", path+"/measurements/"+today, `{"weightKg":70.5}`, nil); code != 200 {
		t.Fatalf("measurement = %d", code)
	}

	// Coach only: not a trainee, not a stranger.
	for _, b := range []*testEnv{rb, e.newBrowser()} {
		if c1, c2 := b.do("GET", path+"/export", "", nil), b.do("DELETE", path, "", nil); c1 != 401 || c2 != 401 {
			t.Fatalf("export, delete without coach login = %d, %d, want 401", c1, c2)
		}
	}

	raw := rawGet(t, e, path+"/export")
	for _, want := range []string{`"name":"Ravi"`, `"note":"good"`, `"weightKg":70.5`} {
		if !strings.Contains(raw, want) {
			t.Errorf("export lacks %s: %s", want, raw)
		}
	}
	if strings.Contains(raw, "Sam") || strings.Contains(raw, "$2a$") {
		t.Errorf("export holds someone else's data or a password hash: %s", raw)
	}

	if code := e.do("DELETE", path, "", nil); code != 409 {
		t.Fatalf("delete an enabled trainee = %d, want 409", code)
	}
	e.do("PATCH", path, `{"disabled":true}`, nil)
	if code := e.do("DELETE", path, "", nil); code != 204 {
		t.Fatalf("delete = %d, want 204", code)
	}
	if code := e.do("DELETE", path, "", nil); code != 404 {
		t.Fatalf("delete again = %d, want 404", code)
	}
	if code := e.do("GET", path+"/export", "", nil); code != 404 {
		t.Fatalf("export after delete = %d, want 404", code)
	}
	for _, table := range []string{"trainee_sessions", "trainee_invites", "workout_done", "measurements"} {
		var n int
		if err := e.app.store.db.QueryRow(context.Background(), `SELECT count(*) FROM `+table+` WHERE trainee_id = $1`, ravi.Trainee.ID).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows left (%v)", table, n, err)
		}
	}
	if code := sb.do("GET", "/api/t/today", "", nil); code != 200 {
		t.Fatalf("the other trainee after the delete = %d, want 200", code)
	}
}

// A trainee's Claude chat link: set by them or the coach, seen by nobody else,
// and never anything but a claude.ai chat (the page makes it a link to tap).
func TestTraineeClaudeChat(t *testing.T) {
	e := setup(t)
	e.login()
	e.setFlag("on")
	ravi, sam := e.invite("Ravi"), e.invite("Sam")
	rb, _ := e.accept(ravi, "ravi", "a long password")
	sb, _ := e.accept(sam, "sam", "a long password")
	const chat = "https://claude.ai/chat/01234567-89ab-cdef-0123-456789abcdef"
	path := "/api/trainees/" + itoa(ravi.Trainee.ID)
	see := func(b *testEnv) string {
		t.Helper()
		var v struct{ ClaudeChat *string }
		if code := b.do("GET", "/api/t/today", "", &v); code != 200 || v.ClaudeChat == nil {
			t.Fatalf("today = %d, claudeChat %v", code, v.ClaudeChat)
		}
		return *v.ClaudeChat
	}
	if got := see(rb); got != "" {
		t.Fatalf("link before any = %q", got)
	}
	for _, bad := range []string{"javascript:alert(1)", "http://claude.ai/chat/01234567-89ab-cdef-0123-456789abcdef",
		"https://claude.ai.evil.test/chat/01234567-89ab-cdef-0123-456789abcdef", "https://claude.ai/chat/short", chat + `\" onclick=\"x`, chat + `\nx`} {
		if c1, c2 := rb.do("PUT", "/api/t/claude-chat", `{"claudeChat":"`+bad+`"}`, nil), e.do("PATCH", path, `{"claudeChat":"`+bad+`"}`, nil); c1 != 400 || c2 != 400 {
			t.Errorf("%q = %d, %d, want 400", bad, c1, c2)
		}
	}
	if code := rb.do("PUT", "/api/t/claude-chat", `{"claudeChat":" `+chat+`/?ref=x#y "}`, nil); code != 200 || see(rb) != chat {
		t.Fatalf("own link = %d, %q", code, see(rb))
	}
	if see(sb) != "" || strings.Contains(rawGet(t, sb, "/api/t/today"), chat) {
		t.Fatal("another trainee sees the link")
	}
	// Other changes by the coach leave it alone; the export has it.
	var tr Trainee
	if e.do("PATCH", path, `{"pilot":true}`, &tr); tr.Chat != chat || !strings.Contains(rawGet(t, e, path+"/export"), chat) {
		t.Fatalf("after another change: %+v", tr)
	}
	if code := e.do("PATCH", path, `{"claudeChat":""}`, nil); code != 200 || see(rb) != "" {
		t.Fatalf("coach removes it = %d, %q", code, see(rb))
	}
	if code := e.do("PATCH", path, `{"claudeChat":"`+chat+`"}`, nil); code != 200 || see(rb) != chat {
		t.Fatalf("coach sets it = %d, %q", code, see(rb))
	}
	for _, b := range []*testEnv{sb, e.newBrowser()} {
		if code := b.do("PATCH", path, `{"claudeChat":""}`, nil); code != 401 {
			t.Errorf("PATCH without coach login = %d, want 401", code)
		}
	}
	if code := e.newBrowser().do("PUT", "/api/t/claude-chat", `{"claudeChat":""}`, nil); code != 401 {
		t.Errorf("PUT logged out = %d, want 401", code)
	}
}
