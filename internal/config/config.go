package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPAddr   = ":8080"
	defaultLogLevel   = "info"
	defaultLogFile    = "logs/app.log"
	defaultSessionTTL = 168 * time.Hour // 7 days
	defaultHoldTTL    = 10 * time.Minute
)

type Config struct {
	HTTPAddr        string
	DB              DBConfig
	ShutdownTimeout time.Duration
	SessionTTL      time.Duration
	HoldTTL         time.Duration
	LogLevel        slog.Level
	LogFile         string
}

type DBConfig struct {
	URL              string
	TestURL          string
	MaxConns         int32
	MinConns         int32
	MaxConnLifetime  time.Duration
	MaxConnIdleTime  time.Duration
	StatementTimeout time.Duration
	LockTimeout      time.Duration
	IdleInTxTimeout  time.Duration
}

func Load() (Config, error) {
	var errs []error
	httpAddr := strings.TrimSpace(os.Getenv("HTTP_ADDR"))
	if httpAddr == "" {
		httpAddr = defaultHTTPAddr
	}
	levelRaw := strings.TrimSpace(os.Getenv("LOG_LEVEL"))
	if levelRaw == "" {
		levelRaw = defaultLogLevel
	}
	level, err := ParseLogLevel(levelRaw)
	if err != nil {
		errs = append(errs, err)
	}
	db := DBConfig{
		URL:     requiredString("DATABASE_URL", &errs),
		TestURL: strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")),
	}
	var ok bool
	db.MaxConns, ok = int32Env("DB_MAX_CONNS", &errs)
	if ok && db.MaxConns <= 0 {
		errs = append(
			errs,
			fmt.Errorf("DB_MAX_CONNS must be greater than zero, got %d", db.MaxConns),
		)
	}
	db.MinConns, ok = int32Env("DB_MIN_CONNS", &errs)
	if ok && db.MinConns < 0 {
		errs = append(errs, fmt.Errorf("DB_MIN_CONNS must not be negative, got %d", db.MinConns))
	}
	if db.MaxConns > 0 && db.MinConns > db.MaxConns {
		errs = append(errs, fmt.Errorf(
			"DB_MIN_CONNS (%d) must not exceed DB_MAX_CONNS (%d)", db.MinConns, db.MaxConns))
	}
	db.MaxConnLifetime, _ = durationEnv("DB_MAX_CONN_LIFETIME", &errs)
	db.MaxConnIdleTime, _ = durationEnv("DB_MAX_CONN_IDLE_TIME", &errs)
	db.StatementTimeout, _ = durationEnv("DB_STATEMENT_TIMEOUT", &errs)
	db.LockTimeout, _ = durationEnv("DB_LOCK_TIMEOUT", &errs)
	db.IdleInTxTimeout, _ = durationEnv("DB_IDLE_IN_TX_TIMEOUT", &errs)
	shutdownTimeout, _ := durationEnv("SHUTDOWN_TIMEOUT", &errs)

	// Optional: a sensible session lifetime is a default, not a secret.
	sessionTTL := defaultSessionTTL
	if raw := strings.TrimSpace(os.Getenv("SESSION_TTL")); raw != "" {
		d, err := time.ParseDuration(raw)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf(
				"SESSION_TTL must be a duration such as 24h or 168h, got %q", raw))
		case d <= 0:
			errs = append(errs, fmt.Errorf(
				"SESSION_TTL must be greater than zero, got %q", raw))
		default:
			sessionTTL = d
		}
	}

	// How long a customer may sit on an unpaid hold before it is released.
	// Too long blocks seats that someone else would have bought; too short
	// interrupts a checkout.
	holdTTL := defaultHoldTTL
	if raw := strings.TrimSpace(os.Getenv("HOLD_TTL")); raw != "" {
		d, err := time.ParseDuration(raw)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf(
				"HOLD_TTL must be a duration such as 10m or 15m, got %q", raw))
		case d <= 0:
			errs = append(errs, fmt.Errorf(
				"HOLD_TTL must be greater than zero, got %q", raw))
		default:
			holdTTL = d
		}
	}

	cfg := Config{
		HTTPAddr:        httpAddr,
		DB:              db,
		ShutdownTimeout: shutdownTimeout,
		SessionTTL:      sessionTTL,
		HoldTTL:         holdTTL,
		LogLevel:        level,
		LogFile:         stringEnv("LOG_FILE", defaultLogFile),
	}
	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration:\n%w", errors.Join(errs...))
	}
	return cfg, nil
}

func stringEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func ParseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf(
			"LOG_LEVEL must be one of debug, info, warn, error; got %q",
			s,
		)
	}
}

func requiredString(key string, errs *[]error) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		*errs = append(*errs, fmt.Errorf("%s is required", key))
	}
	return v
}

func int32Env(key string, errs *[]error) (int32, bool) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		*errs = append(*errs, fmt.Errorf("%s is required", key))
		return 0, false
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be an integer, got %q", key, raw))
		return 0, false
	}
	return int32(n), true
}

func durationEnv(key string, errs *[]error) (time.Duration, bool) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		*errs = append(*errs, fmt.Errorf("%s is required", key))
		return 0, false
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		*errs = append(*errs, fmt.Errorf(
			"%s must be a duration such as 5s or 30m, got %q", key, raw))
		return 0, false
	}
	if d <= 0 {
		*errs = append(*errs, fmt.Errorf(
			"%s must be greater than zero, got %q (zero disables the guard)", key, raw))
		return 0, false
	}
	return d, true
}
