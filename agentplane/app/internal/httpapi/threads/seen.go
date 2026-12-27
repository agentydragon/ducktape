package threads

import (
	"context"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// These are private preferences. They neither expose Thread existence nor grant access.
func (h *Handler) BatchGetThreadSeen(ctx context.Context, r *apppb.BatchGetThreadSeenRequest) (*apppb.BatchGetThreadSeenResponse, error) {
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	if len(r.ThreadIds) == 0 || len(r.ThreadIds) > 100 {
		return nil, status.Error(codes.InvalidArgument, "Specify 1 to 100 Thread IDs")
	}
	ids := make([]uuid.UUID, 0, len(r.ThreadIds))
	for _, raw := range r.ThreadIds {
		id, err := threadTargetID(raw)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	seen, err := h.store.ThreadSeen(ctx, operator, ids)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not load read positions", err)
	}
	return &apppb.BatchGetThreadSeenResponse{SeenChanges: seen}, nil
}

func (h *Handler) MarkThreadSeen(ctx context.Context, r *apppb.MarkThreadSeenRequest) (*apppb.MarkThreadSeenResponse, error) {
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	id, err := threadTargetID(r.ThreadId)
	if err != nil {
		return nil, err
	}
	if r.SeenChange <= 0 {
		return nil, status.Error(codes.InvalidArgument, "Expected a positive change number")
	}
	scope := threadstore.OperatorScope{Operator: operator, ThreadID: id}
	if err := h.store.AdvanceThreadSeen(ctx, scope, r.SeenChange); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save read position", err)
	}
	return &apppb.MarkThreadSeenResponse{}, nil
}
