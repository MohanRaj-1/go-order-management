package metrics

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsHandler(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	m.HTTPRequestsTotal.WithLabelValues("GET", "/products", "200")

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d, want %d", rec.Code, http.StatusOK)
	}

	const want = `http_requests_total{method="GET",route="/products",status="200"} 0`
	if body := rec.Body.String(); !strings.Contains(body, want+"\n") {
		t.Errorf("expected metric line %q in response:\n%s", want, body)
	}
}

type fakeDBStatsProvider struct {
	stats sql.DBStats
}

func (f *fakeDBStatsProvider) Stats() sql.DBStats {
	return f.stats
}

func TestDatabaseMetrics(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	fakeDB := &fakeDBStatsProvider{
		stats: sql.DBStats{
			MaxOpenConnections: 25,
			OpenConnections:    12,
			InUse:              8,
			Idle:               4,
			WaitCount:          15,
			WaitDuration:       2500 * time.Millisecond,
		},
	}

	if err := m.RegisterDBStats(fakeDB); err != nil {
		t.Fatalf("RegisterDBStats() failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()

	m.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d, want %d", rec.Code, http.StatusOK)
	}

	body := rec.Body.String()

	expectedMetrics := []string{
		`db_connections_open 12`,
		`db_connections_in_use 8`,
		`db_connections_idle 4`,
		`db_connections_wait_count_total 15`,
		`db_connections_wait_duration_seconds_total 2.5`,
		`db_connections_max_open 25`,
	}

	for _, expected := range expectedMetrics {
		if !strings.Contains(body, expected+"\n") {
			t.Errorf("expected metric %q in response:\n%s", expected, body)
		}
	}
}
