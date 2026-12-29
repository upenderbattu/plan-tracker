package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Labels use the route pattern ("GET /api/w/{token}"), never the raw path, so
// trainee tokens stay out of metrics and label cardinality stays small.
var (
	httpRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "plantracker_http_requests_total",
		Help: "HTTP requests by route, method and status code.",
	}, []string{"route", "method", "code"})
	httpDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "plantracker_http_request_duration_seconds",
		Help:    "HTTP request latency by route.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .3, .5, 1, 2.5}, // .3 = the latency SLO threshold
	}, []string{"route"})
	pushSends = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "plantracker_push_sends_total",
		Help: "Reminder notifications by result: ok, gone (device unsubscribed) or error.",
	}, []string{"result"})
)

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.code = code
	s.ResponseWriter.WriteHeader(code)
}

func (a *App) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		elapsed := time.Since(start)

		route := r.Pattern // set by ServeMux on this request
		if route == "" {
			route = "unmatched"
		}
		route = strings.TrimPrefix(route, r.Method+" ")
		httpRequests.WithLabelValues(route, r.Method, strconv.Itoa(rec.code)).Inc()
		httpDuration.WithLabelValues(route).Observe(elapsed.Seconds())

		if route != "/healthz" && route != "/readyz" {
			a.log.Info("request", "method", r.Method, "route", route, "status", rec.code, "ms", elapsed.Milliseconds())
		}
	})
}
