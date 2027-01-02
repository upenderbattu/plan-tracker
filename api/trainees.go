package main

// Trainee accounts: the coach invites people by name, each sets a username and
// password through a one-time link, then logs in to see today's workout, mark
// it done with a note, and see who else finished. Gated by the feature flag
// "trainee_accounts" (off / pilot / on), switched in the Coach tab.
//
// Trainee sessions live in their own table and cookie. The coach check
// (auth.go) only reads the coach's `sessions` table, so a trainee login can
// never open the tracker, the diet data or any coach endpoint.

import (
	"context"
	"errors"
	"math"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	traineeCookie  = "pt_trainee"
	traineeTTL     = 60 * 24 * time.Hour
	inviteTTL      = 7 * 24 * time.Hour
	flagTrainees   = "trainee_accounts"
	historyDays    = 14  // how far back a trainee can still mark a workout done
	pastDays       = 366 // how far back the trainee page lists past workouts
	maxNote        = 500
	minPasswordLen = 10
)

var usernameRE = regexp.MustCompile(`^[a-z0-9._-]{3,30}$`)

// A Claude chat's address. Anything else is refused: the page turns it into a
// link the trainee taps.
var chatRE = regexp.MustCompile(`^https://claude\.ai/chat/[0-9a-f-]{36}$`)

// dummyHash is compared against when a username does not exist, so a login
// for an unknown name takes as long as one with a wrong password.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("no such user, constant time"), bcrypt.DefaultCost)

// Trainee is what the coach sees in the list.
type Trainee struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Username  *string   `json:"username"` // nil until the invite is accepted
	Pilot     bool      `json:"pilot"`
	Disabled  bool      `json:"disabled"`
	Invite    bool      `json:"invitePending"`
	Chat      string    `json:"claudeChat"` // their own Claude chat for logging food, or ""
	CreatedAt time.Time `json:"createdAt"`
}

// traineeSession is the logged-in trainee a request belongs to.
type traineeSession struct {
	ID    int64
	Name  string
	Pilot bool
	Chat  string // set by TraineeBySession only
}

// DoneMark is one trainee's "done" and note for one day.
type DoneMark struct {
	Date      string    `json:"date"`
	TraineeID int64     `json:"traineeId"`
	Name      string    `json:"name"`
	Done      bool      `json:"done"`
	Note      string    `json:"note"`
	UpdatedAt time.Time `json:"updatedAt"`
}

var errNameTaken = errors.New("name taken")
var errUsernameTaken = errors.New("username taken")

func isUniqueViolation(err error, constraint string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && (constraint == "" || pe.ConstraintName == constraint)
}

// ---- store ----

func (s *Store) FlagState(ctx context.Context, name string) (string, error) {
	var st string
	err := s.db.QueryRow(ctx, `SELECT state FROM feature_flags WHERE name = $1`, name).Scan(&st)
	if errors.Is(err, pgx.ErrNoRows) {
		return "off", nil
	}
	return st, err
}

func (s *Store) SetFlag(ctx context.Context, name, state string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO feature_flags (name, state) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET state = EXCLUDED.state, updated_at = now()`, name, state)
	return err
}

const traineeCols = `t.id, t.name, t.username, t.pilot, t.disabled_at IS NOT NULL,
	EXISTS (SELECT 1 FROM trainee_invites i WHERE i.trainee_id = t.id AND i.expires_at > now()), t.claude_chat, t.created_at`

func scanTrainee(row pgx.Row) (Trainee, error) {
	var t Trainee
	err := row.Scan(&t.ID, &t.Name, &t.Username, &t.Pilot, &t.Disabled, &t.Invite, &t.Chat, &t.CreatedAt)
	return t, err
}

func (s *Store) ListTrainees(ctx context.Context) ([]Trainee, error) {
	rows, err := s.db.Query(ctx, `SELECT `+traineeCols+` FROM trainees t ORDER BY lower(t.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trainee{}
	for rows.Next() {
		t, err := scanTrainee(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTrainee(ctx context.Context, id int64) (*Trainee, error) {
	t, err := scanTrainee(s.db.QueryRow(ctx, `SELECT `+traineeCols+` FROM trainees t WHERE t.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) CreateTrainee(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO trainees (name) VALUES ($1) RETURNING id`, name).Scan(&id)
	if isUniqueViolation(err, "trainees_name") {
		return 0, errNameTaken
	}
	return id, err
}

// NewInvite replaces any open invite for the trainee with a fresh one.
// Expiry is computed by the database (now() + ttl) and checked against its own
// clock, so one clock decides both.
func (s *Store) NewInvite(ctx context.Context, traineeID int64, hash []byte, ttl time.Duration) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM trainee_invites WHERE trainee_id = $1 OR expires_at < now()`, traineeID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO trainee_invites (token_hash, trainee_id, expires_at) VALUES ($1, $2, now() + make_interval(secs => $3))`, hash, traineeID, ttl.Seconds())
		return err
	})
}

// InviteTrainee returns who an open invite is for, or nil.
func (s *Store) InviteTrainee(ctx context.Context, hash []byte) (*traineeSession, *string, error) {
	var t traineeSession
	var username *string
	err := s.db.QueryRow(ctx, `SELECT t.id, t.name, t.pilot, t.username FROM trainee_invites i
		JOIN trainees t ON t.id = i.trainee_id
		WHERE i.token_hash = $1 AND i.expires_at > now() AND t.disabled_at IS NULL`, hash).Scan(&t.ID, &t.Name, &t.Pilot, &username)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &t, username, nil
}

// AcceptInvite sets the username (first time only) and password, uses up the
// invite and logs the trainee out everywhere else.
func (s *Store) AcceptInvite(ctx context.Context, hash []byte, username, passwordHash string) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM trainee_invites WHERE token_hash = $1 AND expires_at > now() RETURNING trainee_id`, hash).Scan(&id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE trainees SET username = COALESCE(username, $2), password_hash = $3
			WHERE id = $1 AND disabled_at IS NULL`, id, username, passwordHash)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM trainee_sessions WHERE trainee_id = $1`, id)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if isUniqueViolation(err, "trainees_username_key") {
		return 0, errUsernameTaken
	}
	return id, err
}

// TraineeLogin returns the trainee id and stored hash for an enabled account.
func (s *Store) TraineeLogin(ctx context.Context, username string) (int64, []byte, error) {
	var id int64
	var hash string
	err := s.db.QueryRow(ctx, `SELECT id, password_hash FROM trainees
		WHERE username = $1 AND password_hash IS NOT NULL AND disabled_at IS NULL`, username).Scan(&id, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	return id, []byte(hash), err
}

func (s *Store) CreateTraineeSession(ctx context.Context, traineeID int64, hash []byte, ttl time.Duration) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM trainee_sessions WHERE expires_at < now()`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO trainee_sessions (token_hash, trainee_id, expires_at) VALUES ($1, $2, now() + make_interval(secs => $3))`, hash, traineeID, ttl.Seconds())
	return err
}

// TraineeBySession returns the enabled trainee behind a session, or nil.
func (s *Store) TraineeBySession(ctx context.Context, hash []byte) (*traineeSession, error) {
	var t traineeSession
	err := s.db.QueryRow(ctx, `SELECT t.id, t.name, t.pilot, t.claude_chat FROM trainee_sessions ts
		JOIN trainees t ON t.id = ts.trainee_id
		WHERE ts.token_hash = $1 AND ts.expires_at > now() AND t.disabled_at IS NULL`, hash).Scan(&t.ID, &t.Name, &t.Pilot, &t.Chat)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) DeleteTraineeSession(ctx context.Context, hash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM trainee_sessions WHERE token_hash = $1`, hash)
	return err
}

// UpdateTrainee changes the pilot tick, the Claude chat link and/or disables the account. Disabling
// also ends every session and open invite.
func (s *Store) UpdateTrainee(ctx context.Context, id int64, pilot, disabled *bool, chat *string) (bool, error) {
	found := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE trainees SET
			pilot = COALESCE($2::boolean, pilot),
			disabled_at = CASE WHEN $3::boolean IS NULL THEN disabled_at
			                   WHEN $3::boolean THEN COALESCE(disabled_at, now()) ELSE NULL END,
			claude_chat = COALESCE($4::text, claude_chat)
			WHERE id = $1`, id, pilot, disabled, chat)
		if err != nil {
			return err
		}
		found = tag.RowsAffected() > 0
		if found && disabled != nil && *disabled {
			if _, err := tx.Exec(ctx, `DELETE FROM trainee_sessions WHERE trainee_id = $1`, id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM trainee_invites WHERE trainee_id = $1`, id)
		}
		return err
	})
	return found, err
}

// DeleteTrainee removes a disabled trainee and, through ON DELETE CASCADE,
// everything stored about them: logins, invites, done marks, notes, measurements.
func (s *Store) DeleteTrainee(ctx context.Context, id int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM trainees WHERE id = $1 AND disabled_at IS NOT NULL`, id)
	return tag.RowsAffected() > 0, err
}

// TraineeMarks returns every done mark and note of one trainee, oldest first.
func (s *Store) TraineeMarks(ctx context.Context, id int64) ([]DoneMark, error) {
	rows, err := s.db.Query(ctx, `SELECT to_char(d.day, 'YYYY-MM-DD'), d.trainee_id, t.name, d.done, d.note, d.updated_at
		FROM workout_done d JOIN trainees t ON t.id = d.trainee_id WHERE d.trainee_id = $1 ORDER BY d.day`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DoneMark{}
	for rows.Next() {
		var m DoneMark
		if err := rows.Scan(&m.Date, &m.TraineeID, &m.Name, &m.Done, &m.Note, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) PutDone(ctx context.Context, day string, traineeID int64, done bool, note string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO workout_done (day, trainee_id, done, note) VALUES ($1::date, $2, $3, $4)
		ON CONFLICT (day, trainee_id) DO UPDATE SET done = EXCLUDED.done, note = EXCLUDED.note, updated_at = now()`,
		day, traineeID, done, note)
	return err
}

// ListDone returns marks between two days. pilotOnly limits it to pilot
// trainees (while the flag is "pilot", others are not shown to anyone).
func (s *Store) ListDone(ctx context.Context, from, to string, pilotOnly bool) ([]DoneMark, error) {
	rows, err := s.db.Query(ctx, `SELECT to_char(d.day, 'YYYY-MM-DD'), d.trainee_id, t.name, d.done, d.note, d.updated_at
		FROM workout_done d JOIN trainees t ON t.id = d.trainee_id
		WHERE d.day BETWEEN $1::date AND $2::date AND t.disabled_at IS NULL AND (NOT $3 OR t.pilot)
		ORDER BY d.day, lower(t.name)`, from, to, pilotOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DoneMark{}
	for rows.Next() {
		var m DoneMark
		if err := rows.Scan(&m.Date, &m.TraineeID, &m.Name, &m.Done, &m.Note, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// TeamNames lists the trainees others can see: enabled, account set up, and
// in the pilot while the flag is "pilot".
func (s *Store) TeamNames(ctx context.Context, pilotOnly bool) ([]traineeSession, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, pilot FROM trainees
		WHERE disabled_at IS NULL AND username IS NOT NULL AND (NOT $1 OR pilot) ORDER BY lower(name)`, pilotOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []traineeSession{}
	for rows.Next() {
		var t traineeSession
		if err := rows.Scan(&t.ID, &t.Name, &t.Pilot); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---- flag ----

// traineeAllowed says whether the flag lets this trainee use accounts now.
func flagAllows(state string, pilot bool) bool {
	return state == "on" || (state == "pilot" && pilot)
}

const notAvailable = "trainee accounts are not available yet, ask your coach"

// ---- coach handlers ----

// knownFlags are the flags the Coach tab can switch.
var knownFlags = []string{flagTrainees, flagMeasurements}

func (a *App) getFlags(w http.ResponseWriter, r *http.Request) {
	out := map[string]string{}
	for _, name := range knownFlags {
		st, err := a.store.FlagState(r.Context(), name)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		out[name] = st
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) putFlag(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !slices.Contains(knownFlags, name) {
		writeError(w, http.StatusNotFound, "no such flag")
		return
	}
	var in struct {
		State string `json:"state"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.State != "off" && in.State != "pilot" && in.State != "on" {
		writeError(w, http.StatusBadRequest, "state must be off, pilot or on")
		return
	}
	if err := a.store.SetFlag(r.Context(), name, in.State); err != nil {
		a.serverError(w, r, err)
		return
	}
	a.log.Info("feature flag changed", "flag", name, "state", in.State)
	writeJSON(w, http.StatusOK, map[string]string{name: in.State})
}

func (a *App) listTrainees(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.ListTrainees(r.Context())
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trainees": list})
}

// issueInvite makes a fresh invite and returns its path.
func (a *App) issueInvite(ctx context.Context, id int64) (string, error) {
	tok := newToken()
	if err := a.store.NewInvite(ctx, id, hashToken(tok), inviteTTL); err != nil {
		return "", err
	}
	return "/t/invite/" + tok, nil
}

func (a *App) createTrainee(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 40 {
		writeError(w, http.StatusBadRequest, "name must be 1-40 characters")
		return
	}
	id, err := a.store.CreateTrainee(r.Context(), in.Name)
	if errors.Is(err, errNameTaken) {
		writeError(w, http.StatusConflict, "there is already a trainee with that name")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	a.respondInvite(w, r, id, http.StatusCreated)
}

func (a *App) reinvite(w http.ResponseWriter, r *http.Request) {
	id, ok := a.traineeIDParam(w, r)
	if !ok {
		return
	}
	a.respondInvite(w, r, id, http.StatusOK)
}

func (a *App) respondInvite(w http.ResponseWriter, r *http.Request, id int64, status int) {
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "no such trainee")
		return
	}
	if t.Disabled {
		writeError(w, http.StatusConflict, "enable the account first")
		return
	}
	path, err := a.issueInvite(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	t.Invite = true
	writeJSON(w, status, map[string]any{"trainee": t, "invitePath": path})
}

func (a *App) patchTrainee(w http.ResponseWriter, r *http.Request) {
	id, ok := a.traineeIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		Pilot    *bool   `json:"pilot"`
		Disabled *bool   `json:"disabled"`
		Chat     *string `json:"claudeChat"`
	}
	if !decodeJSON(w, r, &in) || !cleanChat(w, in.Chat) {
		return
	}
	found, err := a.store.UpdateTrainee(r.Context(), id, in.Pilot, in.Disabled, in.Chat)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such trainee")
		return
	}
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// cleanChat trims a pasted chat link in place (nil = not sent, "" = remove it)
// and answers 400 if it is not one.
func cleanChat(w http.ResponseWriter, chat *string) bool {
	if chat == nil {
		return true
	}
	u, _, _ := strings.Cut(strings.TrimSpace(*chat), "?")
	u, _, _ = strings.Cut(u, "#")
	*chat = strings.TrimSuffix(u, "/")
	if *chat != "" && !chatRE.MatchString(*chat) {
		writeError(w, http.StatusBadRequest, "that is not a Claude chat link, it looks like https://claude.ai/chat/ followed by a long id")
		return false
	}
	return true
}

// traineePutChat saves the trainee's own Claude chat link.
func (a *App) traineePutChat(w http.ResponseWriter, r *http.Request, me *traineeSession, _ string) {
	var in struct {
		Chat string `json:"claudeChat"`
	}
	if !decodeJSON(w, r, &in) || !cleanChat(w, &in.Chat) {
		return
	}
	if _, err := a.store.UpdateTrainee(r.Context(), me.ID, nil, nil, &in.Chat); err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"claudeChat": in.Chat})
}

// deleteTrainee is final, so it takes two steps: disable first, then delete.
func (a *App) deleteTrainee(w http.ResponseWriter, r *http.Request) {
	id, ok := a.traineeIDParam(w, r)
	if !ok {
		return
	}
	deleted, err := a.store.DeleteTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if deleted {
		a.log.Info("trainee deleted", "id", id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "no such trainee")
		return
	}
	writeError(w, http.StatusConflict, "disable the account first")
}

// exportTrainee returns everything stored about one trainee, except secrets.
func (a *App) exportTrainee(w http.ResponseWriter, r *http.Request) {
	id, ok := a.traineeIDParam(w, r)
	if !ok {
		return
	}
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "no such trainee")
		return
	}
	marks, err := a.store.TraineeMarks(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	meas, err := a.store.ListMeasurements(r.Context(), id, math.MaxInt32)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"exportedAt": a.now().UTC(), "trainee": t, "workouts": marks, "measurements": meas})
}

func (a *App) traineeIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusNotFound, "no such trainee")
		return 0, false
	}
	return id, true
}

// coachDone lists who finished which day, with notes, for the Coach tab.
func (a *App) coachDone(w http.ResponseWriter, r *http.Request) {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	f, ok1 := validDate(from)
	t, ok2 := validDate(to)
	if !ok1 || !ok2 || t.Before(f) || t.Sub(f) > 92*24*time.Hour {
		writeError(w, http.StatusBadRequest, "from and to must be YYYY-MM-DD, from <= to, at most 92 days")
		return
	}
	list, err := a.store.ListDone(r.Context(), from, to, false)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"done": list})
}

// ---- trainee handlers ----

// trainee wraps a handler that needs a logged-in trainee whom the flag allows.
func (a *App) trainee(next func(http.ResponseWriter, *http.Request, *traineeSession, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(traineeCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "log in first")
			return
		}
		t, err := a.store.TraineeBySession(r.Context(), hashToken(c.Value))
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if t == nil {
			writeError(w, http.StatusUnauthorized, "log in first")
			return
		}
		st, err := a.store.FlagState(r.Context(), flagTrainees)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		if !flagAllows(st, t.Pilot) {
			writeError(w, http.StatusForbidden, notAvailable)
			return
		}
		next(w, r, t, st)
	}
}

func (a *App) setTraineeCookie(w http.ResponseWriter, r *http.Request, id int64) bool {
	tok := newToken()
	exp := a.now().Add(traineeTTL)
	if err := a.store.CreateTraineeSession(r.Context(), id, hashToken(tok), traineeTTL); err != nil {
		a.serverError(w, r, err)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name: traineeCookie, Value: tok, Path: "/", Expires: exp, MaxAge: int(traineeTTL.Seconds()),
		HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteLaxMode,
	})
	return true
}

func (a *App) traineeLogin(w http.ResponseWriter, r *http.Request) {
	if !a.teamLimiter.allow(a.clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	id, hash, err := a.store.TraineeLogin(r.Context(), strings.ToLower(strings.TrimSpace(in.Username)))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if hash == nil {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password)) //nolint:errcheck // same timing as a real check
		writeError(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(in.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	t, err := a.store.GetTrainee(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil || t.Disabled {
		writeError(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	st, err := a.store.FlagState(r.Context(), flagTrainees)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !flagAllows(st, t.Pilot) {
		writeError(w, http.StatusForbidden, notAvailable)
		return
	}
	if a.setTraineeCookie(w, r, id) {
		writeJSON(w, http.StatusOK, map[string]string{"name": t.Name})
	}
}

func (a *App) traineeLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(traineeCookie); err == nil {
		if err := a.store.DeleteTraineeSession(r.Context(), hashToken(c.Value)); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: traineeCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secureCookie, SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

// inviteInfo tells the invite page whose invite it is, and whether the
// username is already set (a password reset) or still to be chosen.
func (a *App) inviteInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	t, username, err := a.store.InviteTrainee(r.Context(), hashToken(r.PathValue("token")))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "this invite link has expired or was already used, ask your coach for a new one")
		return
	}
	st, err := a.store.FlagState(r.Context(), flagTrainees)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !flagAllows(st, t.Pilot) {
		writeError(w, http.StatusForbidden, notAvailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": t.Name, "username": username})
}

func (a *App) acceptInvite(w http.ResponseWriter, r *http.Request) {
	if !a.teamLimiter.allow(a.clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many attempts, try again in a minute")
		return
	}
	var in struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	hash := hashToken(in.Token)
	t, existing, err := a.store.InviteTrainee(r.Context(), hash)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "this invite link has expired or was already used, ask your coach for a new one")
		return
	}
	st, err := a.store.FlagState(r.Context(), flagTrainees)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if !flagAllows(st, t.Pilot) {
		writeError(w, http.StatusForbidden, notAvailable)
		return
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if existing != nil {
		username = *existing // a reset keeps the username
	} else if !usernameRE.MatchString(username) {
		writeError(w, http.StatusBadRequest, "username must be 3-30 characters: letters, numbers, dot, dash or underscore")
		return
	}
	if utf8.RuneCountInString(in.Password) < minPasswordLen || len(in.Password) > 72 {
		writeError(w, http.StatusBadRequest, "password must be at least 10 characters (and at most 72 bytes)")
		return
	}
	pw, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	id, err := a.store.AcceptInvite(r.Context(), hash, username, string(pw))
	if errors.Is(err, errUsernameTaken) {
		writeError(w, http.StatusConflict, "that username is taken, pick another")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if id == 0 {
		writeError(w, http.StatusNotFound, "this invite link has expired or was already used, ask your coach for a new one")
		return
	}
	if a.setTraineeCookie(w, r, id) {
		writeJSON(w, http.StatusOK, map[string]string{"name": t.Name, "username": username})
	}
}

type teamMember struct {
	Name string `json:"name"`
	Me   bool   `json:"me"`
	Done bool   `json:"done"`
	Note string `json:"note"`
}

type historyDay struct {
	Date     string `json:"date"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Done     bool   `json:"done"`
	Note     string `json:"note"`
	Editable bool   `json:"editable"` // still inside the window for marking done
}

// traineeToday is everything the trainee page shows: today's workout only
// (no preview of later days), the team's done marks, and every past workout of
// the last year with the trainee's own marks (markable for the last two weeks).
func (a *App) traineeToday(w http.ResponseWriter, r *http.Request, me *traineeSession, st string) {
	ctx := r.Context()
	today := a.today().Format(dateLayout)
	from := a.today().AddDate(0, 0, -(pastDays - 1)).Format(dateLayout)
	editFrom := a.today().AddDate(0, 0, -(historyDays - 1)).Format(dateLayout)
	wo, err := a.store.GetWorkout(ctx, today)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	pilotOnly := st != "on"
	team, err := a.store.TeamNames(ctx, pilotOnly)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	marks, err := a.store.ListDone(ctx, from, today, pilotOnly)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	workouts, err := a.store.ListWorkouts(ctx, from, today)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	todayMarks := map[int64]DoneMark{}
	mine := map[string]DoneMark{}
	for _, m := range marks {
		if m.Date == today {
			todayMarks[m.TraineeID] = m
		}
		if m.TraineeID == me.ID {
			mine[m.Date] = m
		}
	}
	members := []teamMember{}
	for _, t := range team {
		m := todayMarks[t.ID]
		members = append(members, teamMember{Name: t.Name, Me: t.ID == me.ID, Done: m.Done, Note: m.Note})
	}
	history := []historyDay{}
	for i := len(workouts) - 1; i >= 0; i-- {
		wd := workouts[i]
		if wd.Date == today {
			continue
		}
		m := mine[wd.Date]
		history = append(history, historyDay{Date: wd.Date, Title: wd.Title, Body: wd.Body, Done: m.Done, Note: m.Note, Editable: wd.Date >= editFrom})
	}
	my := mine[today]
	measOn, err := a.measurementsOn(ctx, me)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"name": me.Name, "date": today, "workout": wo,
		"mine": map[string]any{"done": my.Done, "note": my.Note},
		"team": members, "history": history, "claudeChat": me.Chat,
		"features": map[string]bool{"measurements": measOn},
	})
}

// traineePutDone saves "done" and a note for a day that has a workout: today,
// or up to two weeks back for late logging. Never a future day.
func (a *App) traineePutDone(w http.ResponseWriter, r *http.Request, me *traineeSession, _ string) {
	day := r.PathValue("date")
	d, ok := validDate(day)
	if !ok {
		writeError(w, http.StatusBadRequest, "date must be YYYY-MM-DD")
		return
	}
	today := a.today()
	if d.After(today) || d.Before(today.AddDate(0, 0, -(historyDays-1))) {
		writeError(w, http.StatusBadRequest, "you can only mark today or the last two weeks")
		return
	}
	var in struct {
		Done bool   `json:"done"`
		Note string `json:"note"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(in.Note) > maxNote {
		writeError(w, http.StatusBadRequest, "notes are limited to 500 characters")
		return
	}
	wo, err := a.store.GetWorkout(r.Context(), day)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if wo == nil {
		writeError(w, http.StatusNotFound, "no workout that day")
		return
	}
	if err := a.store.PutDone(r.Context(), day, me.ID, in.Done, in.Note); err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"date": day, "done": in.Done, "note": in.Note})
}

func (a *App) traineeAppPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(a.staticDir, "t.html"))
}
