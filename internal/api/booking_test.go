package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Falasefemi2/ticket/internal/booking"
	"github.com/Falasefemi2/ticket/internal/domain"
)

type stubBooking struct {
	seatMap  domain.SeatMap
	hold     domain.Hold
	booking  domain.Booking
	bookings []domain.Booking
	total    int
	created  bool
	err      error

	gotUserID      int64
	gotScreeningID int64
	gotSeatIDs     []int64
	gotHoldID      string
	gotLimit       int
	gotOffset      int
}

func (s *stubBooking) SeatMap(_ context.Context, screeningID int64) (domain.SeatMap, error) {
	s.gotScreeningID = screeningID
	return s.seatMap, s.err
}

func (s *stubBooking) Hold(
	_ context.Context, userID, screeningID int64, seatIDs []int64,
) (domain.Hold, error) {
	s.gotUserID, s.gotScreeningID, s.gotSeatIDs = userID, screeningID, seatIDs
	return s.hold, s.err
}

func (s *stubBooking) ReleaseHold(_ context.Context, userID int64, holdID string) error {
	s.gotUserID, s.gotHoldID = userID, holdID
	return s.err
}

func (s *stubBooking) Confirm(
	_ context.Context, userID int64, holdID string,
) (domain.Booking, bool, error) {
	s.gotUserID, s.gotHoldID = userID, holdID
	return s.booking, s.created, s.err
}

func (s *stubBooking) ListBookings(
	_ context.Context, userID int64, limit, offset int,
) ([]domain.Booking, int, error) {
	s.gotUserID, s.gotLimit, s.gotOffset = userID, limit, offset
	return s.bookings, s.total, s.err
}

func (s *stubBooking) GetBooking(
	_ context.Context, userID, id int64,
) (domain.Booking, error) {
	s.gotUserID = userID
	return s.booking, s.err
}

func newBookingHandler(stub *stubBooking) *BookingHandler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewBookingHandler(stub, logger)
}

func authedRequest(method, target, body string, userID int64) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}

	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if userID > 0 {
		ctx := context.WithValue(req.Context(), authContextKey{}, AuthInfo{
			User: domain.User{ID: userID},
		})
		req = req.WithContext(ctx)
	}
	return req
}

func sampleSeatMap() domain.SeatMap {
	return domain.SeatMap{
		ScreeningID:    3,
		MovieTitle:     "The Lagos Heist",
		HallName:       "Hall A",
		CinemaName:     "Silverbird Ikeja",
		StartsAt:       time.Date(2033, 1, 1, 18, 0, 0, 0, time.UTC),
		BasePriceCents: 500000,
		Seats: []domain.ScreeningSeatView{
			{
				SeatID: 10, RowLabel: "A", SeatNumber: 1, SeatType: domain.SeatStandard,
				Status: domain.SeatAvailable, PriceCents: 500000,
			},
			{
				SeatID: 11, RowLabel: "A", SeatNumber: 2, SeatType: domain.SeatStandard,
				Status: domain.SeatSold, PriceCents: 500000,
			},
		},
	}
}

func sampleBooking() domain.Booking {
	return domain.Booking{
		ID:          42,
		Reference:   "TKT-ABCD1234",
		UserID:      7,
		ScreeningID: 3,
		Status:      domain.BookingConfirmed,
		TotalCents:  1000000,
		CreatedAt:   time.Date(2032, 12, 1, 10, 0, 0, 0, time.UTC),
		MovieTitle:  "The Lagos Heist",
		HallName:    "Hall A",
		CinemaName:  "Silverbird Ikeja",
		StartsAt:    time.Date(2033, 1, 1, 18, 0, 0, 0, time.UTC),
		Seats: []domain.BookingSeat{
			{SeatID: 10, RowLabel: "A", SeatNumber: 1, UnitPriceCents: 500000},
			{SeatID: 11, RowLabel: "A", SeatNumber: 2, UnitPriceCents: 500000},
		},
	}
}

func TestSeatMapHandler(t *testing.T) {
	stub := &stubBooking{seatMap: sampleSeatMap()}
	h := newBookingHandler(stub)

	req := authedRequest(http.MethodGet, "/v1/screenings/3/seats", "", 0)
	req.SetPathValue("id", "3")

	rec := httptest.NewRecorder()
	h.seatMap(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if stub.gotScreeningID != 3 {
		t.Errorf("screening id passed = %d, want 3", stub.gotScreeningID)
	}

	var body struct {
		Data struct {
			Screening struct {
				ID int64 `json:"id"`
			} `json:"screening"`
			Seats []struct {
				ID     int64  `json:"id"`
				Status string `json:"status"`
			} `json:"seats"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Data.Screening.ID != 3 || len(body.Data.Seats) != 2 {
		t.Fatalf("unexpected payload: %+v", body.Data)
	}
	if body.Data.Seats[1].Status != "sold" {
		t.Errorf("seat status = %q, want sold", body.Data.Seats[1].Status)
	}
}

func TestSeatMapHandlerRejectsBadID(t *testing.T) {
	h := newBookingHandler(&stubBooking{})

	req := authedRequest(http.MethodGet, "/v1/screenings/abc/seats", "", 0)
	req.SetPathValue("id", "abc")

	rec := httptest.NewRecorder()
	h.seatMap(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHoldHandler(t *testing.T) {
	stub := &stubBooking{hold: domain.Hold{
		ID:          "hold-token",
		ScreeningID: 3,
		SeatIDs:     []int64{10, 11},
		TotalCents:  1000000,
		ExpiresAt:   time.Now().Add(10 * time.Minute),
	}}
	h := newBookingHandler(stub)

	req := authedRequest(http.MethodPost, "/v1/holds",
		`{"screening_id":3,"seat_ids":[10,11]}`, 7)

	rec := httptest.NewRecorder()
	h.hold(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if stub.gotUserID != 7 || stub.gotScreeningID != 3 {
		t.Errorf("passed user/screening = %d/%d, want 7/3", stub.gotUserID, stub.gotScreeningID)
	}
	if len(stub.gotSeatIDs) != 2 {
		t.Errorf("passed %d seat ids, want 2", len(stub.gotSeatIDs))
	}

	var body struct {
		Data struct {
			ID         string `json:"id"`
			TotalCents int64  `json:"total_cents"`
			ExpiresAt  string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Data.ID != "hold-token" || body.Data.TotalCents != 1000000 {
		t.Errorf("unexpected payload: %+v", body.Data)
	}
}

func TestHoldHandlerRequiresAuth(t *testing.T) {
	h := newBookingHandler(&stubBooking{})

	rec := httptest.NewRecorder()
	h.hold(rec, authedRequest(http.MethodPost, "/v1/holds",
		`{"screening_id":3,"seat_ids":[10]}`, 0))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestHoldHandlerRejectsBadJSON(t *testing.T) {
	h := newBookingHandler(&stubBooking{})

	rec := httptest.NewRecorder()
	h.hold(rec, authedRequest(http.MethodPost, "/v1/holds", `{"screening_id":"three"}`, 7))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestBookingErrorMapping(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
		wantBody string
	}{
		{
			name:     "validation",
			err:      &booking.ValidationError{Message: "seat_ids must contain at least one seat"},
			wantCode: http.StatusBadRequest,
			wantBody: "invalid_request",
		},
		{
			name:     "seats unavailable",
			err:      booking.ErrSeatsUnavailable,
			wantCode: http.StatusConflict,
			wantBody: "seats_unavailable",
		},
		{
			name:     "hold expired",
			err:      booking.ErrHoldExpired,
			wantCode: http.StatusConflict,
			wantBody: "hold_expired",
		},
		{
			name:     "screening not bookable",
			err:      booking.ErrScreeningNotBookable,
			wantCode: http.StatusConflict,
			wantBody: "screening_not_bookable",
		},
		{
			name:     "not found",
			err:      booking.ErrNotFound,
			wantCode: http.StatusNotFound,
			wantBody: "not_found",
		},
		{
			name:     "internal",
			err:      errors.New("boom"),
			wantCode: http.StatusInternalServerError,
			wantBody: "internal_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newBookingHandler(&stubBooking{err: tc.err})

			rec := httptest.NewRecorder()
			h.hold(rec, authedRequest(http.MethodPost, "/v1/holds",
				`{"screening_id":3,"seat_ids":[10]}`, 7))

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body %s does not contain %q", rec.Body.String(), tc.wantBody)
			}
		})
	}
}

func TestConfirmHandlerStatusCodes(t *testing.T) {
	tests := []struct {
		name       string
		created    bool
		wantStatus int
	}{
		{name: "new booking", created: true, wantStatus: http.StatusCreated},
		{name: "idempotent retry", created: false, wantStatus: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubBooking{booking: sampleBooking(), created: tc.created}
			h := newBookingHandler(stub)

			rec := httptest.NewRecorder()
			h.confirm(rec, authedRequest(http.MethodPost, "/v1/bookings",
				`{"hold_id":"hold-token"}`, 7))

			if rec.Code != tc.wantStatus {
				t.Fatalf(
					"status = %d, want %d (body %s)",
					rec.Code,
					tc.wantStatus,
					rec.Body.String(),
				)
			}
			if stub.gotHoldID != "hold-token" {
				t.Errorf("passed hold id = %q", stub.gotHoldID)
			}

			var body struct {
				Data struct {
					ID        int64  `json:"id"`
					Reference string `json:"reference"`
					Seats     []struct {
						Row string `json:"row"`
					} `json:"seats"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.Data.ID != 42 || body.Data.Reference != "TKT-ABCD1234" {
				t.Errorf("unexpected payload: %+v", body.Data)
			}
			if len(body.Data.Seats) != 2 {
				t.Errorf("seats = %d, want 2", len(body.Data.Seats))
			}
		})
	}
}

func TestReleaseHoldHandler(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		h := newBookingHandler(&stubBooking{})

		req := authedRequest(http.MethodDelete, "/v1/holds/hold-token", "", 7)
		req.SetPathValue("id", "hold-token")

		rec := httptest.NewRecorder()
		h.releaseHold(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
	})

	t.Run("not found", func(t *testing.T) {
		h := newBookingHandler(&stubBooking{err: booking.ErrNotFound})

		req := authedRequest(http.MethodDelete, "/v1/holds/nope", "", 7)
		req.SetPathValue("id", "nope")

		rec := httptest.NewRecorder()
		h.releaseHold(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestListBookingsHandler(t *testing.T) {
	stub := &stubBooking{
		bookings: []domain.Booking{sampleBooking()},
		total:    1,
	}
	h := newBookingHandler(stub)

	rec := httptest.NewRecorder()
	h.list(rec, authedRequest(http.MethodGet, "/v1/bookings?limit=5&offset=2", "", 7))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if stub.gotLimit != 5 || stub.gotOffset != 2 {
		t.Errorf("page passed = %d/%d, want 5/2", stub.gotLimit, stub.gotOffset)
	}

	var body struct {
		Data []json.RawMessage `json:"data"`
		Page struct {
			Limit  int `json:"limit"`
			Offset int `json:"offset"`
			Total  int `json:"total"`
		} `json:"page"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Data) != 1 || body.Page.Total != 1 {
		t.Errorf("unexpected payload: %d items, page %+v", len(body.Data), body.Page)
	}
	if body.Page.Limit != 5 || body.Page.Offset != 2 {
		t.Errorf("page echo = %+v", body.Page)
	}
}

func TestBookingRoutesWiring(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	stub := &stubBooking{seatMap: sampleSeatMap()}

	h := NewRouter(Deps{
		Logger:  logger,
		DB:      stubPinger{},
		Auth:    NewAuthHandler(nil, logger),
		Booking: NewBookingHandler(stub, logger),
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/screenings/3/seats", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public seat map status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/holds", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated hold status = %d, want 401", rec.Code)
	}
}
