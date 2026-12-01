// Package identitystore is the Policy Controller's own PostgreSQL database, where the Identity record lives while
// `identity_store: database` (plans/identity_ownership.md).
package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

// Store is an open connection pool on the migrated database.
type Store struct {
	db          *sql.DB
	databaseURL string
	// changes follows IdentitiesChannel once Listen ran.
	changes *wakeups.Hub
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
	return &Store{db: db, databaseURL: databaseURL}, nil
}

// Listen starts following IdentitiesChannel, which Subscribe and Ready need. It returns once the LISTEN connection
// is up; the connection reconnects by itself and every reconnect wakes the subscribers.
func (s *Store) Listen(ctx context.Context) error {
	if s.changes != nil {
		return errors.New("identity store is already listening")
	}
	hub, err := wakeups.Listen(ctx, s.databaseURL, IdentitiesChannel, PoliciesChannel)
	if err != nil {
		return fmt.Errorf("listen to Identity changes: %w", err)
	}
	s.changes = hub
	return nil
}

// Subscribe returns a signal that holds a pending wakeup after the record set changed (possibly in another replica)
// or the LISTEN connection was re-established, and the function that ends the subscription. A reader re-reads on
// the signal; the committed rows stay the authority.
func (s *Store) Subscribe() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("identity store is not listening")
	}
	return s.changes.Subscribe(IdentitiesChannel)
}

// Ready reports whether the store serves current answers: the database answers and the LISTEN connection is up, so
// no wakeup is being lost.
func (s *Store) Ready(ctx context.Context) error {
	if s.changes == nil || !s.changes.Connected() {
		return errors.New("identity change listener is not connected")
	}
	return s.db.PingContext(ctx)
}

// Close releases the pool and the listener.
func (s *Store) Close() error {
	var listenerErr error
	if s.changes != nil {
		listenerErr = s.changes.Close()
	}
	return errors.Join(listenerErr, s.db.Close())
}
