package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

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
// Expiry preserves the distinction between a released and a never-claimed row.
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

type ControllerCounts struct {
	Local, Expired, Unclaimed int64
	OldestExpiredSeconds      float64
}

// ControllerCounts samples all claims at one database instant. Namespace
// totals are shared by replicas; only the local count depends on the caller.
func (s *Store) ControllerCounts(ctx context.Context, namespace, holder string) (ControllerCounts, error) {
	var c ControllerCounts
	err := s.db.QueryRowContext(ctx, `SELECT
 count(*) FILTER (WHERE controller_owner=$2 AND controller_until>statement_timestamp()),
 count(*) FILTER (WHERE controller_until<=statement_timestamp()),
 count(*) FILTER (WHERE controller_owner IS NULL),
 GREATEST(0,extract(epoch FROM statement_timestamp()-min(controller_until)))
 FROM sandbox_record WHERE namespace=$1`, namespace, holder).Scan(&c.Local, &c.Expired, &c.Unclaimed, &c.OldestExpiredSeconds)
	return c, err
}
