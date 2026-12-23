package threads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type DraftStore interface {
	DraftThreads(context.Context, threadstore.Operator) ([]string, error)
	ListDrafts(context.Context, threadstore.OperatorScope) ([]threadstore.Draft, error)
	WriteDraft(context.Context, threadstore.OperatorScope, uuid.UUID, uuid.UUID, string) (bool, error)
	WriteDraftSequence(context.Context, threadstore.OperatorScope, uuid.UUID, uuid.UUID, uuid.UUID, string) (bool, error)
}

func draftAccountKey(operator threadstore.Operator) string {
	data, _ := json.Marshal([2]string{operator.Issuer, operator.Subject})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) ListDraftThreads(ctx context.Context, _ *apppb.ListDraftThreadsRequest) (*apppb.ListDraftThreadsResponse, error) {
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := h.store.DraftThreads(ctx, operator)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Could not list draft presence")
	}
	result := &apppb.ListDraftThreadsResponse{AccountKey: draftAccountKey(operator)}
	for _, id := range ids {
		if _, err := h.requireSession(ctx, id); err != nil {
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

// An authored Thread can exist without any Session. Its drafts are private
// operator preferences; reading them neither reads nor grants access to messages.
func (h *Handler) draftScope(ctx context.Context, attachment *apppb.DraftAttachment) (threadstore.OperatorScope, string, error) {
	switch target := attachment.GetTarget().(type) {
	case *apppb.DraftAttachment_SessionId:
		scope, err := h.operatorScope(ctx, target.SessionId)
		return scope, draftAccountKey(scope.Operator), err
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
	account := draftAccountKey(operator)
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
		return nil, status.Error(codes.Unavailable, "Could not list drafts")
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
		return nil, status.Error(codes.Unavailable, "Could not save draft")
	}
	return &apppb.WriteThreadDraftResponse{Separated: separated}, nil
}
