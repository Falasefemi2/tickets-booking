package store

import "errors"

var (
	ErrNotFound       = errors.New("store: not found")
	ErrEmailTaken     = errors.New("store: email already registered")
	ErrSessionInvalid = errors.New("store: session invalid or expired")
)
