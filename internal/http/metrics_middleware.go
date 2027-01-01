package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/metrics"
)

const unmatchedRoute = "unmatched"

func MetricsMiddleware(m *metrics.Metrics, mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/metrics" {
			mux.ServeHTTP(w, r)
			return
		}

		m.HTTPRequestsInFlight.Inc()
		defer m.HTTPRequestsInFlight.Dec()

		start := time.Now()
		_, pattern := mux.Handler(r)
		route := pattern
		if _, pathPattern, ok := strings.Cut(route, " "); ok {
			route = pathPattern
		}
		if route == "" {
			route = unmatchedRoute
		}

		recorder := newStatusRecorder(w)
		mux.ServeHTTP(recorder, r)

		duration := time.Since(start)
		status := strconv.Itoa(recorder.status)
		m.HTTPRequestsTotal.WithLabelValues(r.Method, route, status).Inc()
		m.HTTPRequestDuration.WithLabelValues(r.Method, route).Observe(duration.Seconds())
	})
}
