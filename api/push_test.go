package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPushHost(t *testing.T) {
	for u, want := range map[string]bool{
		"https://web.push.apple.com/abc":                       true,
		"https://fcm.googleapis.com/fcm/send/abc":              true,
		"https://updates.push.services.mozilla.com/wpush/v2/x": true,
		"https://wns2-by3p.notify.windows.com/w/?token=x":      true,
		"http://web.push.apple.com/abc":                        false,
		"https://web.push.apple.com:8443/abc":                  false,
		"https://web.push.apple.com@10.0.0.1/abc":              false,
		"https://evil.example/web.push.apple.com":              false,
		"https://push.apple.com.evil.example/":                 false,
		"https://169.254.169.254/opc/v2/instance/":             false,
		"": false,
	} {
		if got := pushHost(u); got != want {
			t.Errorf("pushHost(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestRemindersDue(t *testing.T) {
	p, err := loadPlan("../site")
	if err != nil {
		t.Fatal(err)
	}
	ny, _ := time.LoadLocation("America/New_York")
	const all = `"supps":{"haleem":true,"d3k2":true,"vitc":true,"ster1":true,"psy1":true,"psy2":true,"ster2":true}`
	const wed, mon = "2027-01-06", "2027-01-04" // the plan wakes at 5:45 on both
	for _, c := range []struct{ name, at, day, set, want string }{
		{"weigh-in just after waking", wed + " 05:50", ``, ``, "Morning weigh-in"},
		{"not with the alarm", wed + " 05:49", ``, ``, ""},
		{"still within the window", wed + " 06:19", ``, ``, "Morning weigh-in"},
		{"too late", wed + " 06:20", ``, ``, ""},
		{"weight logged", wed + " 05:50", `"weight":"74,2"`, ``, ""},
		{"weigh-in off", wed + " 05:50", ``, `{"weigh":{"off":true}}`, ""},
		{"a period moves the wake-up", "2026-12-21 05:05", ``, ``, "Morning weigh-in"}, // a Monday
		{"midday, nothing logged", mon + " 13:00", ``, ``, "No meals logged yet"},
		{"the shake is no meal", mon + " 13:00", `"entries":[{"meal":"Pre-workout"},{"meal":"Psyllium"}]`, ``, "No meals logged yet"},
		{"breakfast logged", mon + " 13:00", `"entries":[{"meal":"Breakfast"}]`, ``, ""},
		{"lunch marked as missed", mon + " 13:00", `"marks":{"lunch":{"s":"missed"}}`, ``, ""},
		{"own time", mon + " 12:15", ``, `{"noon":{"at":"12:15"}}`, "No meals logged yet"},
		{"own time replaces the default", mon + " 13:00", ``, `{"noon":{"at":"12:15"}}`, ""},
		{"a bad time falls back", mon + " 13:00", ``, `{"noon":{"at":"soon"}}`, "No meals logged yet"},
		{"evening, all open", mon + " 20:30", ``, ``, "Dinner, 7 supplements and water (0.0 of 3.0 L)."},
		{"evening, all done; the 21:00 ones are not due", mon + " 20:30", `"entries":[{"meal":"Dinner"}],"water":2600,` + all, ``, ""},
		{"evening after 21:00 includes them", mon + " 21:15", `"entries":[{"meal":"Dinner"}],"water":3000,` + all, `{"evening":{"at":"21:15"}}`, "3 supplements."},
		{"evening, dinner missed takes its supplement along", mon + " 20:30", `"marks":{"dinner":{"s":"missed"}},"water":1800,"supps":{"haleem":true,"d3k2":true,"vitc":true,"ster1":true,"psy1":true}`, ``, "1 supplement and water (1.8 of 3.0 L)."},
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", c.at, ny)
		if err != nil {
			t.Fatal(err)
		}
		var d appDay
		if err := json.Unmarshal([]byte("{"+c.day+"}"), &d); err != nil {
			t.Fatal(err)
		}
		set := remindSettings{}
		if c.set != "" {
			if err := json.Unmarshal([]byte(c.set), &set); err != nil {
				t.Fatal(err)
			}
		}
		got := ""
		for _, r := range p.remindersDue(now, d, set, 3) {
			if got += r.msg.Title; r.slot == "evening" {
				got = r.msg.Body
			}
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// fakePush stands in for Apple's push service, and decrypts like a phone does.
type fakePush struct {
	mu     sync.Mutex
	status int
	err    error
	got    []pushMessage
	key    *ecdh.PrivateKey
	auth   []byte
	t      *testing.T
}

func (f *fakePush) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	body, _ := io.ReadAll(r.Body)
	if f.status == 201 {
		f.got = append(f.got, f.open(body))
		f.checkVAPID(r.Header.Get("Authorization"))
	}
	return &http.Response{StatusCode: f.status, Body: io.NopCloser(strings.NewReader("why"))}, nil
}

// open is the receiving side of RFC 8291, written apart from the library.
func (f *fakePush) open(b []byte) (m pushMessage) {
	salt, server, sealed := b[:16], b[21:21+int(b[20])], b[21+int(b[20]):]
	pub, err := ecdh.P256().NewPublicKey(server)
	if err != nil {
		f.t.Error(err)
		return
	}
	secret, _ := f.key.ECDH(pub)
	derive := func(secret, salt []byte, info string, n int) []byte {
		k, err := hkdf.Key(sha256.New, secret, salt, info, n)
		if err != nil {
			f.t.Error(err)
		}
		return k
	}
	ikm := derive(secret, f.auth, "WebPush: info\x00"+string(f.key.PublicKey().Bytes())+string(server), 32)
	block, _ := aes.NewCipher(derive(ikm, salt, "Content-Encoding: aes128gcm\x00", 16))
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, derive(ikm, salt, "Content-Encoding: nonce\x00", 12), sealed, nil)
	if err != nil {
		f.t.Errorf("the phone could not decrypt it: %v", err)
		return
	}
	plain = bytes.TrimRight(plain, "\x00")
	if err := json.Unmarshal(bytes.TrimSuffix(plain, []byte{2}), &m); err != nil {
		f.t.Error(err)
	}
	return m
}

func (f *fakePush) checkVAPID(h string) {
	part := strings.Split(strings.TrimPrefix(h, "vapid t="), ".")
	if len(part) < 3 {
		f.t.Errorf("no VAPID token in %q", h)
		return
	}
	raw, _ := base64.RawURLEncoding.DecodeString(part[1])
	var c struct{ Aud, Sub string }
	json.Unmarshal(raw, &c) //nolint:errcheck
	if c.Aud != "https://web.push.apple.com" || c.Sub != "https://plan.upenderbattu.com" {
		f.t.Errorf("VAPID claims: %s", raw)
	}
}

func (f *fakePush) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.got) }

func (f *fakePush) subscribeBody(endpoint string) string {
	b, _ := json.Marshal(map[string]string{"endpoint": endpoint,
		"p256dh": base64.RawURLEncoding.EncodeToString(f.key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(f.auth)})
	return string(b)
}

func TestReminders(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	f := &fakePush{status: 201, key: key, auth: []byte("0123456789abcdef"), t: t}
	e.app.pushClient = f
	at := func(clock string) {
		n, err := time.ParseInLocation("2006-01-02 15:04", "2027-01-04 "+clock, e.app.tz)
		if err != nil {
			t.Fatal(err)
		}
		e.app.now = func() time.Time { return n }
	}
	tick := func(want int, what string) {
		t.Helper()
		var wg sync.WaitGroup
		for range 4 { // several replicas at once
			wg.Go(func() {
				if err := e.app.remind(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n := f.count(); n != want {
			t.Fatalf("%s: %d sent so far, want %d", what, n, want)
		}
	}
	at("05:00")
	if err := e.app.store.EnsurePushKeys(ctx); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := e.app.store.PushKeys(ctx)
	if err := e.app.store.EnsurePushKeys(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := e.app.store.PushKeys(ctx); again != pub {
		t.Fatal("a second start changed the key")
	}

	const ep = "https://web.push.apple.com/phone"
	body := f.subscribeBody(ep)
	for _, p := range []string{"subscribe", "unsubscribe", "test"} {
		if code := e.do("POST", "/api/push/"+p, body, nil); code != 401 {
			t.Fatalf("%s without login = %d", p, code)
		}
	}
	e.login()
	var k struct{ PublicKey string }
	if e.do("GET", "/api/push", "", &k); k.PublicKey != pub {
		t.Fatalf("public key %q", k.PublicKey)
	}
	if code := e.do("POST", "/api/push/subscribe", f.subscribeBody("https://10.0.0.1/x"), nil); code != 400 {
		t.Fatalf("a private address = %d, want 400", code)
	}
	if code := e.do("POST", "/api/push/subscribe", `{"endpoint":"`+ep+`","p256dh":"x","auth":"y"}`, nil); code != 400 {
		t.Fatalf("bad keys = %d, want 400", code)
	}
	for range 2 { // every app start repeats it
		if code := e.do("POST", "/api/push/subscribe", body, nil); code != 204 {
			t.Fatalf("subscribe = %d", code)
		}
	}
	if code := e.do("POST", "/api/push/test", `{"endpoint":"`+ep+`"}`, nil); code != 204 || f.count() != 1 {
		t.Fatalf("test = %d, %d sent", code, f.count())
	}

	at("12:59")
	tick(1, "before midday")
	at("13:00")
	tick(2, "midday")
	if f.got[1].Title != "No meals logged yet" || f.got[1].Tag != "noon" {
		t.Fatalf("got %+v", f.got[1])
	}
	at("13:05")
	tick(2, "midday again")

	// A service that is down: tried again, and sent once when it is back.
	at("20:30")
	f.status = 503
	tick(2, "service down")
	f.status, f.err = 201, errors.New("no route")
	tick(2, "no network")
	f.err = nil
	tick(3, "service back")

	// Turned on after today's midday: no catching up on it.
	at("13:10")
	if code := e.do("POST", "/api/push/subscribe", f.subscribeBody(ep+"2"), nil); code != 204 {
		t.Fatal(code)
	}
	tick(3, "second device, late")

	// What is synced decides: an own time, and a log that answers it.
	sync := `{"cursor":0,"days":[{"date":"2027-01-04","data":{"entries":[{"meal":"Dinner"}],"water":3000,"supps":{"haleem":true,"d3k2":true,"vitc":true,"ster1":true,"psy1":true,"psy2":true,"ster2":true}},"updatedAt":"2027-01-04T17:00:00Z"}],"changes":[],"settings":{"data":{"w":3,"remind":{"evening":{"at":"19:00"}}},"updatedAt":"2027-01-04T17:00:00Z"}}`
	if code := e.do("POST", "/api/sync", sync, nil); code != 200 {
		t.Fatalf("sync = %d", code)
	}
	at("19:00")
	tick(3, "all logged")

	// A device that is gone is forgotten; logging out ends the rest.
	f.status = 410
	if code := e.do("POST", "/api/push/test", `{"endpoint":"`+ep+`2"}`, nil); code != 410 {
		t.Fatalf("gone device = %d", code)
	}
	f.status = 201
	subs, _ := e.app.store.PushSubs(ctx, e.app.passwordID())
	if len(subs) != 1 {
		t.Fatalf("%d devices left, want 1", len(subs))
	}
	e.do("POST", "/api/logout", "", nil)
	if subs, _ = e.app.store.PushSubs(ctx, e.app.passwordID()); len(subs) != 0 {
		t.Fatal("reminders go on after logging out")
	}
}
