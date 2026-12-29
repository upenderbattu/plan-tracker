package main

// Reminders: up to three a day, as web push notifications to the coach's own
// devices. Every replica looks once every 30 seconds; push_sent makes sure each
// device gets a reminder once. A reminder is only sent if what it asks for is
// still missing from the synced log, so a day that is logged stays silent.
//
// Which reminders exist, and when, is in site/plan.json ("reminders"); the
// user's own times and switches are in the synced settings as
//   remind: {<id>: {"at": "13:00", "off": true}}
// The notification text is encrypted for the device (RFC 8291): Apple, Google
// or Mozilla deliver it without being able to read it.

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/jackc/pgx/v5"
)

const (
	pushEvery  = 30 * time.Second
	pushWindow = 30 * time.Minute // how late a reminder may still go out (restarts, retries)
	pushTTL    = 3600             // seconds a push service keeps it for a phone that is off
	wakeDelay  = 5 * time.Minute  // the weigh-in comes shortly after the alarm, not with it
	waterSlack = 500              // ml short of the target that is not worth a reminder
)

// pushHosts are the services browsers use. The server posts to the address a
// browser hands it, so it only accepts addresses of these.
func pushHost(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	h := u.Hostname()
	return h == "fcm.googleapis.com" || strings.HasSuffix(h, ".push.apple.com") ||
		strings.HasSuffix(h, ".push.services.mozilla.com") || strings.HasSuffix(h, ".notify.windows.com")
}

type pushSub struct {
	ID        int64
	Endpoint  string
	P256dh    string
	Auth      string
	CreatedAt time.Time
}

type pushMessage struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"` // a newer one with the same tag replaces the older
}

type reminder struct {
	slot, at string // at: HH:MM, as used
	msg      pushMessage
	due      time.Time
}

// remindSettings is the user's part, from the synced settings.
type remindSettings map[string]struct {
	At  string `json:"at"`
	Off bool   `json:"off"`
}

func clockOn(day time.Time, hhmm string) (time.Time, bool) {
	c, err := time.Parse("15:04", hhmm)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), c.Hour(), c.Minute(), 0, 0, day.Location()), true
}

// remindersDue returns what to send at now for this log and these settings.
func (p *Plan) remindersDue(now time.Time, d appDay, set remindSettings, waterL float64) []reminder {
	var out []reminder
	date := now.Format(dateLayout)
	for _, r := range p.Reminders {
		s := set[r.ID]
		if s.Off {
			continue
		}
		at, delay := r.At, time.Duration(0)
		if at == "wake" {
			at, delay = p.Week[int(now.Weekday())].Wake, wakeDelay
			if per := p.periodOn(date); per != nil && per.Wake != "" {
				at = per.Wake
			}
		} else if _, ok := clockOn(now, s.At); ok {
			at = s.At
		}
		due, ok := clockOn(now, at)
		if !ok {
			continue
		}
		due = due.Add(delay)
		if now.Before(due) || !now.Before(due.Add(pushWindow)) {
			continue
		}
		var title, body string
		switch r.ID {
		case "weigh":
			title, body = weighReminder(d)
		case "noon":
			title, body = noonReminder(d)
		case "evening":
			title, body = p.eveningReminder(d, due, waterL)
		}
		if title != "" {
			out = append(out, reminder{slot: r.ID, at: at, due: due, msg: pushMessage{Title: title, Body: body, Tag: r.ID}})
		}
	}
	return out
}

func weighReminder(d appDay) (string, string) {
	if str(d.Weight) != "" {
		return "", ""
	}
	return "Morning weigh-in", "After the toilet, before water. Then tap here to log it."
}

// noonReminder speaks up when no real meal is logged. The shake and the
// psyllium don't count: they get ticked on days when the meals are forgotten.
func noonReminder(d appDay) (string, string) {
	for _, e := range d.Entries {
		if e.Meal != "Pre-workout" && e.Meal != "Psyllium" {
			return "", ""
		}
	}
	if handled(d, "bf") || handled(d, "lunch") {
		return "", ""
	}
	return "No meals logged yet", "Add breakfast and lunch while you still remember them."
}

// handled: the user marked this plan step as missed or partly done, so there is
// nothing left to remind them of.
func handled(d appDay, step string) bool {
	s := d.Marks[step].S
	return s == "missed" || s == "partly"
}

func (p *Plan) eveningReminder(d appDay, due time.Time, waterL float64) (string, string) {
	var left []string
	dinner := handled(d, "dinner")
	for _, e := range d.Entries {
		dinner = dinner || e.Meal == "Dinner"
	}
	if !dinner {
		left = append(left, "dinner")
	}
	n := 0
	for _, s := range p.Supplements {
		if d.Supps[s.ID] || handled(d, s.Step) {
			continue
		}
		if at, ok := clockOn(due, s.At); ok && at.After(due) {
			continue // not due yet, e.g. the 21:00 ones at 20:30
		}
		n++
	}
	switch {
	case n == 1:
		left = append(left, "1 supplement")
	case n > 1:
		left = append(left, fmt.Sprintf("%d supplements", n))
	}
	if short := waterL*1000 - d.Water; short >= waterSlack {
		left = append(left, fmt.Sprintf("water (%.1f of %.1f L)", d.Water/1000, waterL))
	}
	if len(left) == 0 {
		return "", ""
	}
	list := left[0]
	if n := len(left); n > 1 {
		list = strings.Join(left[:n-1], ", ") + " and " + left[n-1]
	}
	return "Still open today", strings.ToUpper(list[:1]) + list[1:] + "."
}

// ---- sending ----

// runReminders is the loop; it ends with ctx.
func (a *App) runReminders(ctx context.Context) {
	t := time.NewTicker(pushEvery)
	defer t.Stop()
	for {
		if err := a.remind(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("reminders failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) remind(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	subs, err := a.store.PushSubs(ctx, a.passwordID())
	if err != nil || len(subs) == 0 {
		return err
	}
	now := a.now().In(a.tz)
	day := now.Format(dateLayout)
	raw, _, rawSet, err := a.store.DayLog(ctx, day)
	if err != nil {
		return err
	}
	var d appDay
	if raw != nil {
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("day %s: %w", day, err)
		}
	}
	water := a.plan.Defaults["w"]
	set := remindSettings{}
	if rawSet != nil {
		// Each on its own, so an odd value in one never silences the other.
		var s struct{ W, Remind json.RawMessage }
		json.Unmarshal(rawSet, &s)     //nolint:errcheck // sync only stores objects
		json.Unmarshal(s.W, &water)    //nolint:errcheck // keeps the default
		json.Unmarshal(s.Remind, &set) //nolint:errcheck // keeps the defaults
	}
	for _, r := range a.plan.remindersDue(now, d, set, water) {
		for _, sub := range subs {
			if sub.CreatedAt.After(r.due) {
				continue // turned on after this one's time: nothing to catch up on
			}
			mine, err := a.store.ClaimPush(ctx, sub.ID, day, r.slot, r.at)
			if err != nil {
				return err
			}
			if !mine {
				continue // sent already, by this replica or the other
			}
			if err := a.push(ctx, sub, r.msg); err != nil && !errors.Is(err, errPushGone) {
				a.log.Warn("push failed, will retry", "slot", r.slot, "err", err)
				if err := a.store.ReleasePush(ctx, sub.ID, day, r.slot, r.at); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var errPushGone = errors.New("this device no longer accepts notifications")

// push sends one message. A subscription the service says is gone is deleted.
func (a *App) push(ctx context.Context, s pushSub, m pushMessage) error {
	pub, priv, err := a.store.PushKeys(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	res, err := webpush.SendNotificationWithContext(ctx, body,
		&webpush.Subscription{Endpoint: s.Endpoint, Keys: webpush.Keys{P256dh: s.P256dh, Auth: s.Auth}},
		&webpush.Options{HTTPClient: a.pushClient, Subscriber: "https://plan.upenderbattu.com",
			VAPIDPublicKey: pub, VAPIDPrivateKey: priv, TTL: pushTTL, Urgency: webpush.UrgencyHigh})
	if err != nil {
		pushSends.WithLabelValues("error").Inc()
		var ue *url.Error // its text has the endpoint, which must stay out of the logs
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer res.Body.Close()
	why, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		pushSends.WithLabelValues("gone").Inc()
		if err := a.store.DeletePushSub(ctx, s.Endpoint); err != nil {
			return err
		}
		return errPushGone
	case res.StatusCode >= 300:
		pushSends.WithLabelValues("error").Inc()
		return fmt.Errorf("push service answered %d: %s", res.StatusCode, clean(string(why), 200))
	}
	pushSends.WithLabelValues("ok").Inc()
	return nil
}

// newPushClient never follows redirects: the address was checked, a new one was not.
func newPushClient() webpush.HTTPClient {
	return &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// ---- handlers (coach only) ----

func (a *App) getPush(w http.ResponseWriter, r *http.Request) {
	pub, _, err := a.store.PushKeys(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"publicKey": pub})
}

func b64(s string) []byte {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return nil
	}
	return b
}

func (a *App) subscribePush(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !pushHost(in.Endpoint) || len(in.Endpoint) > 1000 {
		writeError(w, http.StatusBadRequest, "this browser's push service is not supported")
		return
	}
	if _, err := ecdh.P256().NewPublicKey(b64(in.P256dh)); err != nil || len(b64(in.Auth)) != 16 {
		writeError(w, http.StatusBadRequest, "bad subscription keys")
		return
	}
	c, err := r.Cookie(sessionCookie) // there is one: a.coach checked it
	if err != nil {
		writeError(w, http.StatusUnauthorized, "log in first")
		return
	}
	if err := a.store.PutPushSub(r.Context(), pushSub{Endpoint: in.Endpoint, P256dh: in.P256dh, Auth: in.Auth, CreatedAt: a.now()}, hashToken(c.Value)); err != nil {
		a.serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pushEndpoint reads {"endpoint": ...}, how a device names itself.
func pushEndpoint(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	ok := decodeJSON(w, r, &in)
	return in.Endpoint, ok
}

func (a *App) unsubscribePush(w http.ResponseWriter, r *http.Request) {
	ep, ok := pushEndpoint(w, r)
	if !ok {
		return
	}
	if err := a.store.DeletePushSub(r.Context(), ep); err != nil {
		a.serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) testPush(w http.ResponseWriter, r *http.Request) {
	ep, ok := pushEndpoint(w, r)
	if !ok {
		return
	}
	subs, err := a.store.PushSubs(r.Context(), a.passwordID())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	for _, s := range subs {
		if s.Endpoint != ep {
			continue
		}
		err := a.push(r.Context(), s, pushMessage{Title: "Reminders work", Body: "This is what they look like on this device.", Tag: "test"})
		if errors.Is(err, errPushGone) {
			writeError(w, http.StatusGone, "This device stopped accepting notifications. Turn reminders off and on again.")
			return
		}
		if err != nil {
			a.log.Warn("test push failed", "err", err)
			writeError(w, http.StatusBadGateway, "The notification service did not accept it. Try again in a minute.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeError(w, http.StatusNotFound, "Reminders are not on for this device.")
}

// ---- store ----

// EnsurePushKeys makes the key pair on the first start ever; after that it must
// never change, or every device has to subscribe again.
func (s *Store) EnsurePushKeys(ctx context.Context) error {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO push_keys (public_key, private_key) VALUES ($1, $2) ON CONFLICT DO NOTHING`, pub, priv)
	return err
}

func (s *Store) PushKeys(ctx context.Context) (pub, priv string, err error) {
	err = s.db.QueryRow(ctx, `SELECT public_key, private_key FROM push_keys`).Scan(&pub, &priv)
	return pub, priv, err
}

// PushSubs lists the devices whose login is still valid.
func (s *Store) PushSubs(ctx context.Context, passwordID []byte) ([]pushSub, error) {
	rows, err := s.db.Query(ctx, `
		SELECT p.id, p.endpoint, p.p256dh, p.auth, p.created_at
		FROM push_subs p JOIN sessions s ON s.token_hash = p.session_hash
		WHERE s.password_id = $1 AND s.expires_at > now() ORDER BY p.id`, passwordID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (p pushSub, err error) {
		err = r.Scan(&p.ID, &p.Endpoint, &p.P256dh, &p.Auth, &p.CreatedAt)
		return p, err
	})
}

// PutPushSub adds a device, or moves a known one to the login it has now.
func (s *Store) PutPushSub(ctx context.Context, p pushSub, session []byte) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO push_subs (endpoint, p256dh, auth, session_hash, created_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (endpoint) DO UPDATE SET p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth, session_hash = EXCLUDED.session_hash`,
		p.Endpoint, p.P256dh, p.Auth, session, p.CreatedAt)
	return err
}

func (s *Store) DeletePushSub(ctx context.Context, endpoint string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM push_subs WHERE endpoint = $1`, endpoint)
	return err
}

// ClaimPush reports whether the caller is the one to send this reminder.
func (s *Store) ClaimPush(ctx context.Context, sub int64, day, slot, at string) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO push_sent (sub_id, day, slot, at) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, sub, day, slot, at)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	_, err = s.db.Exec(ctx, `DELETE FROM push_sent WHERE day < $1::date - 7`, day)
	return true, err
}

func (s *Store) ReleasePush(ctx context.Context, sub int64, day, slot, at string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM push_sent WHERE sub_id = $1 AND day = $2 AND slot = $3 AND at = $4`, sub, day, slot, at)
	return err
}
