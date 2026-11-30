package postgres

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Migrate creates missing tables and indexes and can be run repeatedly.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(
		ctx,
		schema,
		pgx.QueryExecModeSimpleProtocol,
	); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}

	return nil
}
