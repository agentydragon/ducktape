package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/google/uuid"
)

const (
	LeaseDuration      = 30 * time.Second
	LeaseRenewInterval = 10 * time.Second
)

var sessionDeliveryLease = lease.Table{
	Name: "session_delivery_lease", Key: []string{"session_id"},
	Holder: "holder", Until: "expires_at", Owned: true,
}

// SessionOwner fences a head step, including work before the command is claimed.
type SessionOwner struct {
	SessionID           string
	Holder              uuid.UUID
	PlacementGeneration int64
}

func (o SessionOwner) lease() lease.Lease {
	return lease.Lease{Key: []any{o.SessionID}, Holder: o.Holder}
}

// AcquireSessionLease needs only a Session ID, including for Sessions without an Environment.
func (s *Store) AcquireSessionLease(ctx context.Context, sessionID string) (*SessionOwner, error) {
	var acquired lease.Lease
	var generation int64
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) (err error) {
		acquired, err = sessionDeliveryLease.Acquire(ctx, tx, []any{sessionID}, LeaseDuration)
		if err != nil {
			return err
		}
		generation, err = q.LockSessionPlacementGeneration(ctx, sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &SessionOwner{SessionID: sessionID, Holder: acquired.Holder, PlacementGeneration: generation}, nil
}

func ownerMatch(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, owner SessionOwner) (bool, error) {
	// Cleanup takes the exclusive side before settling Dispatch rows. Take
	// the shared side before the lease row, matching admission/cleanup lock order.
	environmentUID, err := q.SessionEnvironmentUID(ctx, owner.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Existing owners must still record in-flight results until EndEnvironment classifies them.
	if environmentUID != "" {
		if err := lockUnendedEnvironment(ctx, q, environmentUID); err != nil {
			if errors.Is(err, ErrEnvironmentDeleted) {
				return false, nil
			}
			return false, err
		}
	}
	// Admission and Session settlement take this before delivery rows.
	if err := sessionLock(ctx, q, owner.SessionID); err != nil {
		return false, err
	}
	if err := sessionDeliveryLease.Fence(ctx, tx, owner.lease()); err != nil {
		if errors.Is(err, lease.ErrLost) {
			return false, nil
		}
		return false, err
	}
	return placementMatches(ctx, q, owner)
}

// Lock after the lease, through settlement. A placement writer must use the same order.
func placementMatches(ctx context.Context, q *sqlcdb.Queries, owner SessionOwner) (bool, error) {
	current, err := q.LockPlacementMatches(ctx, owner.PlacementGeneration, owner.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return current, err
}

func (s *Store) RenewSessionLease(ctx context.Context, owner SessionOwner) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if _, err := sessionDeliveryLease.Renew(ctx, tx, owner.lease(), LeaseDuration); err != nil {
			return err
		}
		current, err := placementMatches(ctx, q, owner)
		if err != nil {
			return err
		}
		if !current {
			return lease.ErrLost
		}
		return nil
	})
}

func (s *Store) ReleaseSessionLease(ctx context.Context, owner SessionOwner) error {
	return s.transaction(ctx, func(tx *sql.Tx, _ *sqlcdb.Queries) error {
		return sessionDeliveryLease.Release(ctx, tx, owner.lease())
	})
}

func (s *Store) StillOwns(ctx context.Context, owner SessionOwner) (bool, error) {
	var current bool
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		var err error
		current, err = ownerMatch(ctx, tx, q, owner)
		return err
	})
	return current, err
}
