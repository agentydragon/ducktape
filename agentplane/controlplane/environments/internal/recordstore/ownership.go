package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
)

// ClaimController admits one observer across successive passes. A takeover
// (including re-acquisition after expiry) advances the Sandbox version so
// delayed writes and lifecycle requests cannot use the previous observation.
func (s *Store) ClaimController(ctx context.Context, sb *environmentapi.Environment, holder string, duration time.Duration) (bool, error) {
	version, err := s.queries.ClaimController(ctx, sqlcdb.ClaimControllerParams{UID: string(sb.UID), ResourceVersion: sb.ResourceVersion, Holder: holder, Micros: duration.Microseconds()})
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
	return s.queries.ReleaseController(ctx, Channel, holder)
}

// CheckController checks the holder and revision at the same database instant.
func (s *Store) CheckController(ctx context.Context, sb *environmentapi.Environment, holder string) (bool, error) {
	return s.queries.CheckController(ctx, string(sb.UID), sb.ResourceVersion, holder)
}

type ControllerCounts = sqlcdb.ControllerCountsRow

// ControllerCounts samples all claims at one database instant. Namespace
// totals are shared by replicas; only the local count depends on the caller.
func (s *Store) ControllerCounts(ctx context.Context, namespace, holder string) (ControllerCounts, error) {
	return s.queries.ControllerCounts(ctx, holder, namespace)
}
