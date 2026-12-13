package threads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type DraftStore interface {
	DraftThreads(context.Context, string, string) ([]string, error)
	ListDrafts(context.Context, threadstore.NoticeScope) ([]threadstore.Draft, error)
	WriteDraft(context.Context, threadstore.NoticeScope, uuid.UUID, uuid.UUID, string) (bool, error)
	WriteDraftSequence(context.Context, threadstore.NoticeScope, uuid.UUID, uuid.UUID, uuid.UUID, string) (bool, error)
}

func draftAccountKey(scope threadstore.NoticeScope) string {
	data, _ := json.Marshal([2]string{scope.Issuer, scope.Subject})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) ListDraftThreads(ctx context.Context, _ *emptypb.Empty) (*apppb.DraftThreads, error) {
	caller, ok := auth.CallerFromContext(ctx)
	if !ok || caller.Kind != auth.CallerOperator || caller.Issuer == "" || caller.Subject == "" {
		return nil, status.Error(codes.Unauthenticated, "Verified operator identity is required")
	}
	ids, err := h.store.DraftThreads(ctx, caller.Issuer, caller.Subject)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Could not list draft presence")
	}
	result := &apppb.DraftThreads{AccountKey: draftAccountKey(threadstore.NoticeScope{Issuer: caller.Issuer, Subject: caller.Subject})}
	for _, id := range ids {
		if _, err := h.noticeScope(ctx, id); err != nil {
			switch status.Code(err) {
			case codes.PermissionDenied, codes.NotFound:
				continue
			default:
				return nil, err
			}
		}
		result.ThreadIds = append(result.ThreadIds, id)
	}
	return result, nil
}

func (h *Handler) ListThreadDrafts(ctx context.Context, request *apppb.ThreadMetadataTarget) (*apppb.ThreadDrafts, error) {
	scope, err := h.noticeScope(ctx, request.GetThreadId())
	if err != nil {
		return nil, err
	}
	drafts, err := h.store.ListDrafts(ctx, scope)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Could not list drafts")
	}
	response := &apppb.ThreadDrafts{AccountKey: draftAccountKey(scope)}
	for _, d := range drafts {
		response.Drafts = append(response.Drafts, &apppb.ThreadDraft{
			RevisionId: d.RevisionID.String(), Text: d.Text, UpdatedAt: timestamppb.New(d.UpdatedAt),
		})
	}
	return response, nil
}

func (h *Handler) WriteThreadDraft(ctx context.Context, request *apppb.WriteThreadDraftRequest) (*apppb.WriteThreadDraftResponse, error) {
	scope, err := h.noticeScope(ctx, request.GetThreadId())
	if err != nil {
		return nil, err
	}
	if request.GetAccountKey() != draftAccountKey(scope) {
		return nil, status.Error(codes.PermissionDenied, "Draft belongs to a different operator")
	}
	base := uuid.Nil
	if request.GetBaseRevisionId() != "" {
		base, err = uuid.Parse(request.GetBaseRevisionId())
		if err != nil || base == uuid.Nil {
			return nil, status.Error(codes.InvalidArgument, "Invalid base draft revision")
		}
	}
	body := request.GetText()
	if len(body) > 262144 || strings.ContainsRune(body, 0) {
		return nil, status.Error(codes.InvalidArgument, "Invalid draft revision or text")
	}
	var separated bool
	if sequence := request.GetSequence(); sequence != nil {
		first, firstErr := uuid.Parse(sequence.GetFirstRevisionId())
		last, lastErr := uuid.Parse(sequence.GetLastRevisionId())
		if firstErr != nil || lastErr != nil || request.GetRevisionId() != "" {
			return nil, status.Error(codes.InvalidArgument, "Invalid draft revision sequence")
		}
		separated, err = h.store.WriteDraftSequence(ctx, scope, base, first, last, body)
	} else {
		revision, parseErr := uuid.Parse(request.GetRevisionId())
		if parseErr != nil || revision == uuid.Nil || revision == base || (body == "" && base == uuid.Nil) {
			return nil, status.Error(codes.InvalidArgument, "Invalid draft revision or text")
		}
		separated, err = h.store.WriteDraft(ctx, scope, base, revision, body)
	}
	if errors.Is(err, threadstore.ErrDraftSequenceInvalid) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if errors.Is(err, threadstore.ErrDraftSequenceOverlap) {
		return nil, status.Error(codes.Aborted, "Retry the original draft revisions individually")
	}
	if errors.Is(err, threadstore.ErrDraftBaseUnknown) {
		return nil, status.Error(codes.FailedPrecondition, "Base draft revision has not been saved")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Could not save draft")
	}
	return &apppb.WriteThreadDraftResponse{Separated: separated}, nil
}
