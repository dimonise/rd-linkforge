package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/skskuzan/rd-linkforge/internal/auth"
)

// UserStore persists users in PostgreSQL and is safe for concurrent use.
type UserStore struct {
	pool *pgxpool.Pool
}

var _ auth.UserStore = (*UserStore)(nil)

func NewUserStore(pool *pgxpool.Pool) *UserStore {
	return &UserStore{pool: pool}
}

func (s *UserStore) Create(
	ctx context.Context,
	u auth.User,
) (auth.User, error) {
	const query = `
		INSERT INTO users (email, password_hash)
		VALUES ($1, $2)
		RETURNING id::text, created_at
	`

	err := s.pool.QueryRow(
		ctx,
		query,
		u.Email,
		u.PasswordHash,
	).Scan(&u.ID, &u.CreatedAt)

	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) &&
			pgErr.Code == "23505" &&
			pgErr.ConstraintName == "users_email_key" {
			return auth.User{}, fmt.Errorf(
				"create user: %w", auth.ErrEmailTaken,
			)
		}

		return auth.User{}, fmt.Errorf("create user: %w", err)
	}

	u.CreatedAt = u.CreatedAt.UTC()

	return u, nil
}

func (s *UserStore) ByEmail(
	ctx context.Context,
	email string,
) (auth.User, error) {
	const query = `
		SELECT id::text, email, password_hash, created_at
		FROM users
		WHERE lower(email) = lower($1)
	`

	var u auth.User

	err := s.pool.QueryRow(ctx, query, email).Scan(
		&u.ID,
		&u.Email,
		&u.PasswordHash,
		&u.CreatedAt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return auth.User{}, fmt.Errorf(
			"find user: %w", auth.ErrUserNotFound,
		)
	}

	if err != nil {
		return auth.User{}, fmt.Errorf("find user: %w", err)
	}

	u.CreatedAt = u.CreatedAt.UTC()

	return u, nil
}
