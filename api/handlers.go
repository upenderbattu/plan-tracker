package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// App holds dependencies for the HTTP handlers.
type App struct {
	store        *Store
	coachHash    []byte
	tz           *time.Location
	secureCookie bool
	trustProxy   bool
	staticDir    string
	limiter      *limiter // coach logins and bad connector tokens, per IP
	teamLimiter  *limiter // trainee logins and invites, per IP: they never use up the coach's attempts
	log          *slog.Logger
	now          func() time.Time
	plan         *Plan              // site/plan.json, for the Claude connector
	mcpTokenHash []byte             // SHA-256 of the connector's bearer token; nil = /mcp off
	mcpLimiter   *limiter           // all /mcp requests, after the token check
	pushClient   webpush.HTTPClient // reminders (push.go)
	starting     atomic.Bool        // true until the startup migrations have run
}

const dateLayout = "2006-01-02"

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) }) //nolint:errcheck
	mux.HandleFunc("GET /readyz", a.readyz)

	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.logout)
	mux.HandleFunc("GET /api/me", a.coach(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"coach": true})
	}))
	mux.HandleFunc("GET /api/workouts", a.coach(a.listWorkouts))
	mux.HandleFunc("PUT /api/workouts/{date}", a.coach(a.putWorkout))
	mux.HandleFunc("DELETE /api/workouts/{date}", a.coach(a.deleteWorkout))
	mux.HandleFunc("GET /api/share", a.coach(a.getShare))
	mux.HandleFunc("POST /api/share/rotate", a.coach(a.rotateShare))
	mux.HandleFunc("POST /api/sync", a.coach(a.sync)) // diet sync, step 5
	// Reminders on the coach's own devices (push.go).
	mux.HandleFunc("GET /api/push", a.coach(a.getPush))
	mux.HandleFunc("POST /api/push/subscribe", a.coach(a.subscribePush))
	mux.HandleFunc("POST /api/push/unsubscribe", a.coach(a.unsubscribePush))
	mux.HandleFunc("POST /api/push/test", a.coach(a.testPush))
	// Trainee accounts (trainees.go): the coach's side.
	mux.HandleFunc("GET /api/flags", a.coach(a.getFlags))
	mux.HandleFunc("PUT /api/flags/{name}", a.coach(a.putFlag))
	mux.HandleFunc("GET /api/trainees", a.coach(a.listTrainees))
	mux.HandleFunc("POST /api/trainees", a.coach(a.createTrainee))
	mux.HandleFunc("PATCH /api/trainees/{id}", a.coach(a.patchTrainee))
	mux.HandleFunc("POST /api/trainees/{id}/invite", a.coach(a.reinvite))
	mux.HandleFunc("DELETE /api/trainees/{id}", a.coach(a.deleteTrainee))
	mux.HandleFunc("GET /api/trainees/{id}/export", a.coach(a.exportTrainee))
	mux.HandleFunc("GET /api/done", a.coach(a.coachDone))
	mux.HandleFunc("GET /api/trainees/{id}/measurements", a.coach(a.coachMeasurements))
	mux.HandleFunc("PUT /api/trainees/{id}/measurements/{date}", a.coach(a.coachPutMeasurement))
	mux.HandleFunc("DELETE /api/trainees/{id}/measurements/{date}", a.coach(a.coachDeleteMeasurement))

	// Claude connector (mcp.go): bearer token, not the coach cookie.
	mcpH := a.mcpHandler()
	mux.Handle("POST /mcp", mcpH)
	mux.Handle("GET /mcp", mcpH)
	mux.Handle("DELETE /mcp", mcpH)
	// No OAuth here: the connector sends a bearer token in a request header.
	// Answer OAuth discovery with a plain 404 (not the login redirect), so a
	// client that probes for a sign-in service learns there is none.
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration", "/register", "/authorize", "/token"} {
		for _, m := range []string{"GET ", "POST "} {
			mux.HandleFunc(m+p, http.NotFound)
			mux.HandleFunc(m+p+"/", http.NotFound)
		}
	}

	// Trainee side: no login, just the private link.
	mux.HandleFunc("GET /api/w/{token}", a.publicWorkouts)
	mux.HandleFunc("GET /w/{token}", a.traineePage)
	mux.HandleFunc("GET /login", a.loginPage)

	// Trainee accounts: own login and cookie, never the coach session.
	mux.HandleFunc("POST /api/t/login", a.traineeLogin)
	mux.HandleFunc("POST /api/t/logout", a.traineeLogout)
	mux.HandleFunc("GET /api/t/invite/{token}", a.inviteInfo)
	mux.HandleFunc("POST /api/t/invite", a.acceptInvite)
	mux.HandleFunc("GET /api/t/today", a.trainee(a.traineeToday))
	mux.HandleFunc("PUT /api/t/done/{date}", a.trainee(a.traineePutDone))
	mux.HandleFunc("PUT /api/t/claude-chat", a.trainee(a.traineePutChat))
	mux.HandleFunc("GET /api/t/measurements", a.trainee(a.withMeasurements(a.traineeMeasurements)))
	mux.HandleFunc("PUT /api/t/measurements/{date}", a.trainee(a.withMeasurements(a.traineePutMeasurement)))
	mux.HandleFunc("DELETE /api/t/measurements/{date}", a.trainee(a.withMeasurements(a.traineeDeleteMeasurement)))
	mux.HandleFunc("GET /t", a.traineeAppPage)
	mux.HandleFunc("GET /t/invite/{token}", a.traineeAppPage)

	mux.Handle("GET /", a.static())
	return a.instrument(a.securityHeaders(mux))
}

func (a *App) readyz(w http.ResponseWriter, r *http.Request) {
	if a.starting.Load() {
		writeError(w, http.StatusServiceUnavailable, "starting: database not migrated yet")
		return
	}
	if err := a.store.Ping(r.Context()); err != nil {
		a.log.Warn("readiness check failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	w.Write([]byte("ok\n")) //nolint:errcheck
}

func (a *App) today() time.Time {
	n := a.now().In(a.tz)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, a.tz)
}

func validDate(s string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, s)
	return t, err == nil && t.Format(dateLayout) == s
}

func (a *App) listWorkouts(w http.ResponseWriter, r *http.Request) {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" {
		from = a.today().Format(dateLayout)
	}
	if to == "" {
		f, _ := validDate(from)
		to = f.AddDate(0, 0, 13).Format(dateLayout)
	}
	f, ok1 := validDate(from)
	t, ok2 := validDate(to)
	if !ok1 || !ok2 || t.Before(f) {
		writeError(w, http.StatusBadRequest, "from and to must be YYYY-MM-DD with from <= to")
		return
	}
	if t.Sub(f) > 92*24*time.Hour {
		writeError(w, http.StatusBadRequest, "range is limited to 92 days")
		return
	}
	list, err := a.store.ListWorkouts(r.Context(), from, to)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workouts": list})
}

func (a *App) putWorkout(w http.ResponseWriter, r *http.Request) {
	day := r.PathValue("date")
	if _, ok := validDate(day); !ok {
		writeError(w, http.StatusBadRequest, "date must be YYYY-MM-DD")
		return
	}
	var in struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	if n := utf8.RuneCountInString(in.Title); n < 1 || n > 120 {
		writeError(w, http.StatusBadRequest, "title must be 1-120 characters")
		return
	}
	if utf8.RuneCountInString(in.Body) > 5000 {
		writeError(w, http.StatusBadRequest, "workout text is limited to 5000 characters")
		return
	}
	saved, err := a.store.PutWorkout(r.Context(), day, in.Title, in.Body)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *App) deleteWorkout(w http.ResponseWriter, r *http.Request) {
	day := r.PathValue("date")
	if _, ok := validDate(day); !ok {
		writeError(w, http.StatusBadRequest, "date must be YYYY-MM-DD")
		return
	}
	found, err := a.store.DeleteWorkout(r.Context(), day)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no workout that day")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) getShare(w http.ResponseWriter, r *http.Request) {
	tok, err := a.store.ShareToken(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": "/w/" + tok})
}

func (a *App) rotateShare(w http.ResponseWriter, r *http.Request) {
	tok, err := a.store.RotateShare(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": "/w/" + tok})
}

type dayView struct {
	Date    string   `json:"date"`
	Workout *Workout `json:"workout"`
}

// publicWorkouts is everything a trainee can ever see: today's and tomorrow's workout.
func (a *App) publicWorkouts(w http.ResponseWriter, r *http.Request) {
	ok, err := a.store.ShareValid(r.Context(), r.PathValue("token"))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "this link is no longer active, ask your coach for the new one")
		return
	}
	out := map[string]dayView{}
	for key, offset := range map[string]int{"today": 0, "tomorrow": 1} {
		d := a.today().AddDate(0, 0, offset).Format(dateLayout)
		wo, err := a.store.GetWorkout(r.Context(), d)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		out[key] = dayView{Date: d, Workout: wo}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (a *App) traineePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(a.staticDir, "w.html"))
}

func (a *App) loginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(a.staticDir, "login.html"))
}

// publicFiles can be fetched without logging in: what the login and trainee
// pages need, plus files that say nothing about you. Everything else (the
// tracker itself, with your diet plan in it) needs the coach session.
var publicFiles = map[string]bool{
	"/login.js": true, "/w.js": true, "/t.js": true, "/chart.js": true, "/sw.js": true,
	"/manifest.webmanifest": true, "/icon-192.png": true, "/icon-512.png": true,
}

func (a *App) static() http.Handler {
	fs := http.FileServer(http.Dir(a.staticDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Small app, frequent deploys: always revalidate so phones get new code.
		w.Header().Set("Cache-Control", "no-cache")
		if !publicFiles[r.URL.Path] {
			ok, err := a.loggedIn(r)
			if err != nil {
				a.serverError(w, r, err)
				return
			}
			if !ok {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
		}
		switch {
		case r.URL.Path == "/":
			http.ServeFile(w, r, filepath.Join(a.staticDir, "index.html"))
		case strings.HasSuffix(r.URL.Path, "/"):
			// Never fall back to a directory listing.
			http.NotFound(w, r)
		default:
			fs.ServeHTTP(w, r)
		}
	})
}

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		// Browsers then use HTTPS only, even for a typed http:// address. Not
		// sent when running locally over plain HTTP.
		if a.secureCookie {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// no-referrer keeps the trainee token out of Referer headers.
		h.Set("Referrer-Policy", "no-referrer")
		// Scripts only from our own files, never inline: an injected <script> or
		// onclick= cannot run. Inline styles stay allowed (the UI sets some).
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// decodeJSON reads a small JSON body. Requiring application/json also blocks
// cross-site form posts, since browsers cannot send that type without CORS.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "send JSON with Content-Type: application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON")
		}
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (a *App) serverError(w http.ResponseWriter, r *http.Request, err error) {
	a.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "something went wrong")
}
