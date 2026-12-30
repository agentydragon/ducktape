package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ReadDispatchPage reads the page below submission position before, zero for the first page, and
// returns the continuation position, zero after the last page. A continuation only needs the last
// immutable submission position: all command writers for one Session take sessionLock before
// allocating their positions.
func (s *Store) ReadDispatchPage(ctx context.Context, sessionID string, caller Caller, limit int, before int64) (*dispatcherpb.ListSessionDispatchesResponse, int64, error) {
	result := &dispatcherpb.ListSessionDispatchesResponse{Coverage: dispatcherpb.ListSessionDispatchesResponse_COVERAGE_RETAINED_DISPATCH_ROWS}
	var next int64
	err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		uid, err := dispatchSessionAddress(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		rows, err := q.DispatchPage(ctx, sqlcdb.DispatchPageParams{
			SessionID: sessionID, EnvironmentUID: uid, Before: before, RowLimit: int32(limit + 1),
		})
		if err != nil {
			return err
		}
		var last int64
		for _, row := range rows {
			if len(result.Dispatches) == limit {
				next = last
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

func dispatchSessionAddress(ctx context.Context, q *sqlcdb.Queries, sessionID string, caller Caller) (string, error) {
	scope := ScopeOf(caller)
	uid, err := q.SessionAddressForCaller(ctx, sessionID, scope.Privileged, scope.UIDs)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return uid, err
}

func (s *Store) BatchGetDispatches(ctx context.Context, sessionID string, caller Caller, ids []string) (*dispatcherpb.BatchGetDispatchesResponse, error) {
	response := &dispatcherpb.BatchGetDispatchesResponse{}
	err := s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		uid, err := dispatchSessionAddress(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		rows, err := q.BatchGetDispatches(ctx, sessionID, uid, ids)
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
			change, err := dispatchChangeFrom(sqlcdb.DispatchChangesForSessionRow(stored))
			if err != nil {
				return err
			}
			row := change.Dispatch
			row.ReceiptVersion = &change.Version
			result := byID[row.CommandId]
			if row.Command == nil || row.Command.GetCommandId() != row.CommandId {
				return status.Error(codes.DataLoss, "stored Dispatch has no matching original command")
			}
			result.Result = &dispatcherpb.BatchGetDispatchesResponse_Result_Dispatch{Dispatch: row}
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
