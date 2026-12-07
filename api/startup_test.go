package main

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTransientDBError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{errors.New("dial tcp 10.43.96.86:5432: connect: connection refused"), true},
		{&pgconn.PgError{Code: "57P03"}, true},                                   // the database system is starting up
		{&pgconn.PgError{Code: "53300"}, true},                                   // too many connections
		{&pgconn.PgError{Code: "08006"}, true},                                   // connection failure
		{fmt.Errorf("migration 004: %w", &pgconn.PgError{Code: "42601"}), false}, // syntax error
		{&pgconn.PgError{Code: "42P07"}, false},                                  // table already exists
	} {
		if got := transientDBError(c.err); got != c.want {
			t.Errorf("transientDBError(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// Before the migrations have run the pod is alive but not ready.
func TestReadyzWhileStarting(t *testing.T) {
	a := &App{}
	a.starting.Store(true)
	h := a.routes()
	for path, want := range map[string]int{"/healthz": 200, "/readyz": 503} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, want)
		}
	}
}
