package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

type syncOut struct {
	Cursor int64 `json:"cursor"`
	Days   []struct {
		Date      string         `json:"date"`
		Data      map[string]any `json:"data"`
		UpdatedAt string         `json:"updatedAt"`
		Rev       int64          `json:"rev"`
	} `json:"days"`
	Changes []struct {
		Date      string         `json:"date"`
		Meal      string         `json:"meal"`
		Data      map[string]any `json:"data"`
		UpdatedAt string         `json:"updatedAt"`
	} `json:"changes"`
	Settings *struct {
		Data      map[string]any `json:"data"`
		UpdatedAt string         `json:"updatedAt"`
	} `json:"settings"`
	More bool `json:"more"`
}

func (o syncOut) change(date, meal string) map[string]any {
	for _, c := range o.Changes {
		if c.Date == date && c.Meal == meal {
			return c.Data
		}
	}
	return nil
}

func (o syncOut) day(date string) map[string]any {
	for _, d := range o.Days {
		if d.Date == date {
			return d.Data
		}
	}
	return nil
}

func dayJSON(date, note, at string) string {
	return fmt.Sprintf(`{"date":%q,"data":{"notes":%q},"updatedAt":%q}`, date, note, at)
}

// The fake clock in setup() is 2026-12-04T03:30Z.
func TestSyncPushPullAndLastWriteWins(t *testing.T) {
	e := setup(t)
	e.login()

	// Phone pushes two days and its settings.
	var phone syncOut
	body := `{"cursor":0,"days":[` + dayJSON("2026-12-01", "phone v1", "2026-12-01T10:00:00Z") + `,` +
		dayJSON("2026-12-02", "phone", "2026-12-02T10:00:00Z") + `],"settings":{"data":{"kcal":2200},"updatedAt":"2026-12-01T09:00:00Z"}}`
	if code := e.do("POST", "/api/sync", body, &phone); code != 200 {
		t.Fatalf("phone push = %d", code)
	}
	if len(phone.Days) != 2 || phone.Cursor == 0 || phone.Settings == nil {
		t.Fatalf("phone push response = %+v", phone)
	}

	// A new device (the Mac) pulls everything from cursor 0.
	var mac syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[]}`, &mac)
	if mac.day("2026-12-01")["notes"] != "phone v1" || mac.Settings == nil || mac.Settings.Data["kcal"] != 2200.0 {
		t.Fatalf("mac pull = %+v", mac)
	}

	// Nothing new: an empty pull returns nothing and keeps the cursor.
	var again syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[]}`, mac.Cursor), &again)
	if len(again.Days) != 0 || again.Settings != nil || again.Cursor != mac.Cursor {
		t.Fatalf("idle pull = %+v", again)
	}

	// Mac edits Dec 1 later; then the phone pushes an OLDER edit it made offline.
	var r syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[%s]}`, mac.Cursor, dayJSON("2026-12-01", "mac v2", "2026-12-01T12:00:00Z")), &r)
	if r.day("2026-12-01")["notes"] != "mac v2" {
		t.Fatalf("mac edit = %+v", r)
	}
	var late syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[%s]}`, phone.Cursor, dayJSON("2026-12-01", "phone offline v1.5", "2026-12-01T11:00:00Z")), &late)
	// The older edit loses, and the phone learns the winner in the same response.
	if got := late.day("2026-12-01")["notes"]; got != "mac v2" {
		t.Fatalf("after older push, server copy = %v, want mac v2", got)
	}
	// Pushing the same edit twice is harmless (idempotent).
	var twice syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[%s]}`, late.Cursor, dayJSON("2026-12-01", "mac v2", "2026-12-01T12:00:00Z")), &twice)
	if twice.day("2026-12-01")["notes"] != "mac v2" || twice.Cursor != late.Cursor {
		t.Fatalf("repeat push changed something: %+v", twice)
	}
}

func TestSyncClampsFutureEdits(t *testing.T) {
	e := setup(t)
	e.login()
	// A clock a year ahead is stored as the server's "now" (03:30), so it cannot
	// win every future conflict: a real edit made after 03:30 still beats it.
	e.do("POST", "/api/sync", `{"cursor":0,"days":[`+dayJSON("2026-12-03", "fast clock", "2027-12-01T00:00:00Z")+`]}`, nil)
	var r syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[]}`, &r)
	if len(r.Days) != 1 || r.Days[0].UpdatedAt != "2026-12-04T03:30:00Z" {
		t.Fatalf("future updatedAt stored as %+v, want 2026-12-04T03:30:00Z", r.Days)
	}
	e.app.now = func() time.Time { return time.Date(2026, 12, 4, 3, 45, 0, 0, time.UTC) }
	var r2 syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[`+dayJSON("2026-12-03", "later real edit", "2026-12-04T03:40:00Z")+`]}`, &r2)
	if got := r2.day("2026-12-03")["notes"]; got != "later real edit" {
		t.Fatalf("after a later real edit, server copy = %v", got)
	}
}

func TestSyncValidation(t *testing.T) {
	e := setup(t)
	e.login()
	for _, body := range []string{
		`{"cursor":-1,"days":[]}`,
		`{"cursor":0,"days":[{"date":"2026-02-30","data":{},"updatedAt":"2026-12-01T00:00:00Z"}]}`,
		`{"cursor":0,"days":[{"date":"2026-12-01","data":[1,2],"updatedAt":"2026-12-01T00:00:00Z"}]}`,
		`{"cursor":0,"days":[{"date":"2026-12-01","data":{}}]}`,
		`{"cursor":0,"days":[` + dayJSON("2026-12-01", "a", "2026-12-01T00:00:00Z") + `,` + dayJSON("2026-12-01", "b", "2026-12-01T00:00:00Z") + `]}`,
		`{"cursor":0,"days":[],"settings":{"data":"x","updatedAt":"2026-12-01T00:00:00Z"}}`,
		`{"cursor":0,"days":[],"extra":1}`,
		`{"cursor":0,"days":[],"changes":[{"date":"2026-12-01","meal":"snack","data":{},"updatedAt":"2026-12-01T00:00:00Z"}]}`,
		`{"cursor":0,"days":[],"changes":[{"date":"2026-12-01","meal":"lunch","data":[],"updatedAt":"2026-12-01T00:00:00Z"}]}`,
		`{"cursor":0,"days":[],"changes":[{"date":"2026-12-01","meal":"lunch","data":{},"updatedAt":"2026-12-01T00:00:00Z"},{"date":"2026-12-01","meal":"lunch","data":{},"updatedAt":"2026-12-01T00:00:00Z"}]}`,
		`{"cursor":0,"days":[{"date":"2026-12-01","data":{"notes":"` + strings.Repeat("x", 70<<10) + `"},"updatedAt":"2026-12-01T00:00:00Z"}]}`,
	} {
		if code := e.do("POST", "/api/sync", body, nil); code != 400 {
			t.Errorf("POST /api/sync %.80s... = %d, want 400", body, code)
		}
	}
}

func TestSyncPagesLargePulls(t *testing.T) {
	e := setup(t)
	e.login()
	// 520 days, pushed in two requests (the per-request limit is 400).
	for start := 0; start < 520; start += 260 {
		var days []string
		for i := start; i < start+260; i++ {
			d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(dateLayout)
			days = append(days, dayJSON(d, "n", "2025-12-01T00:00:00Z"))
		}
		if code := e.do("POST", "/api/sync", `{"cursor":0,"days":[`+strings.Join(days, ",")+`]}`, nil); code != 200 {
			t.Fatalf("push = %d", code)
		}
	}
	var p1, p2 syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[]}`, &p1)
	if len(p1.Days) != syncPullLimit || !p1.More {
		t.Fatalf("first page: %d days, more=%v", len(p1.Days), p1.More)
	}
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[]}`, p1.Cursor), &p2)
	if len(p2.Days) != 20 || p2.More {
		t.Fatalf("second page: %d days, more=%v", len(p2.Days), p2.More)
	}
}

// Plan changes sync on their own rows: a change never touches the day log, and
// a stale day log pushed from an offline phone never touches a change.
func TestSyncPlanChanges(t *testing.T) {
	e := setup(t)
	e.login()
	var phone syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[`+dayJSON("2026-12-03", "ate breakfast", "2026-12-03T14:00:00Z")+`]}`, &phone)

	// Mac changes lunch.
	var mac syncOut
	if code := e.do("POST", "/api/sync", `{"cursor":0,"days":[],"changes":[{"date":"2026-12-03","meal":"lunch","data":{"items":[{"name":"Tofu","k":200}],"by":"app"},"updatedAt":"2026-12-03T15:00:00Z"}]}`, &mac); code != 200 {
		t.Fatalf("push change = %d", code)
	}
	if mac.change("2026-12-03", "lunch") == nil || mac.day("2026-12-03")["notes"] != "ate breakfast" {
		t.Fatalf("mac response = %+v", mac)
	}

	// The phone, offline since, pushes an edit of the same day: both survive.
	var r syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[%s]}`, phone.Cursor, dayJSON("2026-12-03", "ate lunch", "2026-12-03T16:00:00Z")), &r)
	if r.day("2026-12-03")["notes"] != "ate lunch" || r.change("2026-12-03", "lunch") == nil {
		t.Fatalf("phone pull = %+v", r)
	}

	// Back to plan ({}), an older write of the change loses.
	e.do("POST", "/api/sync", `{"cursor":0,"days":[],"changes":[{"date":"2026-12-03","meal":"lunch","data":{},"updatedAt":"2026-12-03T17:00:00Z"}]}`, nil)
	var r2 syncOut
	e.do("POST", "/api/sync", `{"cursor":0,"days":[],"changes":[{"date":"2026-12-03","meal":"lunch","data":{"items":[{"name":"old"}]},"updatedAt":"2026-12-03T15:30:00Z"}]}`, &r2)
	if got := r2.change("2026-12-03", "lunch"); got == nil || len(got) != 0 {
		t.Fatalf("change after reset + older push = %v, want {}", got)
	}
}

// A day pushed with the revision it was edited from is written only if nobody
// changed the day since; otherwise the device gets the stored day to merge with.
func TestSyncBaseRevision(t *testing.T) {
	e := setup(t)
	e.login()
	const day = "2026-12-01"
	push := func(base int64, note, at string) syncOut {
		t.Helper()
		var out syncOut
		body := fmt.Sprintf(`{"cursor":1000000,"days":[{"date":%q,"base":%d,"data":{"notes":%q},"updatedAt":%q}]}`, day, base, note, at)
		if code := e.do("POST", "/api/sync", body, &out); code != 200 || len(out.Days) != 1 {
			t.Fatalf("push %s = %d, %+v", note, code, out)
		}
		return out
	}
	first := push(0, "first", "2026-12-01T10:00:00Z")
	r1 := first.Days[0].Rev
	if first.day(day)["notes"] != "first" || r1 == 0 {
		t.Fatalf("first push = %+v", first)
	}
	// Right base: written, even from a device whose clock is behind.
	second := push(r1, "second", "2026-12-01T09:00:00Z")
	r2 := second.Days[0].Rev
	if second.day(day)["notes"] != "second" || r2 <= r1 {
		t.Fatalf("push on the current rev = %+v", second)
	}
	at := func(o syncOut) time.Time { v, _ := time.Parse(time.RFC3339Nano, o.Days[0].UpdatedAt); return v }
	if !at(second).After(at(first)) {
		t.Fatalf("updatedAt went back: %s after %s", second.Days[0].UpdatedAt, first.Days[0].UpdatedAt)
	}
	// Stale base: not written although it is newer, and the stored day comes back.
	for _, base := range []int64{r1, 0} {
		if got := push(base, "stale", "2026-12-01T20:00:00Z"); got.day(day)["notes"] != "second" || got.Days[0].Rev != r2 {
			t.Fatalf("push on stale rev %d = %+v", base, got)
		}
	}
	if got := push(r2, "merged", "2026-12-01T20:00:00Z"); got.day(day)["notes"] != "merged" {
		t.Fatalf("push of the merged day = %+v", got)
	}
}

// Settings are last write wins, but the user's own foods in them are not: a
// push never removes a food another device added, and a delete ({del:1}) stays.
func TestSyncMergesOwnFoods(t *testing.T) {
	e := setup(t)
	e.login()
	push := func(data, at string) syncOut {
		t.Helper()
		var out syncOut
		if code := e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":0,"days":[],"settings":{"data":%s,"updatedAt":%q}}`, data, at), &out); code != 200 || out.Settings == nil {
			t.Fatalf("push = %d %+v", code, out)
		}
		return out
	}
	kcalOf := func(o syncOut, id string) any {
		foods, _ := o.Settings.Data["foods"].(map[string]any)
		f, _ := foods[id].(map[string]any)
		return f["k"]
	}
	push(`{"kcal":2000,"foods":{"bar":{"k":210,"at":10}}}`, "2026-12-01T10:00:00Z")

	// An app version that knows no foods pushes newer settings.
	o := push(`{"kcal":2100}`, "2026-12-01T11:00:00Z")
	if o.Settings.Data["kcal"] != 2100.0 || kcalOf(o, "bar") != 210.0 {
		t.Fatalf("newer settings without foods: %+v", o.Settings)
	}
	// Older settings lose, but their new food is kept and other devices hear of it.
	o2 := push(`{"kcal":1,"foods":{"soup":{"k":90,"at":20},"bar":{"k":1,"at":5}}}`, "2026-12-01T09:00:00Z")
	if o2.Settings.Data["kcal"] != 2100.0 || kcalOf(o2, "soup") != 90.0 || kcalOf(o2, "bar") != 210.0 {
		t.Fatalf("older settings with a new food: %+v", o2.Settings)
	}
	var other syncOut
	e.do("POST", "/api/sync", fmt.Sprintf(`{"cursor":%d,"days":[]}`, o.Cursor), &other)
	if other.Settings == nil || kcalOf(other, "soup") != 90.0 {
		t.Fatalf("another device did not get the food: %+v", other.Settings)
	}
	// Repeating a push changes nothing.
	if again := push(`{"kcal":1,"foods":{"soup":{"k":90,"at":20}}}`, "2026-12-01T09:00:00Z"); again.Cursor != other.Cursor {
		t.Fatalf("repeat moved the cursor from %d to %d", other.Cursor, again.Cursor)
	}
	// A delete wins over the older copy a device still has.
	push(`{"foods":{"bar":{"k":210,"at":30,"del":1}}}`, "2026-12-01T12:00:00Z")
	o = push(`{"foods":{"bar":{"k":210,"at":10}}}`, "2026-12-01T13:00:00Z")
	if f := o.Settings.Data["foods"].(map[string]any)["bar"].(map[string]any); f["del"] != 1.0 {
		t.Fatalf("a deleted food came back: %+v", f)
	}
	// Junk in place of foods is not merged and breaks nothing; 100 KB of foods fits.
	push(`{"foods":"junk"}`, "2026-12-01T14:00:00Z")
	push(`{"foods":{"big":{"n":"`+strings.Repeat("x", 100<<10)+`","at":1}}}`, "2026-12-01T15:00:00Z")
}
