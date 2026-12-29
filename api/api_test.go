package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"golang.org/x/crypto/bcrypt"
)

// ---- unit tests (no database) ----

func TestValidDate(t *testing.T) {
	for s, want := range map[string]bool{"2026-12-03": true, "2026-02-30": false, "2026-1-3": false, "": false, "x": false} {
		if _, ok := validDate(s); ok != want {
			t.Errorf("validDate(%q) = %v, want %v", s, ok, want)
		}
	}
}

// Behind the proxy, only the hop the proxy appended counts: whatever the client
// put in X-Forwarded-For itself must not change which "IP" gets limited.
func TestClientIP(t *testing.T) {
	cases := []struct {
		name  string
		trust bool
		xff   []string
		want  string
	}{
		{"no proxy ignores the header", false, []string{"6.6.6.6"}, "10.0.0.9"},
		{"proxy, no header", true, nil, "10.0.0.9"},
		{"proxy appended the only hop", true, []string{"203.0.113.7"}, "203.0.113.7"},
		{"spoofed first hop is ignored", true, []string{"6.6.6.6, 203.0.113.7"}, "203.0.113.7"},
		{"spoofed hops with spaces", true, []string{"1.1.1.1,2.2.2.2 ,  203.0.113.7"}, "203.0.113.7"},
		{"several headers: last one wins", true, []string{"6.6.6.6", "203.0.113.7"}, "203.0.113.7"},
		{"empty last hop falls back to peer", true, []string{"6.6.6.6, "}, "10.0.0.9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/login", nil)
			r.RemoteAddr = "10.0.0.9:51234"
			for _, v := range c.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			a := &App{trustProxy: c.trust}
			if got := a.clientIP(r); got != c.want {
				t.Errorf("clientIP = %q, want %q", got, c.want)
			}
		})
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(2, time.Minute)
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	if !l.allow("a") || !l.allow("a") {
		t.Fatal("first two attempts should pass")
	}
	if l.allow("a") {
		t.Fatal("third attempt inside the window should be blocked")
	}
	if !l.allow("b") {
		t.Fatal("other keys are independent")
	}
	now = now.Add(61 * time.Second)
	if !l.allow("a") {
		t.Fatal("attempts should be allowed again after the window")
	}
}

func TestLimiterForgetsIdleKeys(t *testing.T) {
	l := newLimiter(2, time.Minute)
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	for i := range 500 {
		l.allow(strconv.Itoa(i))
	}
	now = now.Add(59 * time.Second)
	l.allow("recent")
	now = now.Add(2 * time.Second)
	l.allow("new")
	if len(l.hits) != 2 {
		t.Fatalf("%d keys kept after the window, want 2 (recent, new)", len(l.hits))
	}
}

// ---- integration tests (need TEST_DATABASE_URL) ----

const testPassword = "correct horse battery"

type testEnv struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	app    *App
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := &Store{db: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE workouts, share_links, sessions, diet_days, diet_settings, plan_changes, trainees, trainee_invites, trainee_sessions, workout_done, feature_flags, measurements, push_keys, push_subs, push_sent RESTART IDENTITY`); err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	tz, _ := time.LoadLocation("America/New_York")
	dir := t.TempDir()
	os.WriteFile(dir+"/w.html", []byte("trainee page"), 0o644) //nolint:errcheck
	planJSON, err := os.ReadFile("../site/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dir+"/plan.json", planJSON, 0o644) //nolint:errcheck
	plan, err := loadPlan(dir)
	if err != nil {
		t.Fatal(err)
	}
	tokenHash := sha256.Sum256([]byte(testMCPToken))
	app := &App{
		store: store, coachHash: hash, tz: tz, staticDir: dir,
		limiter: newLimiter(5, time.Minute), teamLimiter: newLimiter(5, time.Minute),
		plan: plan, mcpTokenHash: tokenHash[:], mcpLimiter: newLimiter(120, time.Minute),
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		// 03:30 UTC on Dec 4 is still Dec 3 in New York.
		now: func() time.Time { return time.Date(2026, 12, 4, 3, 30, 0, 0, time.UTC) },
	}
	srv := httptest.NewServer(app.routes())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &testEnv{t: t, srv: srv, client: &http.Client{Jar: jar}, app: app}
}

// do sends a request and decodes a JSON response into out (if non-nil).
func (e *testEnv) do(method, path, body string, out any) int {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			e.t.Fatalf("%s %s: decoding: %v", method, path, err)
		}
	}
	return res.StatusCode
}

func (e *testEnv) login() {
	e.t.Helper()
	if code := e.do("POST", "/api/login", `{"password":"`+testPassword+`"}`, nil); code != 200 {
		e.t.Fatalf("login: %d", code)
	}
}

func TestCoachEndpointsNeedLogin(t *testing.T) {
	e := setup(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/me", ""},
		{"GET", "/api/workouts", ""},
		{"PUT", "/api/workouts/2026-12-03", `{"title":"x","body":""}`},
		{"DELETE", "/api/workouts/2026-12-03", ""},
		{"GET", "/api/share", ""},
		{"POST", "/api/share/rotate", ""},
		{"POST", "/api/sync", `{"cursor":0,"days":[]}`},
	} {
		if code := e.do(c.method, c.path, c.body, nil); code != 401 {
			t.Errorf("%s %s without login = %d, want 401", c.method, c.path, code)
		}
	}
}

func TestLoginLogout(t *testing.T) {
	e := setup(t)
	if code := e.do("POST", "/api/login", `{"password":"wrong password"}`, nil); code != 401 {
		t.Fatalf("wrong password = %d, want 401", code)
	}
	e.login()
	if code := e.do("GET", "/api/me", "", nil); code != 200 {
		t.Fatalf("me after login = %d", code)
	}
	if code := e.do("POST", "/api/logout", "", nil); code != 204 {
		t.Fatalf("logout = %d", code)
	}
	if code := e.do("GET", "/api/me", "", nil); code != 401 {
		t.Fatalf("me after logout = %d, want 401", code)
	}
}

// Changing the coach password ends every session opened with the old one, and
// the release that introduced this logs nobody out.
func TestPasswordChangeEndsSessions(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.login()
	if _, err := e.app.store.db.Exec(ctx, `UPDATE sessions SET password_id = NULL`); err != nil { // as before migration 006
		t.Fatal(err)
	}
	if err := e.app.store.AdoptSessions(ctx, e.app.passwordID()); err != nil {
		t.Fatal(err)
	}
	if code := e.do("GET", "/api/me", "", nil); code != 200 {
		t.Fatalf("session from before the update = %d, want 200", code)
	}
	e.app.coachHash, _ = bcrypt.GenerateFromPassword([]byte("another long password"), bcrypt.MinCost)
	if code := e.do("GET", "/api/me", "", nil); code != 401 {
		t.Fatalf("after a password change = %d, want 401", code)
	}
	if err := e.app.store.AdoptSessions(ctx, e.app.passwordID()); err != nil { // the restart
		t.Fatal(err)
	}
	var left int
	if err := e.app.store.db.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d old sessions left (%v), want 0", left, err)
	}
}

func TestLoginRateLimited(t *testing.T) {
	e := setup(t)
	for i := 0; i < 5; i++ {
		e.do("POST", "/api/login", `{"password":"guess"}`, nil)
	}
	if code := e.do("POST", "/api/login", `{"password":"`+testPassword+`"}`, nil); code != 429 {
		t.Fatalf("6th attempt = %d, want 429 even with the right password", code)
	}
}

func TestWorkoutCRUDAndValidation(t *testing.T) {
	e := setup(t)
	e.login()
	var saved Workout
	if code := e.do("PUT", "/api/workouts/2026-12-05", `{"title":" Engine day ","body":"5 rounds"}`, &saved); code != 200 {
		t.Fatalf("put = %d", code)
	}
	if saved.Title != "Engine day" || saved.Date != "2026-12-05" {
		t.Fatalf("saved = %+v", saved)
	}
	// Upsert: a second PUT replaces it.
	e.do("PUT", "/api/workouts/2026-12-05", `{"title":"Strength","body":"5x5"}`, nil)
	var list struct{ Workouts []Workout }
	e.do("GET", "/api/workouts?from=2026-12-01&to=2026-12-10", "", &list)
	if len(list.Workouts) != 1 || list.Workouts[0].Title != "Strength" {
		t.Fatalf("list = %+v", list.Workouts)
	}

	bad := []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "/api/workouts/2026-12-05", `{"title":"  ","body":""}`, 400},
		{"PUT", "/api/workouts/2026-13-01", `{"title":"x","body":""}`, 400},
		{"PUT", "/api/workouts/2026-12-05", `{"title":"x","extra":1}`, 400},
		{"PUT", "/api/workouts/2026-12-05", `{"title":"` + strings.Repeat("a", 121) + `"}`, 400},
		{"GET", "/api/workouts?from=2026-12-10&to=2026-12-01", "", 400},
		{"GET", "/api/workouts?from=2026-01-01&to=2026-12-31", "", 400},
	}
	for _, c := range bad {
		if code := e.do(c.method, c.path, c.body, nil); code != c.want {
			t.Errorf("%s %s %q = %d, want %d", c.method, c.path, c.body, code, c.want)
		}
	}

	// Writes must be JSON (blocks cross-site form posts).
	req, _ := http.NewRequest("PUT", e.srv.URL+"/api/workouts/2026-12-05", strings.NewReader("title=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, _ := e.client.Do(req)
	if res.StatusCode != 415 {
		t.Errorf("form post = %d, want 415", res.StatusCode)
	}
	res.Body.Close()

	if code := e.do("DELETE", "/api/workouts/2026-12-05", "", nil); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if code := e.do("DELETE", "/api/workouts/2026-12-05", "", nil); code != 404 {
		t.Fatalf("second delete = %d, want 404", code)
	}
}

func TestTraineeLinkShowsOnlyTodayAndTomorrow(t *testing.T) {
	e := setup(t)
	e.login()
	// App "today" is 2026-12-03 in New York (see setup).
	for _, d := range []string{"2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"} {
		e.do("PUT", "/api/workouts/"+d, `{"title":"WOD `+d+`","body":"b"}`, nil)
	}
	var share struct{ Path string }
	e.do("GET", "/api/share", "", &share)
	token := strings.TrimPrefix(share.Path, "/w/")
	if len(token) < 40 {
		t.Fatalf("token looks too short: %q", token)
	}

	// The trainee has no cookie.
	anon := &testEnv{t: t, srv: e.srv, client: &http.Client{}}
	var got map[string]dayView
	if code := anon.do("GET", "/api/w/"+token, "", &got); code != 200 {
		t.Fatalf("trainee view = %d", code)
	}
	if len(got) != 2 || got["today"].Date != "2026-12-03" || got["tomorrow"].Date != "2026-12-04" {
		t.Fatalf("trainee view = %+v", got)
	}
	if got["today"].Workout == nil || got["today"].Workout.Title != "WOD 2026-12-03" {
		t.Fatalf("today = %+v", got["today"].Workout)
	}
	if code := anon.do("GET", "/api/w/not-a-real-token", "", nil); code != 404 {
		t.Fatalf("bad token = %d, want 404", code)
	}
	// The route label hides the token.
	if n := testutil.ToFloat64(httpRequests.WithLabelValues("/api/w/{token}", "GET", "200")); n < 1 {
		t.Fatalf("metric with route label not recorded")
	}
	if code := anon.do("GET", "/api/w/"+token, "", nil); code != 200 {
		t.Fatal("link should still work before rotation")
	}

	var rotated struct{ Path string }
	e.do("POST", "/api/share/rotate", "", &rotated)
	if rotated.Path == share.Path {
		t.Fatal("rotation must create a new link")
	}
	if code := anon.do("GET", "/api/w/"+token, "", nil); code != 404 {
		t.Fatalf("old link after rotation = %d, want 404", code)
	}
	if code := anon.do("GET", "/api/w/"+strings.TrimPrefix(rotated.Path, "/w/"), "", nil); code != 200 {
		t.Fatalf("new link = %d", code)
	}
	// Asking again returns the same active link.
	var again struct{ Path string }
	e.do("GET", "/api/share", "", &again)
	if again.Path != rotated.Path {
		t.Fatalf("share = %q, want %q", again.Path, rotated.Path)
	}
}

func TestHealthAndHeaders(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/healthz", "/readyz"} {
		res, err := http.Get(e.srv.URL + p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %v", p, err, res)
		}
		res.Body.Close()
	}
	// "/" serves the app (after login), never a directory listing.
	os.WriteFile(e.app.staticDir+"/index.html", []byte("the app"), 0o644) //nolint:errcheck
	os.Mkdir(e.app.staticDir+"/sub", 0o755)                               //nolint:errcheck
	e.login()
	for path, want := range map[string]int{"/": 200, "/sub/": 404} {
		r, _ := e.client.Get(e.srv.URL + path)
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != want || (path == "/" && string(b) != "the app") {
			t.Errorf("GET %s = %d %q, want %d", path, r.StatusCode, b, want)
		}
	}
	res, _ := http.Get(e.srv.URL + "/w/sometoken")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "trainee page" {
		t.Fatalf("trainee page = %q", body)
	}
	if got := res.Header.Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS over plain HTTP = %q, want none", got)
	}
	for h, want := range map[string]string{"Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff"} {
		if got := res.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
	// No inline scripts allowed: an injected <script> or onclick= cannot run.
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self';") {
		t.Errorf("CSP script-src must be 'self' only, got %q", csp)
	}
}

// The tracker (with the diet plan in it) needs the coach session; the login
// and trainee pages and the files they need stay public.
func TestStaticFilesNeedLogin(t *testing.T) {
	e := setup(t)
	for _, f := range []string{"index.html", "app.js", "login.html", "login.js", "w.js", "sw.js", "manifest.webmanifest", "icon-192.png"} {
		os.WriteFile(e.app.staticDir+"/"+f, []byte(f), 0o644) //nolint:errcheck
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(c *http.Client, path string) (int, string, string) {
		r, err := c.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, r.Header.Get("Location"), string(b)
	}
	for _, p := range []string{"/", "/index.html", "/app.js", "/login.html"} {
		if code, loc, _ := get(noRedirect, p); code != http.StatusSeeOther || loc != "/login" {
			t.Errorf("logged out GET %s = %d -> %q, want 303 -> /login", p, code, loc)
		}
	}
	for p, want := range map[string]string{"/login": "login.html", "/login.js": "login.js", "/w.js": "w.js", "/sw.js": "sw.js", "/manifest.webmanifest": "manifest.webmanifest", "/icon-192.png": "icon-192.png"} {
		if code, _, body := get(noRedirect, p); code != 200 || body != want {
			t.Errorf("logged out GET %s = %d %q, want 200 %q", p, code, body, want)
		}
	}
	// A made-up or expired session cookie is no better than none.
	u, _ := url.Parse(e.srv.URL)
	e.client.Jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: "forged"}})
	e.client.CheckRedirect = noRedirect.CheckRedirect
	if code, _, _ := get(e.client, "/app.js"); code != http.StatusSeeOther {
		t.Errorf("forged cookie GET /app.js = %d, want 303", code)
	}
	e.client.CheckRedirect = nil
	e.login()
	if code, _, body := get(e.client, "/app.js"); code != 200 || body != "app.js" {
		t.Errorf("logged in GET /app.js = %d %q", code, body)
	}
}
