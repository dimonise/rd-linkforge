package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	defaultBcryptCost = 12
	dummyPasswordHash = "$2b$12$abcdefghijklmnopqrstuui2ExljKvqvuu7f0a6fRpZAHoz.skKM6"
)

type serviceOptions struct{ cost int }

// ServiceOption configures the account service.
type ServiceOption func(*serviceOptions)

// WithBcryptCost sets the hash cost. Invalid costs are ignored.
func WithBcryptCost(cost int) ServiceOption {
	return func(o *serviceOptions) {
		if cost >= bcrypt.MinCost && cost <= bcrypt.MaxCost {
			o.cost = cost
		}
	}
}

// Service manages accounts. It is safe for concurrent use when its store and
// issuer are safe for concurrent use.
type Service struct {
	users     UserStore
	issuer    Issuer
	cost      int
	dummyHash []byte
}

func NewService(users UserStore, issuer Issuer, opts ...ServiceOption) *Service {
	cfg := serviceOptions{cost: defaultBcryptCost}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	dummy := []byte(dummyPasswordHash)
	if cfg.cost != defaultBcryptCost {
		// Prepare a fixed dummy hash at the configured cost once, not per login.
		if hash, err := bcrypt.GenerateFromPassword([]byte("linkforge-dummy-password"), cfg.cost); err == nil {
			dummy = hash
		}
	}
	return &Service{users: users, issuer: issuer, cost: cfg.cost, dummyHash: dummy}
}

func (s *Service) Register(ctx context.Context, c Credentials) (User, error) {
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	email := strings.TrimSpace(c.Email)
	addr, err := mail.ParseAddress(email)
	if len(email) > 254 || err != nil || addr.Address != email || addr.Name != "" {
		return User{}, ErrInvalidEmail
	}
	if len(c.Password) < 8 || len(c.Password) > 72 {
		return User{}, ErrInvalidPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), s.cost)
	if err != nil {
		return User{}, fmt.Errorf("auth: hash password: %w", err)
	}
	user, err := s.users.Create(ctx, User{Email: email, PasswordHash: string(hash)})
	if err != nil {
		return User{}, fmt.Errorf("auth: create user: %w", err)
	}
	user.PasswordHash = ""
	return user, nil
}

func (s *Service) Login(ctx context.Context, c Credentials) (Token, error) {
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	user, err := s.users.ByEmail(ctx, strings.TrimSpace(c.Email))
	if errors.Is(err, ErrUserNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(c.Password))
		return Token{}, ErrInvalidCredentials
	}
	if err != nil {
		return Token{}, fmt.Errorf("auth: find user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(c.Password)) != nil {
		return Token{}, ErrInvalidCredentials
	}
	user.PasswordHash = ""
	return s.issuer.Issue(ctx, user)
}
