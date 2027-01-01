package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MohanRaj-1/go-order-management/internal/metrics"
)

func TestMetricsMiddleware_RequestCounter(t *testing.T) {
	tests := []struct {
		name   string
		method string
		status int
	}{
		{name: "GET 200", method: http.MethodGet, status: http.StatusOK},
		{name: "POST 201", method: http.MethodPost, status: http.StatusCreated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := metrics.New()
			if err != nil {
				t.Fatalf("create metrics: %v", err)
			}

			const route = "/products/{id}"
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			})
			mux := metricsTestMux(tt.method+" "+route, next)
			handler := MetricsMiddleware(m, mux)
			request := httptest.NewRequest(tt.method, "/products/42", nil)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)

			if recorder.Code != tt.status {
				t.Fatalf("response status = %d, want %d", recorder.Code, tt.status)
			}
			metricsRecorder := httptest.NewRecorder()
			m.Handler().ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			want := fmt.Sprintf(`http_requests_total{method=%q,route=%q,status=%q} 1`, tt.method, route, fmt.Sprint(tt.status))
			if !strings.Contains(metricsRecorder.Body.String(), want+"\n") {
				t.Errorf("metrics response does not contain %q:\n%s", want, metricsRecorder.Body.String())
			}
		})
	}
}

func TestMetricsMiddleware_DefaultStatusOK(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	const route = "/products/{id}"
	var writeErr error
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, writeErr = w.Write([]byte("Hello"))
	})
	mux := metricsTestMux("GET "+route, next)
	handler := MetricsMiddleware(m, mux)
	request := httptest.NewRequest(http.MethodGet, "/products/42", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if writeErr != nil {
		t.Fatalf("write response body: %v", writeErr)
	}

	if recorder.Code != http.StatusOK {
		t.Fatalf("response status = %d, want %d", recorder.Code, http.StatusOK)
	}

	metricsRecorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	const want = `http_requests_total{method="GET",route="/products/{id}",status="200"} 1`
	if !strings.Contains(metricsRecorder.Body.String(), want+"\n") {
		t.Errorf("metrics response does not contain %q:\n%s", want, metricsRecorder.Body.String())
	}
}

func TestMetricsMiddleware_InternalServerError(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	const route = "/products/{id}"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	})
	mux := metricsTestMux("GET "+route, next)
	handler := MetricsMiddleware(m, mux)
	request := httptest.NewRequest(http.MethodGet, "/products/42", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("response status = %d, want %d", recorder.Code, http.StatusInternalServerError)
	}

	metricsRecorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	const want = `http_requests_total{method="GET",route="/products/{id}",status="500"} 1`
	if !strings.Contains(metricsRecorder.Body.String(), want+"\n") {
		t.Errorf("metrics response does not contain %q:\n%s", want, metricsRecorder.Body.String())
	}
}

func TestMetricsMiddleware_UnmatchedRoute(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux := metricsTestMux("", next)
	handler := MetricsMiddleware(m, mux)
	request := httptest.NewRequest(http.MethodGet, "/missing", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("response status = %d, want %d", recorder.Code, http.StatusNotFound)
	}

	metricsRecorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	const want = `http_requests_total{method="GET",route="unmatched",status="404"} 1`
	if !strings.Contains(metricsRecorder.Body.String(), want+"\n") {
		t.Errorf("metrics response does not contain %q:\n%s", want, metricsRecorder.Body.String())
	}
}

func TestMetricsMiddleware_InFlightGauge(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	assertGauge := func(want string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		m.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		const metric = "http_requests_in_flight "
		if !strings.Contains(recorder.Body.String(), metric+want+"\n") {
			t.Errorf("metrics response does not contain gauge %s%s:\n%s", metric, want, recorder.Body.String())
		}
	}

	assertGauge("0")
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		assertGauge("1")
		w.WriteHeader(http.StatusNoContent)
	})
	mux := metricsTestMux("GET /products/{id}", next)
	handler := MetricsMiddleware(m, mux)
	request := httptest.NewRequest(http.MethodGet, "/products/42", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	assertGauge("0")
}

func TestMetricsMiddleware_RequestDuration(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	const route = "/products/{id}"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux := metricsTestMux("GET "+route, next)
	handler := MetricsMiddleware(m, mux)
	request := httptest.NewRequest(http.MethodGet, "/products/42", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	metricsRecorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(metricsRecorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	const want = `http_request_duration_seconds_count{method="GET",route="/products/{id}"} 1`
	if !strings.Contains(metricsRecorder.Body.String(), want+"\n") {
		t.Errorf("metrics response does not contain %q:\n%s", want, metricsRecorder.Body.String())
	}
}

func TestMetricsMiddleware_MetricsEndpointExcluded(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())
	handler := MetricsMiddleware(m, mux)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("response status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "http_requests_in_flight ") {
		t.Errorf("metrics response does not contain Prometheus exposition:\n%s", recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "http_requests_total{") {
		t.Errorf("metrics scrape was recorded as an application request:\n%s", recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "http_requests_in_flight 0\n") {
		t.Errorf("in-flight gauge is not zero after scrape:\n%s", recorder.Body.String())
	}
}

func metricsTestMux(pattern string, handler http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	if pattern != "" {
		mux.Handle(pattern, handler)
	}
	return mux
}
