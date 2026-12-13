package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type tokenOptions struct{ now func() time.Time }

// TokenOption configures token issuance and verification.
type TokenOption func(*tokenOptions)

// WithTokenClock replaces the clock. A nil clock is ignored.
func WithTokenClock(now func() time.Time) TokenOption {
	return func(o *tokenOptions) {
		if now != nil {
			o.now = now
		}
	}
}

// Tokens issues and verifies HS256 JWTs. It is immutable after construction
// and safe for concurrent use with a concurrency-safe clock.
type Tokens struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

var _ Issuer = (*Tokens)(nil)
var _ Verifier = (*Tokens)(nil)

func NewTokens(secret []byte, ttl time.Duration, opts ...TokenOption) (*Tokens, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("%w: secret must be at least 32 bytes", ErrInvalidTokenConfig)
	}
	if ttl <= 0 {
		return nil, fmt.Errorf("%w: ttl must be positive", ErrInvalidTokenConfig)
	}
	cfg := tokenOptions{now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Tokens{secret: append([]byte(nil), secret...), ttl: ttl, now: cfg.now}, nil
}

func (t *Tokens) Issue(ctx context.Context, u User) (Token, error) {
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	if u.ID == "" {
		return Token{}, fmt.Errorf("%w: empty user ID", ErrInvalidToken)
	}
	now := t.now().UTC()
	expiry := jwt.NewNumericDate(now.Add(t.ttl))
	claims := jwt.RegisteredClaims{Subject: u.ID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: expiry}
	value, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.secret)
	if err != nil {
		return Token{}, fmt.Errorf("auth: sign token: %w", err)
	}
	return Token{Value: value, ExpiresAt: expiry.Time}, nil
}

func (t *Tokens) Verify(ctx context.Context, value string) (Claims, error) {
	if err := ctx.Err(); err != nil {
		return Claims{}, err
	}
	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(value, claims, func(_ *jwt.Token) (any, error) { return t.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(t.now), jwt.WithStrictDecoding())
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if !token.Valid || claims.Subject == "" || claims.ExpiresAt == nil {
		return Claims{}, ErrInvalidToken
	}
	return Claims{UserID: claims.Subject, ExpiresAt: claims.ExpiresAt.Time.UTC()}, nil
}
