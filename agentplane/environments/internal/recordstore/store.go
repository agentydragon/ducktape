// Package recordstore is the Environments database. It holds a copy of every Sandbox record in the controller's
// namespace, written from the Sandbox custom resources, which stay the authority.
package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/lib/pq"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/resourceversion"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

// Put records the Sandbox as observed. It replaces the row of its name, an earlier Sandbox's included, only when its
// resource version is newer, so a stale copy never overwrites a newer one.
func (s *Store) Put(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	version, object, err := encode(sandbox)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (namespace, name) DO UPDATE SET uid = EXCLUDED.uid, object = EXCLUDED.object,
			resource_version = EXCLUDED.resource_version, mirrored_at = now()
		WHERE sandbox_record.resource_version < EXCLUDED.resource_version`,
		sandbox.UID, sandbox.Namespace, sandbox.Name, object, version)
	return err
}

// Update records a newer version of a Sandbox that has a row. Without one it writes nothing: the Sandbox's removal
// was recorded first.
func (s *Store) Update(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	version, object, err := encode(sandbox)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sandbox_record SET object = $2, resource_version = $3, mirrored_at = now()
		WHERE uid = $1 AND resource_version < $3`, sandbox.UID, object, version)
	return err
}

// Created and Changed record a Sandbox their caller just wrote to the API server, so a read of its row sees the
// caller's own write; only a create inserts a row. Neither fails the caller, whose write already happened: an error
// leaves the row behind until the leader's mirror copies the change, and is logged. A nil Store records nothing.
func (s *Store) Created(ctx context.Context, sandbox *sandboxapi.Sandbox) {
	if s != nil {
		logFailure(ctx, "record a created Sandbox", sandbox.Name, s.Put(ctx, sandbox))
	}
}

func (s *Store) Changed(ctx context.Context, sandbox *sandboxapi.Sandbox) {
	if s != nil {
		logFailure(ctx, "record a changed Sandbox", sandbox.Name, s.Update(ctx, sandbox))
	}
}

// Refresh is Changed for a write the API server answers without the object, such as a delete: it records the named
// Sandbox as objects, an uncached reader, returns it now, or drops its row once it is gone.
func (s *Store) Refresh(ctx context.Context, objects client.Reader, name types.NamespacedName) {
	if s != nil {
		logFailure(ctx, "record a Sandbox's current state", name.Name, s.current(ctx, objects, name, s.Update))
	}
}

func logFailure(ctx context.Context, action, name string, err error) {
	if err != nil {
		slog.WarnContext(ctx, action+"; the leader's mirror copies it later", "sandbox", name, "error", err)
	}
}

// current records the named Sandbox with write as objects returns it now, or drops its row when it is gone. objects
// must read the API server: a row a create wrote after the read began then belongs to a Sandbox the read would have
// returned, so it stays.
func (s *Store) current(
	ctx context.Context, objects client.Reader, name types.NamespacedName,
	write func(context.Context, *sandboxapi.Sandbox) error,
) error {
	began, err := s.now(ctx)
	if err != nil {
		return err
	}
	var sandbox sandboxapi.Sandbox
	err = objects.Get(ctx, name, &sandbox)
	if apierrors.IsNotFound(err) {
		_, err = s.db.ExecContext(ctx, `DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2 AND mirrored_at < $3`,
			name.Namespace, name.Name, began)
		return err
	}
	if err != nil {
		return err
	}
	return write(ctx, &sandbox)
}

// Sweep drops the namespace's rows whose Sandbox list does not return, except rows written after the sweep began:
// those belong to Sandboxes created after the listing.
func (s *Store) Sweep(ctx context.Context, namespace string, list func(context.Context) ([]types.UID, error)) error {
	began, err := s.now(ctx)
	if err != nil {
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

// now is the database's clock, which also stamps mirrored_at.
func (s *Store) now(ctx context.Context) (time.Time, error) {
	var now time.Time
	return now, s.db.QueryRowContext(ctx, `SELECT now()`).Scan(&now)
}

// encode returns the Sandbox's resource version, refused unless it is the decimal integer KEP-5504 guarantees, and
// its record without the fields a write changes regardless of content (version, field ownership).
func encode(sandbox *sandboxapi.Sandbox) (string, []byte, error) {
	version := sandbox.ResourceVersion
	if _, err := resourceversion.CompareResourceVersion(version, version); err != nil {
		return "", nil, fmt.Errorf("Sandbox %s/%s: %w", sandbox.Namespace, sandbox.Name, err)
	}
	record := sandbox.DeepCopy()
	record.ResourceVersion = ""
	record.ManagedFields = nil
	record.SetGroupVersionKind(sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind))
	object, err := json.Marshal(record)
	return version, object, err
}
