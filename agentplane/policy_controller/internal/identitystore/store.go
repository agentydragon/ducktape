// Package identitystore is the Policy Controller's own PostgreSQL database, where the Identity record will live
// (plans/identity_ownership.md, slice 4.2 onward).
package identitystore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

// Store is an open connection pool on the migrated database.
type Store struct {
	db *sql.DB
}

// Open applies the migrations, then opens a pool of at most maxConnections and verifies it. A failing migration
// or an unreachable database is an error: the process must not serve against a partially initialized schema.
func Open(ctx context.Context, databaseURL string, maxConnections int) (*Store, error) {
	if err := migrate.Run(ctx, databaseURL, Up); err != nil {
		return nil, fmt.Errorf("migrate Policy Controller database: %w", err)
	}
	db, err := postgres.Open(ctx, databaseURL, maxConnections, maxConnections/2)
	if err != nil {
		return nil, fmt.Errorf("Policy Controller PostgreSQL unavailable: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the pool.
func (s *Store) Close() error { return s.db.Close() }
