package store

import (
	"context"
	"database/sql"
	"fmt"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type DispatchChange struct {
	Deleted  bool
	Version  int64
	Dispatch *dispatcherpb.Dispatch
}

type DispatchChanges struct {
	Changes []DispatchChange
	Through int64
}

// ReadDispatchChanges fences sequence allocation briefly, then reads the bounded batch
// without blocking writers. Later updates may coalesce a row into the next batch.
func (s *Store) ReadDispatchChanges(ctx context.Context, filter *dispatcherpb.DispatchFilter, caller Caller, after int64, resuming bool) (DispatchChanges, error) {
	through, err := s.dispatchWatchFrontier(ctx, after, resuming)
	if err != nil {
		return DispatchChanges{}, err
	}
	return s.readDispatchChangesThrough(ctx, filter, caller, after, through, resuming)
}

// dispatchWatchFrontier drains writers that could have allocated lower versions before
// checkpointing. Only indexed maxima and the singleton retention floor are read under SHARE;
// the transaction commits before the receipt query or any stream send begins.
func (s *Store) dispatchWatchFrontier(ctx context.Context, after int64, resuming bool) (int64, error) {
	var through int64
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		if err := q.LockDispatchVersions(ctx); err != nil {
			return err
		}
		frontier, err := q.DispatchWatchFrontier(ctx)
		if err != nil {
			return err
		}
		through = frontier.Through
		if err := checkDispatchCoverage(after, frontier.PrunedThrough, resuming); err != nil {
			return err
		}
		if after > through {
			return status.Error(codes.InvalidArgument, "resume_token is ahead of the dispatch checkpoint")
		}
		return nil
	})
	return through, err
}

func validateDispatchCoverage(ctx context.Context, q *sqlcdb.Queries, after int64, resuming bool) error {
	pruned, err := q.DispatchPrunedThrough(ctx)
	if err != nil {
		return err
	}
	return checkDispatchCoverage(after, pruned, resuming)
}

func checkDispatchCoverage(after, pruned int64, resuming bool) error {
	if resuming && after < pruned {
		return status.Error(codes.OutOfRange, "dispatch deletion coverage expired; resync with a fresh snapshot by clearing resume_token")
	}
	return nil
}

func (s *Store) readDispatchChangesThrough(ctx context.Context, filter *dispatcherpb.DispatchFilter, caller Caller, after, through int64, resuming bool) (DispatchChanges, error) {
	batch := DispatchChanges{Through: through}
	// Pruning can commit after the frontier lock is released. Check coverage and read
	// receipts in one MVCC snapshot, so a concurrent prune cannot silently erase a
	// deletion from this batch. ACCESS SHARE permits ordinary dispatch writes/pruning.
	err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		if err := validateDispatchCoverage(ctx, q, after, resuming); err != nil {
			return err
		}
		// Get/List read only live rows; watches also retain terminal outcomes across reconnects.
		scope := ScopeOf(caller)
		var rows []sqlcdb.ListSessionDispatchesRow
		if filter.GetEnvironmentUid() != "" {
			environmentRows, err := q.DispatchChangesForEnvironment(ctx, sqlcdb.DispatchChangesForEnvironmentParams{
				After: after, Through: through, EnvironmentUID: filter.GetEnvironmentUid(), CommandIds: filter.GetCommandIds(),
				Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
			})
			if err != nil {
				return err
			}
			for _, row := range environmentRows {
				rows = append(rows, sqlcdb.ListSessionDispatchesRow(row))
			}
		} else {
			sessionRows, err := q.DispatchChangesForSession(ctx, sqlcdb.DispatchChangesForSessionParams{
				After: after, Through: through, SessionID: filter.GetSessionId(), CommandIds: filter.GetCommandIds(),
				Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
			})
			if err != nil {
				return err
			}
			for _, row := range sessionRows {
				rows = append(rows, sqlcdb.ListSessionDispatchesRow(row))
			}
		}
		for _, row := range rows {
			change, err := dispatchChangeFrom(row)
			if err != nil {
				return err
			}
			batch.Changes = append(batch.Changes, change)
		}
		return nil
	})
	return batch, err
}

// dispatchChangeFrom converts a dispatch change row: every change read selects the columns of
// ListSessionDispatches.
func dispatchChangeFrom(row sqlcdb.ListSessionDispatchesRow) (DispatchChange, error) {
	change := DispatchChange{Version: row.Version, Deleted: row.Deleted}
	dispatch := Dispatch{
		CommandID: row.CommandID, SessionID: row.SessionID, SandboxName: row.EnvironmentName, SandboxUID: row.EnvironmentUID,
		Operation: commandpb.Operation(row.OperationValue), State: dispatcherpb.DeliveryState(row.StateValue),
		Reason: row.Reason.String, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.Command != nil {
		dispatch.Command = &commandpb.Command{}
		if err := proto.Unmarshal(row.Command, dispatch.Command); err != nil {
			return change, fmt.Errorf("decode stored command: %w", err)
		}
	}
	if row.Admission != nil {
		dispatch.Admission = &eventlogpb.EventEntry{}
		if err := proto.Unmarshal(row.Admission, dispatch.Admission); err != nil {
			return change, fmt.Errorf("decode retained dispatch admission: %w", err)
		}
	}
	var err error
	dispatch.DeliveryBlocker, err = unmarshalDeliveryBlocker(row.DeliveryBlocker)
	if err != nil {
		return change, err
	}
	dispatch.WakeAssessment, err = unmarshalWakeAssessment(row.WakeAssessment)
	if err != nil {
		return change, err
	}
	change.Dispatch, err = DescribeDispatch(&dispatch, true)
	return change, err
}
