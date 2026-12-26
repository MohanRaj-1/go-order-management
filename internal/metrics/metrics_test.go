package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
