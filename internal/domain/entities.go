package domain

import "time"

type Role string

const (
	RoleCustomer Role = "customer"
	RoleAdmin    Role = "admin"
)

type SeatType string

const (
	SeatStandard   SeatType = "standard"
	SeatPremium    SeatType = "premium"
	SeatAccessible SeatType = "accessible"
)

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

type ScreeningSeat struct {
	ScreeningID int64
	SeatID      int64
	HallID      int64
}

type ScreeningView struct {
	Screening

	MovieTitle           string
	MovieDurationMinutes int
	MovieCertificate     string

	HallName string

	CinemaID       int64
	CinemaName     string
	CinemaCity     string
	CinemaTimezone string

	SeatsTotal int64
}

type ScreeningFilter struct {
	CinemaID *int64
	HallID   *int64
	MovieID  *int64
	From     *time.Time
	To       *time.Time
	Status   *ScreeningStatus
}
