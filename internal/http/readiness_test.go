package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubDBPinger struct {
	err         error
	calls       int
	hasDeadline bool
}

func (s *stubDBPinger) PingContext(ctx context.Context) error {
	s.calls++
	_, s.hasDeadline = ctx.Deadline()
	return s.err
}

type recoveringDBPinger struct {
	errors []error
	calls  int
}

type DBPingerFunc func(context.Context) error

func (f DBPingerFunc) PingContext(ctx context.Context) error {
	return f(ctx)
}

func (s *recoveringDBPinger) PingContext(ctx context.Context) error {
	err := s.errors[s.calls]
	s.calls++
	return err
}

func TestReadinessHandler_RecoversAfterDatabaseOutage(t *testing.T) {
	db := &recoveringDBPinger{
		errors: []error{
			errors.New("database unavailable"),
			nil,
		},
	}

	handler := NewReadinessHandler(db)

	tests := []struct {
		name       string
		wantStatus int
		wantBody   string
	}{
		{name: "database unavailable", wantStatus: http.StatusServiceUnavailable, wantBody: "Service Unavailable\n"},
		{name: "database recovered", wantStatus: http.StatusOK, wantBody: "READY\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/ready", nil)

			handler.ServeHTTP(recorder, request)

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			if body := recorder.Body.String(); body != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}

	if db.calls != 2 {
		t.Errorf("database ping calls = %d, want 2", db.calls)
	}
}

func TestReadinessHandler(t *testing.T) {
	const internalDetails = "internal database details"
	tests := []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{name: "database available", status: http.StatusOK, body: "READY\n"},
		{
			name:   "database unavailable",
			err:    errors.New("connection refused: " + internalDetails),
			status: http.StatusServiceUnavailable,
			body:   "Service Unavailable\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &stubDBPinger{err: tt.err}
			recorder := httptest.NewRecorder()
			NewReadinessHandler(db).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ready", nil))

			if recorder.Code != tt.status {
				t.Errorf("status = %d, want %d", recorder.Code, tt.status)
			}
			if body := recorder.Body.String(); strings.Contains(body, internalDetails) {
				t.Error("response exposed internal database details")
			} else if body != tt.body {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
			if db.calls != 1 {
				t.Errorf("database ping calls = %d, want 1", db.calls)
			}
			if !db.hasDeadline {
				t.Error("database ping context has no deadline")
			}
		})
	}
}

func TestReadinessHandler_Timeout(t *testing.T) {
	db := DBPingerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})

	handler := NewReadinessHandler(db)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/ready", nil)

	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf(
			"status = %d, want %d",
			recorder.Code,
			http.StatusServiceUnavailable,
		)
	}
}
