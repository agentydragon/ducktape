package threads

import (
	"context"
	"errors"
	"strings"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type DraftStore interface {
	DraftTargetIDs(context.Context, threadstore.Operator) ([]string, error)
	ListDrafts(context.Context, threadstore.OperatorScope) ([]threadstore.Draft, error)
	WriteDraft(context.Context, threadstore.OperatorScope, uuid.UUID, uuid.UUID, string) (bool, error)
	WriteDraftSequence(context.Context, threadstore.OperatorScope, uuid.UUID, uuid.UUID, uuid.UUID, string) (bool, error)
}

func (h *Handler) ListDraftPresence(ctx context.Context, _ *apppb.ListDraftPresenceRequest) (*apppb.ListDraftPresenceResponse, error) {
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := h.store.DraftTargetIDs(ctx, operator)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not list draft presence", err)
	}
	result := &apppb.ListDraftPresenceResponse{AccountKey: threadstore.OperatorKey(operator)}
	for _, id := range ids {
		if _, err := h.requireSession(ctx, id); err != nil {
			switch status.Code(err) {
			case codes.PermissionDenied, codes.NotFound:
				continue
			default:
				return nil, err
			}
		}
		result.SessionIds = append(result.SessionIds, id)
	}
	result.AuthoredThreadIds, err = h.store.DraftTargetIDs(ctx, threadstore.Operator{Subject: result.AccountKey})
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not list authored draft presence", err)
	}
	return result, nil
}

// An authored Thread can exist without any Session. Its drafts are private
// operator preferences; reading them neither reads nor grants access to messages.
func (h *Handler) draftScope(ctx context.Context, attachment *apppb.DraftAttachment) (threadstore.OperatorScope, string, error) {
	switch target := attachment.GetTarget().(type) {
	case *apppb.DraftAttachment_SessionId:
		scope, err := h.operatorScope(ctx, target.SessionId)
		return scope, threadstore.OperatorKey(scope.Operator), err
	case *apppb.DraftAttachment_AuthoredThreadId:
		return authoredDraftScope(ctx, target.AuthoredThreadId)
	default:
		return threadstore.OperatorScope{}, "", status.Error(codes.InvalidArgument, "Specify a draft attachment")
	}
}

func authoredDraftScope(ctx context.Context, authored string) (threadstore.OperatorScope, string, error) {
	id, err := threadTargetID(authored)
	if err != nil {
		return threadstore.OperatorScope{}, "", err
	}
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return threadstore.OperatorScope{}, "", err
	}
	account := threadstore.OperatorKey(operator)
	// Reserve the empty issuer (rejected by verifiedOperator) for authored
	// drafts. Even identical Thread and Session UUIDs have disjoint revision,
	// replay and presence keys. The account digest includes issuer and subject.
	return threadstore.OperatorScope{ThreadID: id, Operator: threadstore.Operator{Subject: account}}, account, nil
}

func (h *Handler) ListThreadDrafts(ctx context.Context, request *apppb.ListThreadDraftsRequest) (*apppb.ListThreadDraftsResponse, error) {
	scope, account, err := h.draftScope(ctx, request.GetAttachment())
	if err != nil {
		return nil, err
	}
	drafts, err := h.store.ListDrafts(ctx, scope)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not list drafts", err)
	}
	response := &apppb.ListThreadDraftsResponse{AccountKey: account}
	for _, d := range drafts {
		response.Drafts = append(response.Drafts, &apppb.ThreadDraft{
			RevisionId: d.RevisionID.String(), Text: d.Text, UpdatedAt: timestamppb.New(d.UpdatedAt),
		})
	}
	return response, nil
}

func (h *Handler) WriteThreadDraft(ctx context.Context, request *apppb.WriteThreadDraftRequest) (*apppb.WriteThreadDraftResponse, error) {
	scope, account, err := h.draftScope(ctx, request.GetAttachment())
	if err != nil {
		return nil, err
	}
	if request.GetAccountKey() != account {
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
		if parseErr != nil || revision == uuid.Nil || revision == base || (body == "" && base == uuid.Nil) || (body != "" && revision.Version() != 8) {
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
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save draft", err)
	}
	return &apppb.WriteThreadDraftResponse{Separated: separated}, nil
}
