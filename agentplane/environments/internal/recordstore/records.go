package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records is where EnvironmentService and resume read and write Sandboxes: Store's rows, with Objects for every other
// kind. A write fails with the API server's error: Conflict when the record changed since the caller read it,
// AlreadyExists when a create's name is taken.
type Records struct {
	// WakeDebit is set only on the request-local writer for an automatic wake.
	WakeDebit                 func(context.Context, *sql.Tx) error
	IndependentVolumeDefaults bool
	// Objects reads and writes the API server, uncached.
	Objects client.Client
	// Store holds the rows.
	Store *Store
}

// Reader reads Sandboxes where the writes go, and every other kind from Objects.
func (r Records) Reader() client.Reader {
	return Reader{Store: r.Store, Objects: r.Objects}
}

// Create records a new Sandbox with sandbox's name, labels, annotations and spec, and sets sandbox to the record.
func (r Records) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults))
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	change(&sandbox.Spec)
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, r.WakeDebit))
}

// WriterKey uses the empty name for namespace-wide claim sync.
func WriterKey(namespace, name string) string { return "agentplane/sandbox/" + namespace + "/" + name }

// WriteBinding excludes a concurrent claim sync from the start of registration
// until the new key is visible to its list. Independent binds can overlap.
func (r Records) WriteBinding(ctx context.Context, sandbox *sandboxapi.Sandbox, register func(context.Context) error) error {
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, func(ctx context.Context, tx *sql.Tx) error {
		var acquired bool
		if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock_shared(hashtextextended($1,0))`, WriterKey(sandbox.Namespace, "")).Scan(&acquired); err != nil {
			return err
		}
		if !acquired {
			return ErrChanged
		}
		return register(ctx)
	}))
}

// RequestDeletion marks the record sandbox was read as deleted. The controller tears the Sandbox down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.RequestDeletion(ctx, sandbox))
}

// apiError is the API server's error for a refused row write.
func apiError(sandbox *sandboxapi.Sandbox, err error) error {
	switch {
	case errors.Is(err, ErrChanged), errors.Is(err, ErrVolumeConflict):
		return apierrors.NewConflict(sandboxResource, sandbox.Name, err)
	case errors.Is(err, ErrNameTaken):
		return apierrors.NewAlreadyExists(sandboxResource, sandbox.Name)
	}
	return err
}

// ClaimController admits one observer across successive passes. A takeover
// (including re-acquisition after expiry) advances the Sandbox version so
// delayed writes and lifecycle requests cannot use the previous observation.
func (s *Store) ClaimController(ctx context.Context, sb *sandboxapi.Sandbox, holder string, duration time.Duration) (bool, error) {
	var version string
	// Sample the clock once, after the row lock. A renewal that started
	// before expiry may have waited past it and must fence the old revision.
	err := s.db.QueryRowContext(ctx, `WITH locked AS (
 SELECT uid,resource_version,controller_owner,controller_until FROM sandbox_record
 WHERE uid=$1 AND resource_version=$2 FOR UPDATE
 ), decision AS MATERIALIZED (
 SELECT locked.*,clock_timestamp() AS instant FROM locked
 )
 UPDATE sandbox_record s SET
 resource_version=CASE WHEN d.controller_owner=$3 AND d.controller_until>d.instant
 THEN d.resource_version ELSE GREATEST(nextval('sandbox_record_version'),d.resource_version+1) END,
 controller_owner=$3,controller_until=d.instant+$4*interval '1 microsecond'
 FROM decision d WHERE s.uid=d.uid AND
 (d.controller_owner IS NULL OR d.controller_owner=$3 OR d.controller_until<=d.instant)
 RETURNING s.resource_version::text`, sb.UID, sb.ResourceVersion, holder, duration.Microseconds()).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sb.ResourceVersion = version
	return true, nil
}

// ReleaseController expires only this process's claims after a clean drain.
// Keep the owner so an expired row never looks like a pre-ownership row.
func (s *Store) ReleaseController(ctx context.Context, holder string) error {
	_, err := s.db.ExecContext(ctx, `WITH released AS (
 UPDATE sandbox_record SET controller_until=clock_timestamp()
 WHERE controller_owner=$1 AND controller_until>clock_timestamp()
 RETURNING namespace,name
 ) SELECT pg_notify($2, namespace || '/' || name) FROM released`, holder, Channel)
	return err
}

// CheckController checks the holder and revision at the same database instant.
func (s *Store) CheckController(ctx context.Context, sb *sandboxapi.Sandbox, holder string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM sandbox_record
 WHERE uid=$1 AND resource_version=$2 AND controller_owner=$3 AND controller_until>clock_timestamp())`, sb.UID, sb.ResourceVersion, holder).Scan(&ok)
	return ok, err
}
