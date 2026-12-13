// Package auth holds the identity model and the contracts for issuing and
// verifying access tokens.
package auth

import "time"

// User is an account that owns links. Its password hash is never serialised
// onto a transport.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

// Credentials contains the email and password for registration or login.
type Credentials struct {
	Email    string
	Password string
}

// Claims is what a verified token asserts.
type Claims struct {
	UserID    string
	ExpiresAt time.Time
}

// Token is an issued access token and its expiry.
type Token struct {
	Value     string
	ExpiresAt time.Time
}
