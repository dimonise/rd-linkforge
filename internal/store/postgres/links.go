// Package postgres implements PostgreSQL-backed persistence.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/skskuzan/rd-linkforge/internal/link"
)

// LinkStore persists links in PostgreSQL and is safe for concurrent use.
type LinkStore struct {
	pool *pgxpool.Pool
}

var _ link.Store = (*LinkStore)(nil)

func NewLinkStore(pool *pgxpool.Pool) *LinkStore {
	return &LinkStore{pool: pool}
}

func (s *LinkStore) Create(
	ctx context.Context,
	l link.Link,
) (link.Link, error) {
	const query = `
		INSERT INTO links (
			code, target_url, owner_id, expires_at, created_at
		)
		VALUES ($1, $2, $3, $4, COALESCE($5::timestamptz, now()))
		RETURNING id, code, target_url, owner_id, expires_at, created_at
	`

	created, err := scanLink(s.pool.QueryRow(
		ctx,
		query,
		l.Code,
		l.Target,
		l.OwnerID,
		nullableTime(l.ExpiresAt),
		nullableTime(l.CreatedAt),
	))
	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) &&
			pgErr.Code == "23505" &&
			pgErr.ConstraintName == "links_code_key" {
			return link.Link{}, fmt.Errorf(
				"create link: %w", link.ErrAliasTaken,
			)
		}

		return link.Link{}, fmt.Errorf("create link: %w", err)
	}

	return created, nil
}

func (s *LinkStore) ByCode(
	ctx context.Context,
	code string,
) (link.Link, error) {
	const query = `
		SELECT id, code, target_url, owner_id, expires_at, created_at
		FROM links
		WHERE code = $1
	`

	l, err := scanLink(s.pool.QueryRow(ctx, query, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return link.Link{}, fmt.Errorf(
			"find link: %w", link.ErrNotFound,
		)
	}

	if err != nil {
		return link.Link{}, fmt.Errorf("find link: %w", err)
	}

	return l, nil
}

func (s *LinkStore) ListByOwner(
	ctx context.Context,
	ownerID string,
	page link.Page,
) ([]link.Link, error) {
	page = page.Normalize()

	afterID, err := page.AfterID()
	if err != nil {
		return nil, err
	}

	const query = `
		SELECT id, code, target_url, owner_id, expires_at, created_at
		FROM links
		WHERE owner_id = $1 AND id > $2
		ORDER BY id ASC
		LIMIT $3
	`

	rows, err := s.pool.Query(
		ctx,
		query,
		ownerID,
		int64(min(afterID, uint64(math.MaxInt64))),
		page.Limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	defer rows.Close()

	result := make([]link.Link, 0, page.Limit)

	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("scan link: %w", err)
		}

		result = append(result, l)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read links: %w", err)
	}

	return result, nil
}

func (s *LinkStore) Delete(
	ctx context.Context,
	id uint64,
) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("delete link: %w", err)
	}

	if id > math.MaxInt64 {
		return fmt.Errorf("delete link: %w", link.ErrNotFound)
	}

	const query = `DELETE FROM links WHERE id = $1`

	tag, err := s.pool.Exec(ctx, query, int64(id))
	if err != nil {
		return fmt.Errorf("delete link: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return fmt.Errorf("delete link: %w", link.ErrNotFound)
	}

	return nil
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}

	return t.UTC()
}

func scanLink(row interface{ Scan(...any) error }) (link.Link, error) {
	var (
		l         link.Link
		id        int64
		expiresAt *time.Time
	)

	if err := row.Scan(
		&id,
		&l.Code,
		&l.Target,
		&l.OwnerID,
		&expiresAt,
		&l.CreatedAt,
	); err != nil {
		return link.Link{}, err
	}

	l.ID = uint64(id)
	l.CreatedAt = l.CreatedAt.UTC()

	if expiresAt != nil {
		l.ExpiresAt = expiresAt.UTC()
	}

	return l, nil
}
