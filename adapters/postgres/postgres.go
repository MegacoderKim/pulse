// Package postgres provides an optional PostgreSQL database/sql adapter
// powered by pgx/v5/stdlib for Pulse applications. Keeping this driver in a
// separate Go module ensures Pulse's core framework module remains 100%
// standard-library-only.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

// Open opens a shared PostgreSQL connection pool using the pgx/v5/stdlib
// driver, applies Pulse's bounded pool configuration, and verifies connectivity
// with PingContext.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("postgres: empty DSN (set DATABASE_URL)")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: open pool: %w", err)
	}
	store.ConfigurePool(db)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return db, nil
}

// OpenIncidentStore opens a shared PostgreSQL pool, wraps it in an owned
// store.SQLStore, and optionally initializes the schema and seed data.
func OpenIncidentStore(ctx context.Context, dsn string, initSchema bool) (*store.SQLStore, error) {
	db, err := Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	s := store.NewOwnedSQLStore(db)
	if initSchema {
		if err := s.Init(ctx); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("postgres: init incident schema: %w", err)
		}
	}
	return s, nil
}
