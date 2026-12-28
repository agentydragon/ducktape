package metadata

import (
	"context"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	metadatastore "github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (h *Handler) MarkThreadSeen(ctx context.Context, r *apppb.MarkThreadSeenRequest) (*apppb.MarkThreadSeenResponse, error) {
	operator, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	id, err := httpapi.PreferenceTargetID(r.ThreadId)
	if err != nil {
		return nil, err
	}
	if r.SeenChange <= 0 {
		return nil, status.Error(codes.InvalidArgument, "Expected a positive change number")
	}
	scope := metadatastore.OperatorScope{Operator: operator, ThreadID: id}
	if err := h.store.AdvanceThreadSeen(ctx, scope, r.SeenChange); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save read position", err)
	}
	return &apppb.MarkThreadSeenResponse{}, nil
}

func (h *Handler) SetThreadTitle(ctx context.Context, r *apppb.SetThreadTitleRequest) (*apppb.SetThreadTitleResponse, error) {
	operator, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	id, err := httpapi.PreferenceTargetID(r.ThreadId)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(r.Title)
	if utf8.RuneCountInString(title) > 200 || strings.ContainsRune(title, 0) {
		return nil, status.Error(codes.InvalidArgument, "Invalid Thread title")
	}
	scope := metadatastore.OperatorScope{Operator: operator, ThreadID: id}
	if err := h.store.SetThreadTitle(ctx, scope, title); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save Thread title", err)
	}
	return &apppb.SetThreadTitleResponse{}, nil
}
