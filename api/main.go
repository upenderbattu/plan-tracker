// Command api serves the plan tracker: the static app, the coach's workout API
// and the trainee link. Configuration comes from environment variables (12-factor).
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/crypto/bcrypt"

	_ "time/tzdata" // the distroless image has no zoneinfo
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		hashPassword()
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// hashPassword reads a password on stdin and prints its bcrypt hash for COACH_PASSWORD_HASH.
func hashPassword() {
	fmt.Fprint(os.Stderr, "Password: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	pw := strings.TrimRight(line, "\r\n")
	if len(pw) < 10 {
		fmt.Fprintln(os.Stderr, "use at least 10 characters")
		os.Exit(1)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(string(h))
}

func run(log *slog.Logger) error {
	dbURL := os.Getenv("DATABASE_URL")
	hash := os.Getenv("COACH_PASSWORD_HASH")
	if dbURL == "" || hash == "" {
		return errors.New("DATABASE_URL and COACH_PASSWORD_HASH must be set")
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return fmt.Errorf("COACH_PASSWORD_HASH is not a bcrypt hash: %w", err)
	}
	tz, err := time.LoadLocation(env("APP_TZ", "America/New_York"))
	if err != nil {
		return err
	}

	mcpHash, err := parseMCPTokenHash(os.Getenv("MCP_TOKEN_SHA256"))
	if err != nil {
		return err
	}
	staticDir := env("STATIC_DIR", "../site")
	plan, err := loadPlan(staticDir)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	store := &Store{db: pool}

	// The database may come up after the app (compose, Kubernetes): retry for a while.
	for attempt := 1; ; attempt++ {
		err = store.Migrate(ctx)
		if err == nil {
			break
		}
		if attempt == 30 || ctx.Err() != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		log.Warn("database not ready, retrying", "attempt", attempt, "err", err)
		time.Sleep(2 * time.Second)
	}

	app := &App{
		store:        store,
		coachHash:    []byte(hash),
		tz:           tz,
		secureCookie: env("COOKIE_SECURE", "true") == "true",
		trustProxy:   env("TRUST_PROXY", "false") == "true",
		staticDir:    staticDir,
		limiter:      newLimiter(5, time.Minute),
		log:          log,
		now:          time.Now,
		plan:         plan,
		mcpTokenHash: mcpHash,
		mcpLimiter:   newLimiter(120, time.Minute),
	}

	srv := &http.Server{
		Addr:              ":" + env("PORT", "8080"),
		Handler:           app.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	// Metrics on their own port, so they are never exposed through the public ingress.
	metrics := &http.Server{Addr: ":" + env("METRICS_PORT", "9090"), Handler: promhttp.Handler(), ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	go func() { errc <- metrics.ListenAndServe() }()
	log.Info("listening", "addr", srv.Addr, "metrics", metrics.Addr, "tz", tz.String(), "mcp", len(mcpHash) > 0)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Graceful shutdown: Kubernetes sends SIGTERM, then waits terminationGracePeriodSeconds.
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	metrics.Shutdown(shutdownCtx) //nolint:errcheck
	return srv.Shutdown(shutdownCtx)
}
