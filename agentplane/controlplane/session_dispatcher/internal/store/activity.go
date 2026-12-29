package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var environmentActivityLease = lease.Table{
	Name: "session_activity_watch", Key: []string{"environment_uid"}, Holder: "holder", Until: "expires_at",
}

var samplerActivityLease = lease.Table{
	Name: "session_activity_watch", Key: []string{"central_sampler"}, Holder: "holder", Until: "expires_at",
}

type ActivityEnvironment struct{ Name, UID string }

type ActivityOwner struct {
	lease   lease.Lease
	Epoch   uuid.UUID
	Central bool
}

func (o ActivityOwner) table() lease.Table {
	if o.Central {
		return samplerActivityLease
	}
	return environmentActivityLease
}

func (o ActivityOwner) Matches(session *harnesshostpb.Session) bool {
	if o.Central {
		return session.GetCentralSamplerV1() != nil
	}
	return session.GetEnvironmentHosted() != nil
}

func (s *Store) AcquireSamplerActivity(ctx context.Context) (ActivityOwner, error) {
	owner := ActivityOwner{Central: true}
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := q.InsertSamplerActivityWatch(ctx); err != nil {
			return err
		}
		var err error
		owner.lease, err = owner.table().Acquire(ctx, tx, []any{true}, LeaseDuration)
		return err
	})
	return owner, err
}

func (s *Store) AcquireActivity(ctx context.Context, uid string) (ActivityOwner, error) {
	var owner ActivityOwner
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := q.InsertEnvironmentActivityWatch(ctx, uid); err != nil {
			return err
		}
		var err error
		owner.lease, err = environmentActivityLease.Acquire(ctx, tx, []any{uid}, LeaseDuration)
		return err
	})
	return owner, err
}

func fenceActivity(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, owner ActivityOwner) error {
	if err := owner.table().Fence(ctx, tx, owner.lease); err != nil {
		return err
	}
	epoch, err := q.ActivityStreamEpoch(ctx, &owner.lease.Holder)
	if err != nil {
		return err
	}
	if epoch == nil || *epoch != owner.Epoch {
		return lease.ErrLost
	}
	return nil
}

// Streams invalidate prior observations before dialing. Confirmed-down reconciliation keeps
// an identical down record, avoiding a write/notification/reconcile loop.
func (s *Store) BeginActivityEpoch(ctx context.Context, owner ActivityOwner, invalidate bool) (ActivityOwner, error) {
	owner.Epoch = uuid.New()
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := owner.table().Fence(ctx, tx, owner.lease); err != nil {
			return err
		}
		if err := q.SetActivityStreamEpoch(ctx, &owner.Epoch, &owner.lease.Holder); err != nil {
			return err
		}
		if invalidate {
			return writeHostActivity(ctx, q, owner, nil, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST, nil, true)
		}
		return nil
	})
	return owner, err
}

func (s *Store) RecordHostActivity(ctx context.Context, owner ActivityOwner, updates map[string]*harnesshostpb.Session) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := fenceActivity(ctx, tx, q, owner); err != nil {
			return err
		}
		return writeHostActivity(ctx, q, owner, updates, 0, nil, false)
	})
}

func (s *Store) LoseActivityStream(ctx context.Context, owner ActivityOwner) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := fenceActivity(ctx, tx, q, owner); err != nil {
			return err
		}
		if err := writeHostActivity(ctx, q, owner, nil, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST, nil, false); err != nil {
			return err
		}
		// Late callbacks from this stream can no longer commit, even under the same lease.
		return q.SetActivityStreamEpoch(ctx, nil, &owner.lease.Holder)
	})
}

func (s *Store) RecordEnvironmentDown(ctx context.Context, owner ActivityOwner, confirm func(context.Context) (dispatcherpb.SessionActivity_EnvironmentDown_Cause, error)) error {
	if owner.Central {
		return errors.New("central Sessions cannot be EnvironmentDown")
	}
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := fenceActivity(ctx, tx, q, owner); err != nil {
			return err
		}
		cause, err := confirm(ctx)
		if err != nil {
			return err
		}
		if cause == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_UNSPECIFIED {
			return errors.New("EnvironmentDown was not confirmed")
		}
		return writeHostActivity(ctx, q, owner, nil, 0, &cause, false)
	})
}

func writeHostActivity(ctx context.Context, q *sqlcdb.Queries, owner ActivityOwner, updates map[string]*harnesshostpb.Session, unknown dispatcherpb.SessionActivity_Unknown_Reason, down *dispatcherpb.SessionActivity_EnvironmentDown_Cause, preserveUnobserved bool) error {
	// Only stream invalidation and EnvironmentDown affect Sessions absent from the batch.
	fullScope := unknown != 0 || down != nil
	if !fullScope && len(updates) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(updates))
	var rows []sqlcdb.CentralActivityCandidatesRow
	var err error
	if owner.Central {
		rows, err = q.CentralActivityCandidates(ctx, fullScope, ids)
	} else {
		var environmentRows []sqlcdb.EnvironmentActivityCandidatesRow
		environmentRows, err = q.EnvironmentActivityCandidates(ctx, owner.lease.Key[0].(string), fullScope, ids)
		for _, row := range environmentRows {
			rows = append(rows, sqlcdb.CentralActivityCandidatesRow(row))
		}
	}
	if err != nil {
		return err
	}
	type candidate struct {
		id       string
		activity []byte
		pin      []byte
		harness  sessionpb.Harness
		epoch    *uuid.UUID
	}
	var candidates []candidate
	for _, row := range rows {
		spec := &sessionpb.SessionSpec{}
		if err := proto.Unmarshal(row.Spec, spec); err != nil {
			return err
		}
		wanted := placement.EnvironmentHosted
		if owner.Central {
			wanted = placement.CentralSampler
		}
		if placement.PlacementOf(spec) == wanted {
			candidates = append(candidates, candidate{id: row.SessionID, activity: row.Activity, epoch: row.ActivityEpoch, pin: row.NativeContinuation, harness: spec.GetPlacement().GetEnvironmentHosted().GetHarness()})
		}
	}
	now, err := q.ClockTimestamp(ctx)
	if err != nil {
		return err
	}
	for _, row := range candidates {
		activity := &dispatcherpb.SessionActivity{RecordedAt: timestamppb.New(now)}
		switch {
		case down != nil:
			activity.Kind = &dispatcherpb.SessionActivity_EnvironmentDown_{EnvironmentDown: &dispatcherpb.SessionActivity_EnvironmentDown{Cause: *down}}
		case unknown != 0:
			if preserveUnobserved && row.activity == nil {
				continue
			}
			activity.Kind = &dispatcherpb.SessionActivity_Unknown_{Unknown: &dispatcherpb.SessionActivity_Unknown{Reason: unknown}}
		default:
			update, ok := updates[row.id]
			if !ok {
				continue
			}
			if update.GetSessionId() != row.id || !owner.Matches(update) {
				return errors.New("HarnessHost Session does not match placement")
			}
			if pin := update.GetEnvironmentHosted().GetContinuation(); pin != nil {
				// Never copy private identifiers into public SessionActivity.
				update = proto.CloneOf(update)
				update.GetEnvironmentHosted().Continuation = nil
				uid, err := uuid.Parse(pin.HarnessStoreUid)
				if err != nil || uid == uuid.Nil || uid.String() != pin.HarnessStoreUid || pin.Harness != row.harness {
					return errors.New("invalid native continuation")
				}
				current := &harnesshostpb.NativeContinuation{}
				if err := proto.Unmarshal(row.pin, current); err != nil {
					return err
				}
				// A watch can fill in the first native ID, never replace the store or conversation.
				if row.pin != nil && (current.HarnessStoreUid != pin.HarnessStoreUid || current.Harness != pin.Harness ||
					(current.NativeSessionId != "" && current.NativeSessionId != pin.NativeSessionId)) {
					activity.Kind = &dispatcherpb.SessionActivity_Unknown_{Unknown: &dispatcherpb.SessionActivity_Unknown{Reason: dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST}}
					break
				}
				if !proto.Equal(current, pin) {
					if row.pin == nil {
						if err := lockHarnessStore(ctx, q, uid); err != nil {
							return err
						}
					}
					data, err := proto.Marshal(pin)
					if err != nil {
						return err
					}
					if err := q.SetNativeContinuation(ctx, data, uid.String(), row.id); err != nil {
						return err
					}
				}
			}
			activity.Kind = &dispatcherpb.SessionActivity_Observed{Observed: update}
		}
		// Idempotent invalidations do not advance versions or wake the observer itself forever.
		previous := &dispatcherpb.SessionActivity{}
		if proto.Unmarshal(row.activity, previous) == nil {
			previous.RecordedAt = activity.RecordedAt
			if proto.Equal(previous, activity) && (unknown != 0 || (down != nil && *down == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED) || (row.epoch != nil && *row.epoch == owner.Epoch)) {
				continue
			}
		}
		data, err := proto.Marshal(activity)
		if err != nil {
			return err
		}
		if err := q.SetSessionActivity(ctx, data, owner.Epoch.String(), row.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ActivityEnvironments(ctx context.Context, after int64) (map[ActivityEnvironment]struct{}, int64, error) {
	rows, err := s.q.SessionPlacementsAfter(ctx, after)
	if err != nil {
		return nil, after, err
	}
	keys := map[ActivityEnvironment]struct{}{}
	for _, row := range rows {
		after = row.Version
		spec := &sessionpb.SessionSpec{}
		if err := proto.Unmarshal(row.Spec, spec); err != nil {
			return nil, after, err
		}
		if placement.PlacementOf(spec) == placement.EnvironmentHosted {
			keys[ActivityEnvironment{Name: row.EnvironmentName, UID: row.EnvironmentUID}] = struct{}{}
		}
	}
	return keys, after, nil
}

func (s *Store) HasHostedActivity(ctx context.Context, uid string) (bool, error) {
	specs, err := s.q.EnvironmentSessionSpecs(ctx, uid)
	if err != nil {
		return false, err
	}
	for _, data := range specs {
		spec := &sessionpb.SessionSpec{}
		if err := proto.Unmarshal(data, spec); err != nil {
			return false, err
		}
		if placement.PlacementOf(spec) == placement.EnvironmentHosted {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) ReleaseActivity(ctx context.Context, owner ActivityOwner) error {
	return s.transaction(ctx, func(tx *sql.Tx, _ *sqlcdb.Queries) error { return owner.table().Release(ctx, tx, owner.lease) })
}

func (s *Store) RenewActivity(ctx context.Context, owner ActivityOwner) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := fenceActivity(ctx, tx, q, owner); err != nil {
			return err
		}
		_, err := owner.table().Renew(ctx, tx, owner.lease, LeaseDuration)
		return err
	})
}

// Serialize the first continuation with deletion of its independent Volume.
// Legacy Environment-owned stores have no Volume row; retired rows are tombstones.
func lockHarnessStore(ctx context.Context, q *sqlcdb.Queries, uid uuid.UUID) error {
	shared, err := q.EnvironmentRecordsPresent(ctx)
	if err != nil || !shared {
		return err
	}
	live, err := q.LockHarnessStoreVolume(ctx, uid.String())
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !live {
		return errors.New("HarnessStore unavailable for continuation")
	}
	return nil
}
