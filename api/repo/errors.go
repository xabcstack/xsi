package repo

import "errors"

var (
	ErrUserNotFound      = errors.New("user not found")
	ErrUserInactive      = errors.New("user inactive")
	ErrSecretKeyMismatch = errors.New("secret key mismatch")
)
