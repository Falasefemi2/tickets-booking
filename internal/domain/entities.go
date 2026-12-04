// Package domain holds the application's entities as plain Go values.
//
// Deliberately free of SQL, HTTP and validation tags: the same types are used
// by stores, services and (later) JSON encoding, so they must not be shaped by
// any one of those layers.
package domain

import "time"

// Role is a user's authorisation level.
type Role string

const (
	RoleCustomer Role = "customer"
	RoleAdmin    Role = "admin"
)

// SeatType describes the physical kind of seat.
type SeatType string

const (
	SeatStandard   SeatType = "standard"
	SeatPremium    SeatType = "premium"
	SeatAccessible SeatType = "accessible"
)

// ScreeningStatus controls whether a screening sells tickets.
type ScreeningStatus string

const (
	ScreeningScheduled ScreeningStatus = "scheduled"
	ScreeningCancelled ScreeningStatus = "cancelled"
)

type User struct {
	ID           int64
	Email        string
	PasswordHash string
	FullName     string
	Role         Role
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Cinema struct {
	ID        int64
	Name      string
	City      string
	Timezone  string
	CreatedAt time.Time
}

type Hall struct {
	ID        int64
	CinemaID  int64
	Name      string
	CreatedAt time.Time
}

type Seat struct {
	ID         int64
	HallID     int64
	RowLabel   string
	SeatNumber int
	SeatType   SeatType
}

type Movie struct {
	ID              int64
	Title           string
	DurationMinutes int
	Certificate     string
	Synopsis        string
	CreatedAt       time.Time
}

type Screening struct {
	ID             int64
	MovieID        int64
	HallID         int64
	StartsAt       time.Time
	EndsAt         time.Time
	BasePriceCents int64
	Status         ScreeningStatus
	CreatedAt      time.Time
}

// ScreeningSeat is one sellable unit: a seat offered by a screening.
type ScreeningSeat struct {
	ScreeningID int64
	SeatID      int64
	HallID      int64
}
