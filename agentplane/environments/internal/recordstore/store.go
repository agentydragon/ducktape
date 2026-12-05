// Package recordstore is the Environments database. It holds a copy of every Sandbox record in the controller's
// namespace, written from the Sandbox custom resources, which stay the authority.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/lib/pq"
	"k8s.io/apimachinery/pkg/types"
)

// Store is an open connection pool on the migrated database.
type Store struct{ db *sql.DB }

// Open applies the migrations, then opens a pool of at most maxConnections and verifies it. A failing migration or
// an unreachable database is an error: the process must not run against a partially initialized schema.
func Open(ctx context.Context, databaseURL string, maxConnections int) (*Store, error) {
	if err := migrate.Run(ctx, databaseURL, Up); err != nil {
		return nil, fmt.Errorf("migrate Environments database: %w", err)
	}
	db, err := postgres.Open(ctx, databaseURL, maxConnections, maxConnections/2)
	if err != nil {
		return nil, fmt.Errorf("Environments PostgreSQL unavailable: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Put records the Sandbox as observed. Its row replaces any row of an earlier Sandbox with the same name. An
// unchanged record writes nothing.
func (s *Store) Put(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	record := sandbox.DeepCopy()
	// Kept out so that a write the record does not show (a status heartbeat's version, field ownership) is no change.
	record.ResourceVersion = ""
	record.ManagedFields = nil
	record.SetGroupVersionKind(sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind))
	object, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2 AND uid <> $3`,
			record.Namespace, record.Name, record.UID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sandbox_record (uid, namespace, name, object) VALUES ($1, $2, $3, $4)
			ON CONFLICT (uid) DO UPDATE SET object = EXCLUDED.object, mirrored_at = now()
			WHERE sandbox_record.object IS DISTINCT FROM EXCLUDED.object`,
			record.UID, record.Namespace, record.Name, object)
		return err
	})
}

// Remove drops the row of the Sandbox with this name, which no longer exists.
func (s *Store) Remove(ctx context.Context, name types.NamespacedName) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2`, name.Namespace, name.Name)
	return err
}

// Sweep drops the namespace's rows whose Sandbox list does not return, except rows written after the sweep began:
// those belong to Sandboxes created after the listing.
func (s *Store) Sweep(ctx context.Context, namespace string, list func(context.Context) ([]types.UID, error)) error {
	var began time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT now()`).Scan(&began); err != nil {
		return err
	}
	present, err := list(ctx)
	if err != nil {
		return err
	}
	uids := make([]string, len(present))
	for i, uid := range present {
		uids[i] = string(uid)
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM sandbox_record
		WHERE namespace = $1 AND uid <> ALL($2::uuid[]) AND mirrored_at < $3`, namespace, pq.Array(uids), began)
	return err
}
