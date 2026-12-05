package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Falasefemi2/ticket/internal/booking"
	"github.com/Falasefemi2/ticket/internal/domain"
	"github.com/Falasefemi2/ticket/internal/platform/httpx"
)

type BookingService interface {
	SeatMap(ctx context.Context, screeningID int64) (domain.SeatMap, error)
	Hold(ctx context.Context, userID, screeningID int64, seatIDs []int64) (domain.Hold, error)
	ReleaseHold(ctx context.Context, userID int64, holdID string) error
	Confirm(ctx context.Context, userID int64, holdID string) (domain.Booking, bool, error)
	ListBookings(
		ctx context.Context,
		userID int64,
		limit, offset int,
	) ([]domain.Booking, int, error)
	GetBooking(ctx context.Context, userID, id int64) (domain.Booking, error)
}

type BookingHandler struct {
	svc    BookingService
	logger *slog.Logger
}

func NewBookingHandler(svc BookingService, logger *slog.Logger) *BookingHandler {
	return &BookingHandler{svc: svc, logger: logger}
}

type screeningRefDTO struct {
	ID             int64     `json:"id"`
	MovieTitle     string    `json:"movie_title"`
	HallName       string    `json:"hall_name"`
	CinemaName     string    `json:"cinema_name"`
	StartsAt       time.Time `json:"starts_at"`
	BasePriceCents int64     `json:"base_price_cents"`
}

type seatDTO struct {
	ID         int64  `json:"id"`
	Row        string `json:"row"`
	Number     int    `json:"number"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	PriceCents int64  `json:"price_cents"`
}

type seatMapDTO struct {
	Screening screeningRefDTO `json:"screening"`
	Seats     []seatDTO       `json:"seats"`
}

type holdDTO struct {
	ID          string    `json:"id"`
	ScreeningID int64     `json:"screening_id"`
	SeatIDs     []int64   `json:"seat_ids"`
	TotalCents  int64     `json:"total_cents"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type bookingSeatDTO struct {
	ID         int64  `json:"id"`
	Row        string `json:"row"`
	Number     int    `json:"number"`
	PriceCents int64  `json:"price_cents"`
}

type bookingDTO struct {
	ID          int64            `json:"id"`
	Reference   string           `json:"reference"`
	Status      string           `json:"status"`
	ScreeningID int64            `json:"screening_id"`
	MovieTitle  string           `json:"movie_title"`
	HallName    string           `json:"hall_name"`
	CinemaName  string           `json:"cinema_name"`
	StartsAt    time.Time        `json:"starts_at"`
	TotalCents  int64            `json:"total_cents"`
	Seats       []bookingSeatDTO `json:"seats"`
	CreatedAt   time.Time        `json:"created_at"`
	CancelledAt *time.Time       `json:"cancelled_at,omitempty"`
}

func (h *BookingHandler) seatMap(w http.ResponseWriter, r *http.Request) {
	screeningID, err := parsePathID(r, "id", "screening id")
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	seatMap, err := h.svc.SeatMap(r.Context(), screeningID)
	if err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	dto := seatMapDTO{
		Screening: screeningRefDTO{
			ID:             seatMap.ScreeningID,
			MovieTitle:     seatMap.MovieTitle,
			HallName:       seatMap.HallName,
			CinemaName:     seatMap.CinemaName,
			StartsAt:       seatMap.StartsAt.UTC(),
			BasePriceCents: seatMap.BasePriceCents,
		},
		Seats: make([]seatDTO, 0, len(seatMap.Seats)),
	}
	for _, seat := range seatMap.Seats {
		dto.Seats = append(dto.Seats, seatDTO{
			ID:         seat.SeatID,
			Row:        seat.RowLabel,
			Number:     seat.SeatNumber,
			Type:       string(seat.SeatType),
			Status:     string(seat.Status),
			PriceCents: seat.PriceCents,
		})
	}

	httpx.WriteJSON(w, http.StatusOK, itemResponse[seatMapDTO]{Data: dto})
}

func (h *BookingHandler) hold(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	var req struct {
		ScreeningID int64   `json:"screening_id"`
		SeatIDs     []int64 `json:"seat_ids"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	hold, err := h.svc.Hold(r.Context(), info.User.ID, req.ScreeningID, req.SeatIDs)
	if err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, itemResponse[holdDTO]{Data: newHoldDTO(hold)})
}

func (h *BookingHandler) releaseHold(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	holdID := r.PathValue("id")
	if holdID == "" {
		writeBadRequest(w, errors.New("hold id is required"))
		return
	}

	if err := h.svc.ReleaseHold(r.Context(), info.User.ID, holdID); err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *BookingHandler) confirm(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	var req struct {
		HoldID string `json:"hold_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	booked, created, err := h.svc.Confirm(r.Context(), info.User.ID, req.HoldID)
	if err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, itemResponse[bookingDTO]{Data: newBookingDTO(booked)})
}

func (h *BookingHandler) list(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	page, err := parsePage(r)
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	bookings, total, err := h.svc.ListBookings(
		r.Context(), info.User.ID, page.Limit, page.Offset,
	)
	if err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	data := make([]bookingDTO, 0, len(bookings))
	for _, b := range bookings {
		data = append(data, newBookingDTO(b))
	}
	writeList(w, data, page, total)
}

func (h *BookingHandler) get(w http.ResponseWriter, r *http.Request) {
	info, ok := AuthFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}

	bookingID, err := parsePathID(r, "id", "booking id")
	if err != nil {
		writeBadRequest(w, err)
		return
	}

	booked, err := h.svc.GetBooking(r.Context(), info.User.ID, bookingID)
	if err != nil {
		h.writeBookingError(w, r, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, itemResponse[bookingDTO]{Data: newBookingDTO(booked)})
}

func newHoldDTO(h domain.Hold) holdDTO {
	return holdDTO{
		ID:          h.ID,
		ScreeningID: h.ScreeningID,
		SeatIDs:     h.SeatIDs,
		TotalCents:  h.TotalCents,
		ExpiresAt:   h.ExpiresAt.UTC(),
	}
}

func newBookingDTO(b domain.Booking) bookingDTO {
	dto := bookingDTO{
		ID:          b.ID,
		Reference:   b.Reference,
		Status:      string(b.Status),
		ScreeningID: b.ScreeningID,
		MovieTitle:  b.MovieTitle,
		HallName:    b.HallName,
		CinemaName:  b.CinemaName,
		StartsAt:    b.StartsAt.UTC(),
		TotalCents:  b.TotalCents,
		Seats:       make([]bookingSeatDTO, 0, len(b.Seats)),
		CreatedAt:   b.CreatedAt.UTC(),
	}
	if b.CancelledAt != nil {
		t := b.CancelledAt.UTC()
		dto.CancelledAt = &t
	}
	for _, seat := range b.Seats {
		dto.Seats = append(dto.Seats, bookingSeatDTO{
			ID:         seat.SeatID,
			Row:        seat.RowLabel,
			Number:     seat.SeatNumber,
			PriceCents: seat.UnitPriceCents,
		})
	}
	return dto
}

func parsePathID(r *http.Request, name, label string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New(label + " must be a positive integer")
	}
	return id, nil
}

func (h *BookingHandler) writeBookingError(w http.ResponseWriter, r *http.Request, err error) {
	var validation *booking.ValidationError

	switch {
	case errors.As(err, &validation):
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request", validation.Error())

	case errors.Is(err, booking.ErrSeatsUnavailable):
		httpx.WriteError(
			w,
			http.StatusConflict,
			"seats_unavailable",
			"one or more of the requested seats are no longer available",
		)

	case errors.Is(err, booking.ErrHoldExpired):
		httpx.WriteError(
			w,
			http.StatusConflict,
			"hold_expired",
			"this hold has expired or has already been used",
		)

	case errors.Is(err, booking.ErrScreeningNotBookable):
		httpx.WriteError(
			w,
			http.StatusConflict,
			"screening_not_bookable",
			"this screening is no longer open for booking",
		)

	case errors.Is(err, booking.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "resource not found")

	default:
		h.logger.ErrorContext(r.Context(), "booking request failed",
			slog.Any("error", err),
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
		)
		httpx.WriteError(
			w,
			http.StatusInternalServerError,
			"internal_error",
			"internal server error",
		)
	}
}
