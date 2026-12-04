package httpx

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSON(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        any
		wantBody    string
		wantContent string
	}{
		{
			name:        "normal response",
			status:      http.StatusOK,
			body:        map[string]string{"status": "ok"},
			wantBody:    `{"status":"ok"}` + "\n",
			wantContent: "application/json; charset=utf-8",
		},
		{
			name:        "no content writes nothing",
			status:      http.StatusNoContent,
			body:        nil,
			wantBody:    "",
			wantContent: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			WriteJSON(rec, tc.status, tc.body)

			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
			if got := rec.Body.String(); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
			if got := rec.Header().Get("Content-Type"); got != tc.wantContent {
				t.Errorf("content type = %q, want %q", got, tc.wantContent)
			}
		})
	}
}

func TestWriteErrorShape(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusConflict, "seat_unavailable", "seat A5 is no longer available")

	var got Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}

	if got.Error.Code != "seat_unavailable" {
		t.Errorf("code = %q, want seat_unavailable", got.Error.Code)
	}
	if !strings.Contains(got.Error.Message, "A5") {
		t.Errorf("message = %q, want it to mention A5", got.Error.Message)
	}
}

func TestRecovererTurnsPanicInto500(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}), RequestID(), Recoverer(logger))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "internal_error") {
		t.Errorf("body = %q, want internal_error code", rec.Body.String())
	}
}

func TestRequestIDIsSetAndReused(t *testing.T) {
	tests := []struct {
		name       string
		incoming   string
		wantSameID bool
	}{
		{name: "generates when absent", incoming: "", wantSameID: false},
		{name: "reuses a valid id", incoming: "abc12345", wantSameID: true},
		{name: "replaces an invalid id", incoming: "bad id!", wantSameID: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = RequestIDFrom(r.Context())
			}), RequestID())

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.incoming != "" {
				req.Header.Set(requestIDHeader, tc.incoming)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if seen == "" {
				t.Fatal("request id missing from context")
			}
			if tc.wantSameID && seen != tc.incoming {
				t.Errorf("request id = %q, want %q", seen, tc.incoming)
			}
			if !tc.wantSameID && seen == tc.incoming {
				t.Errorf("request id = %q, want a generated value", seen)
			}
			if rec.Header().Get(requestIDHeader) != seen {
				t.Errorf("response header = %q, want %q", rec.Header().Get(requestIDHeader), seen)
			}
		})
	}
}
