package threads

import (
	"context"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// These are private preferences. They neither expose Thread existence nor grant access.
func (h *Handler) BatchGetThreadPreferences(ctx context.Context, r *apppb.BatchGetThreadPreferencesRequest) (*apppb.BatchGetThreadPreferencesResponse, error) {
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
	prefs, err := h.store.ThreadPreferences(ctx, operator, ids)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not load Thread preferences", err)
	}
	result := make(map[string]*apppb.ThreadPreference, len(prefs))
	for id, pref := range prefs {
		result[id] = &apppb.ThreadPreference{Title: pref.Title, SeenChange: pref.SeenChange}
	}
	return &apppb.BatchGetThreadPreferencesResponse{Preferences: result}, nil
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

func (h *Handler) SetThreadTitle(ctx context.Context, r *apppb.SetThreadTitleRequest) (*apppb.SetThreadTitleResponse, error) {
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	id, err := threadTargetID(r.ThreadId)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(r.Title)
	if utf8.RuneCountInString(title) > 200 || strings.ContainsRune(title, 0) {
		return nil, status.Error(codes.InvalidArgument, "Invalid Thread title")
	}
	scope := threadstore.OperatorScope{Operator: operator, ThreadID: id}
	if err := h.store.SetThreadTitle(ctx, scope, title); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save Thread title", err)
	}
	return &apppb.SetThreadTitleResponse{}, nil
}
