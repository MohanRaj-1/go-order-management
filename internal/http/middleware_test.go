package httpapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MohanRaj-1/go-order-management/internal/logger"
)

func TestRequestLoggingMiddleware(t *testing.T) {
	tests := []struct {
		name   string
		status int
		level  slog.Level
		body   string
	}{
		{name: "success", status: http.StatusOK, level: slog.LevelInfo},
		{name: "bad request", status: http.StatusBadRequest, level: slog.LevelInfo},
		{name: "internal server error", status: http.StatusInternalServerError, level: slog.LevelError},
		{name: "implicit success", status: http.StatusOK, level: slog.LevelInfo, body: "ok"},
		{name: "no response written", status: http.StatusOK, level: slog.LevelInfo},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.body != "" {
					if _, err := w.Write([]byte(tt.body)); err != nil {
						t.Fatalf("write response body: %v", err)
					}
					return
				}
				if tt.name == "no response written" {
					return
				}
				w.WriteHeader(tt.status)
			})
			handler := RequestIDMiddleware(RequestLoggingMiddleware(logger.New(&logs, slog.LevelInfo), next))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

			var entry struct {
				Level     string `json:"level"`
				Status    int    `json:"status"`
				RequestID string `json:"request_id"`
				Method    string `json:"method"`
				Path      string `json:"path"`
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatalf("decode request log: %v", err)
			}
			if entry.Level != tt.level.String() || entry.Status != tt.status {
				t.Errorf("log level and status = %s %d, want %s %d", entry.Level, entry.Status, tt.level, tt.status)
			}
			if entry.Method != http.MethodGet {
				t.Errorf("log method = %q, want %q", entry.Method, http.MethodGet)
			}

			if entry.Path != "/" {
				t.Errorf("log path = %q, want %q", entry.Path, "/")
			}
			response := recorder.Result()
			if response.StatusCode != tt.status {
				t.Errorf("response status = %d, want %d", response.StatusCode, tt.status)
			}
			if responseID := response.Header.Get("X-Request-ID"); responseID == "" || entry.RequestID != responseID {
				t.Errorf("log request ID = %q, want a non-empty response request ID matching %q", entry.RequestID, responseID)
			}
		})
	}
}

func TestRequestIDMiddleware_ResponseHeader(t *testing.T) {
	handler := RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	id := recorder.Result().Header.Get("X-Request-ID")
	if len(id) != 32 {
		t.Fatalf("response request ID = %q, want 32 characters", id)
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Errorf("response request ID = %q, want hexadecimal: %v", id, err)
	}
}

func TestRequestIDMiddleware_ContextMatchesResponseHeader(t *testing.T) {
	var contextID string
	var found bool
	handler := RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contextID, found = RequestIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if !found || contextID == "" {
		t.Fatal("downstream handler did not receive a request ID in its context")
	}
	if responseID := recorder.Result().Header.Get("X-Request-ID"); contextID != responseID {
		t.Errorf("context request ID = %q, want response request ID %q", contextID, responseID)
	}
}

func TestRequestIDMiddleware_GeneratesDistinctIDsDespiteClientHeader(t *testing.T) {
	handler := RequestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	const clientID = "0123456789abcdef0123456789abcdef"
	var ids [2]string
	for i := range ids {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("X-Request-ID", clientID)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)

		ids[i] = recorder.Result().Header.Get("X-Request-ID")
		if ids[i] == "" || ids[i] == clientID {
			t.Errorf("response %d request ID = %q, want a server-generated ID", i+1, ids[i])
		}
	}
	if ids[0] == ids[1] {
		t.Errorf("both responses used request ID %q, want distinct IDs", ids[0])
	}
}
