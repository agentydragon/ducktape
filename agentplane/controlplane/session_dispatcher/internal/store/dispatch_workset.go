package store

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	maxActiveWorkset = 1024
	maxRecentWorkset = 20
	activeBucket     = 0
	issueBucket      = 1
	admittedBucket   = 2
)

// ReadDispatchWorkset returns a replacement snapshot; its query names the state sets it merges. Its checkpoint only
// tracks legacy tombstone coverage. A row committed beyond this checkpoint can
// be shown early and its Session notification triggers another snapshot.
func (s *Store) ReadDispatchWorkset(ctx context.Context, sessionID string, caller Caller, after int64, resuming bool) (*dispatcherpb.DispatchWorkset, int64, error) {
	through, err := s.dispatchWatchFrontier(ctx, after, resuming)
	if err != nil {
		return nil, 0, err
	}
	result := &dispatcherpb.DispatchWorkset{SessionId: sessionID}
	scope := ScopeOf(caller)
	err = s.snapshot(ctx, func(q *sqlcdb.Queries) error {
		if err := validateDispatchCoverage(ctx, q, after, resuming); err != nil {
			return err
		}
		rows, err := q.DispatchWorkset(ctx, sqlcdb.DispatchWorksetParams{
			SessionID: sessionID, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
			ActiveLimit: maxActiveWorkset + 1, RecentLimit: maxRecentWorkset + 1,
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			item := &dispatcherpb.DispatchWorksetItem{
				CommandId: row.CommandID, Operation: commandpb.Operation(row.OperationValue),
				State:           dispatchstate.NormalizeDeliveryState(dispatcherpb.DeliveryState(row.StateValue)),
				ReasonTruncated: row.ReasonTruncated, JournalAdmitted: row.JournalAdmitted,
				CreatedAt: timestamppb.New(row.CreatedAt), UpdatedAt: timestamppb.New(row.UpdatedAt),
				ReceiptVersion: &row.ReceiptVersion, LegacyDeletionReceipt: row.LegacyDeletionReceipt,
			}
			if err := validateDispatchOperation(item.Operation); err != nil {
				return err
			}
			if row.Reason != "" {
				item.Reason = &row.Reason
			}
			switch row.Bucket {
			case activeBucket:
				appendWorksetItem(item, &result.Active, &result.MoreActiveAvailable, maxActiveWorkset)
			case issueBucket:
				appendWorksetItem(item, &result.RecentIssues, &result.MoreRecentIssuesAvailable, maxRecentWorkset)
			case admittedBucket:
				appendWorksetItem(item, &result.RecentAdmittedOrCancelled, &result.MoreRecentAdmittedOrCancelledAvailable, maxRecentWorkset)
			}
		}
		return nil
	})
	return result, through, err
}

func appendWorksetItem(item *dispatcherpb.DispatchWorksetItem, items *[]*dispatcherpb.DispatchWorksetItem, more *bool, limit int) {
	if len(*items) == limit {
		*more = true
		return
	}
	*items = append(*items, item)
}
