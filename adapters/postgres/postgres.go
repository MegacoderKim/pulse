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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

// Open opens a shared PostgreSQL connection pool using the pgx/v5/stdlib
// driver, applies Pulse's bounded pool configuration, and verifies connectivity
// with PingContext.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	return OpenWithSchema(ctx, dsn, "")
}

// OpenWithSchema opens a shared PostgreSQL connection pool whose connections
// all run with search_path pinned to schema (when non-empty). Isolating tests
// or tenants in a dedicated schema keeps pooled connections from touching
// pre-existing tables in public.
func OpenWithSchema(ctx context.Context, dsn, schema string) (*sql.DB, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("postgres: empty DSN (set DATABASE_URL)")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse DSN: %w", err)
	}
	schema = strings.TrimSpace(schema)
	if schema != "" {
		if !isSafeSchemaIdent(schema) {
			return nil, fmt.Errorf("postgres: invalid schema identifier %q", schema)
		}
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = make(map[string]string)
		}
		cfg.RuntimeParams["search_path"] = schema
	}
	db := stdlib.OpenDB(*cfg)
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
	return OpenIncidentStoreWithSchema(ctx, dsn, "", initSchema)
}

// OpenIncidentStoreWithSchema opens an isolated schema-scoped store.SQLStore.
func OpenIncidentStoreWithSchema(ctx context.Context, dsn, schema string, initSchema bool) (*store.SQLStore, error) {
	db, err := OpenWithSchema(ctx, dsn, schema)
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

func isSafeSchemaIdent(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i, r := range s {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		isDigit := r >= '0' && r <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}
