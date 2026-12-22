package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie = "pt_session"
	sessionTTL    = 30 * 24 * time.Hour
)

// newToken returns 32 random bytes, URL-safe. Used for sessions and trainee links.
func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS random source failing is not recoverable
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// limiter allows `max` attempts per key in a sliding window. Used against password guessing.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
	swept  time.Time // when idle keys were last dropped
	now    func() time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}, now: time.Now}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// Once per window, forget keys with no attempt inside it. Otherwise every
	// address that ever tried to log in would stay in memory.
	if now.Sub(l.swept) >= l.window {
		for k, h := range l.hits {
			if len(h) == 0 || now.Sub(h[len(h)-1]) >= l.window {
				delete(l.hits, k)
			}
		}
		l.swept = now
	}
	recent := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			recent = append(recent, t)
		}
	}
	if len(recent) >= l.max {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

// clientIP is the address the login limiter counts attempts against.
//
// Without a proxy it is the TCP peer. Behind our proxy (TRUST_PROXY=true) the
// peer is the proxy itself, so we read X-Forwarded-For, but only its LAST entry:
// that is the one our proxy appended from the connection it accepted. Every
// earlier entry was sent by the client and can be anything, so trusting the
// first one would let an attacker pick a fresh "IP" per guess and dodge the limit.
func (a *App) clientIP(r *http.Request) string {
	if a.trustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			hops := strings.Split(xff[len(xff)-1], ",")
			if last := strings.TrimSpace(hops[len(hops)-1]); last != "" {
				return last
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// passwordID names the current coach password without revealing it. Every
// change of COACH_PASSWORD_HASH changes it, which ends all coach sessions.
func (a *App) passwordID() []byte { return hashToken(string(a.coachHash)) }

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if !a.limiter.allow(a.clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if bcrypt.CompareHashAndPassword(a.coachHash, []byte(in.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "wrong password")
		return
	}
	tok := newToken()
	exp := a.now().Add(sessionTTL)
	if err := a.store.CreateSession(r.Context(), hashToken(tok), a.passwordID(), exp); err != nil {
		a.serverError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", Expires: exp, MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"coach": true})
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.store.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

// loggedIn reports whether the request carries a valid coach session.
func (a *App) loggedIn(r *http.Request) (bool, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false, nil
	}
	return a.store.SessionValid(r.Context(), hashToken(c.Value), a.passwordID())
}

// coach wraps a handler that only the logged-in coach may call.
func (a *App) coach(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := a.loggedIn(r)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "log in first")
			return
		}
		next(w, r)
	}
}
