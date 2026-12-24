package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A continuation only needs the last immutable submission position. All command
// writers for one Session take sessionLock before allocating their positions.
type DispatchPageCursor struct {
	Before, Frontier int64
}

func (s *Store) ReadDispatchPage(ctx context.Context, sessionID string, caller Caller, limit int, cursor DispatchPageCursor) (*dispatcherpb.ListSessionDispatchesResponse, DispatchPageCursor, error) {
	if cursor.Before == 0 {
		// Drain writers that may already have allocated an earlier deletion version.
		// Subsequent physical deletions must advance the tombstone maximum or prune floor.
		var err error
		cursor.Frontier, err = s.dispatchWatchFrontier(ctx, 0, false)
		if err != nil {
			return nil, DispatchPageCursor{}, err
		}
	}
	result := &dispatcherpb.ListSessionDispatchesResponse{Coverage: dispatcherpb.ListSessionDispatchesResponse_COVERAGE_RETAINED_DISPATCH_ROWS}
	var next DispatchPageCursor
	err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		name, uid, err := dispatchSessionAddress(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		// Only this Session's deletions can remove a row from the traversal.
		deleted, err := q.DispatchesDeletedSince(ctx, sessionID, cursor.Frontier)
		if err != nil {
			return err
		}
		if deleted {
			return status.Error(codes.OutOfRange, "dispatch rows were deleted; restart without a page token")
		}
		rows, err := q.DispatchPage(ctx, sqlcdb.DispatchPageParams{
			SessionID: sessionID, SandboxName: name, SandboxUID: uid, Before: cursor.Before, RowLimit: int32(limit + 1),
		})
		if err != nil {
			return err
		}
		var last int64
		for _, row := range rows {
			if len(result.Dispatches) == limit {
				next = DispatchPageCursor{Before: last, Frontier: cursor.Frontier}
				break
			}
			last = row.Position
			summary := &dispatcherpb.Dispatch{
				SessionId: sessionID, EnvironmentUid: uid, CommandId: row.CommandID, Operation: commandpb.Operation(row.OperationValue),
				Reason: optionalString(row.Reason), ReceiptVersion: &row.Version,
				State:     dispatchstate.NormalizeDeliveryState(dispatcherpb.DeliveryState(row.StateValue)),
				CreatedAt: timestamppb.New(row.CreatedAt), UpdatedAt: timestamppb.New(row.UpdatedAt),
			}
			if err := validateDispatchOperation(summary.Operation); err != nil {
				return err
			}
			result.Dispatches = append(result.Dispatches, summary)
		}
		return nil
	})
	return result, next, err
}

func dispatchSessionAddress(ctx context.Context, q *sqlcdb.Queries, sessionID string, caller Caller) (name, uid string, err error) {
	scope := ScopeOf(caller)
	row, err := q.SessionAddressForCaller(ctx, sqlcdb.SessionAddressForCallerParams{
		SessionID: sessionID, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return row.SandboxName, row.SandboxUID, err
}

func (s *Store) BatchGetDispatches(ctx context.Context, sessionID string, caller Caller, ids []string) (*dispatcherpb.BatchGetDispatchesResponse, error) {
	response := &dispatcherpb.BatchGetDispatchesResponse{}
	err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		name, uid, err := dispatchSessionAddress(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		// Mixed-version writers may still issue DELETE. Require migration 29's protection
		// before serving this method's retained-record contract.
		protected, err := q.DispatchRetentionProtected(ctx)
		if err != nil {
			return err
		}
		if !protected {
			return status.Error(codes.FailedPrecondition, "retained Dispatch reads are unavailable")
		}
		rows, err := q.BatchGetDispatches(ctx, sqlcdb.BatchGetDispatchesParams{
			SessionID: sessionID, SandboxName: name, SandboxUID: uid, CommandIds: ids,
		})
		if err != nil {
			return err
		}
		byID := make(map[string]*dispatcherpb.BatchGetDispatchesResponse_Result, len(ids))
		for _, id := range ids {
			result := &dispatcherpb.BatchGetDispatchesResponse_Result{CommandId: id, Result: &dispatcherpb.BatchGetDispatchesResponse_Result_NotFound{NotFound: &emptypb.Empty{}}}
			byID[id] = result
			response.Results = append(response.Results, result)
		}
		for _, stored := range rows {
			change, err := dispatchChangeFrom(sqlcdb.ListSessionDispatchesRow(stored))
			if err != nil {
				return err
			}
			row := change.Dispatch
			row.ReceiptVersion = &change.Version
			result := byID[row.CommandId]
			if change.Deleted {
				result.Result = &dispatcherpb.BatchGetDispatchesResponse_Result_LegacyDeletionReceipt{LegacyDeletionReceipt: row}
			} else {
				if row.Command == nil || row.Command.GetCommandId() != row.CommandId {
					return status.Error(codes.DataLoss, "stored Dispatch has no matching original command")
				}
				result.Result = &dispatcherpb.BatchGetDispatchesResponse_Result_Dispatch{Dispatch: row}
			}
			// Stop materializing originals when the response reaches the gRPC receiver limit.
			if proto.Size(response) > 4<<20 {
				return status.Error(codes.ResourceExhausted, "Dispatch batch exceeds 4 MiB")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}
