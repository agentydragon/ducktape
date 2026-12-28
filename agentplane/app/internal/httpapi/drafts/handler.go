// Package drafts serves private drafts for Sessions and authored Threads.
package drafts

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	draftstore "github.com/agentydragon/ducktape/agentplane/app/internal/drafts"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Updates interface {
	SubscribeKey(string, ...string) (<-chan struct{}, func(), error)
	Connected() bool
}

type Handler struct {
	Store      Store
	Dispatcher httpapi.SessionReader
	Updates    Updates
	DrainDone  <-chan struct{}
}

func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) {
	httpapi.RegisterUnary(server, apppb.AppService_ListDraftPresence_FullMethodName, h.ListDraftPresence, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadDrafts_FullMethodName, h.ListThreadDrafts, true)
	httpapi.RegisterUnary(server, apppb.AppService_WriteThreadDraft_FullMethodName, h.WriteThreadDraft, true)
	const watch = apppb.AppService_WatchDraftChanges_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+watch, connect.NewServerStreamHandler(watch, h.watchDrafts), true)
}

type Store interface {
	DraftTargetIDs(context.Context, draftstore.Namespace) ([]string, error)
	ListDrafts(context.Context, draftstore.Scope) ([]draftstore.Draft, error)
	WriteDraft(context.Context, draftstore.Scope, uuid.UUID, uuid.UUID, string) (bool, error)
	WriteDraftSequence(context.Context, draftstore.Scope, uuid.UUID, uuid.UUID, uuid.UUID, string) (bool, error)
}

func (h *Handler) ListDraftPresence(ctx context.Context, _ *apppb.ListDraftPresenceRequest) (*apppb.ListDraftPresenceResponse, error) {
	operator, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := h.Store.DraftTargetIDs(ctx, draftstore.Namespace{Operator: operator, Kind: draftstore.Session})
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not list draft presence", err)
	}
	result := &apppb.ListDraftPresenceResponse{AccountKey: preferences.OperatorKey(operator)}
	for _, id := range ids {
		if _, err := httpapi.RequireSession(ctx, h.Dispatcher, id); err != nil {
			switch status.Code(err) {
			case codes.PermissionDenied, codes.NotFound:
				continue
			default:
				return nil, err
			}
		}
		result.SessionIds = append(result.SessionIds, id)
	}
	result.AuthoredThreadIds, err = h.Store.DraftTargetIDs(ctx, draftstore.Namespace{Operator: operator, Kind: draftstore.AuthoredThread})
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not list authored draft presence", err)
	}
	return result, nil
}

// An authored Thread can exist without any Session. Its drafts are private
// operator preferences; reading them neither reads nor grants access to messages.
func (h *Handler) draftScope(ctx context.Context, attachment *apppb.DraftAttachment) (draftstore.Scope, string, error) {
	var kind draftstore.TargetKind
	var id uuid.UUID
	var err error
	switch target := attachment.GetTarget().(type) {
	case *apppb.DraftAttachment_SessionId:
		kind = draftstore.Session
		id, err = httpapi.RequireSession(ctx, h.Dispatcher, target.SessionId)
	case *apppb.DraftAttachment_AuthoredThreadId:
		// Private operator drafts neither require a Session nor grant access to messages.
		kind = draftstore.AuthoredThread
		id, err = httpapi.PreferenceTargetID(target.AuthoredThreadId)
	default:
		return draftstore.Scope{}, "", status.Error(codes.InvalidArgument, "Specify a draft attachment")
	}
	if err != nil {
		return draftstore.Scope{}, "", err
	}
	op, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return draftstore.Scope{}, "", err
	}
	scope := draftstore.Scope{Namespace: draftstore.Namespace{Operator: op, Kind: kind}, TargetID: id}
	return scope, preferences.OperatorKey(op), nil
}

func (h *Handler) ListThreadDrafts(ctx context.Context, request *apppb.ListThreadDraftsRequest) (*apppb.ListThreadDraftsResponse, error) {
	scope, account, err := h.draftScope(ctx, request.GetAttachment())
	if err != nil {
		return nil, err
	}
	drafts, err := h.Store.ListDrafts(ctx, scope)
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
		separated, err = h.Store.WriteDraftSequence(ctx, scope, base, first, last, body)
	} else {
		revision, parseErr := uuid.Parse(request.GetRevisionId())
		if parseErr != nil || revision == uuid.Nil || revision == base || (body == "" && base == uuid.Nil) || (body != "" && revision.Version() != 8) {
			return nil, status.Error(codes.InvalidArgument, "Invalid draft revision or text")
		}
		separated, err = h.Store.WriteDraft(ctx, scope, base, revision, body)
	}
	if errors.Is(err, draftstore.ErrDraftSequenceInvalid) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if errors.Is(err, draftstore.ErrDraftSequenceOverlap) {
		return nil, status.Error(codes.Aborted, "Retry the original draft revisions individually")
	}
	if errors.Is(err, draftstore.ErrDraftBaseUnknown) {
		return nil, status.Error(codes.FailedPrecondition, "Base draft revision has not been saved")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Could not save draft", err)
	}
	return &apppb.WriteThreadDraftResponse{Separated: separated}, nil
}

func (h *Handler) watchDrafts(ctx context.Context, request *connect.Request[apppb.WatchDraftChangesRequest], stream *connect.ServerStream[apppb.WatchDraftChangesResponse]) error {
	op, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return httpapi.ConnectError(err)
	}
	key := preferences.OperatorKey(op)
	if a := request.Msg.GetAttachment(); a != nil {
		scope, _, err := h.draftScope(ctx, a)
		if err != nil {
			return httpapi.ConnectError(err)
		}
		key = draftstore.DraftKey(scope)
	}
	if h.Updates == nil {
		return httpapi.ConnectError(status.Error(codes.Unavailable, "Draft changes unavailable"))
	}
	changes, stop, err := h.Updates.SubscribeKey(draftstore.DraftChannel, key)
	if err != nil {
		return httpapi.ConnectError(rpcerror.Fail(ctx, codes.Unavailable, "Draft changes unavailable", err))
	}
	defer stop()
	for {
		if !h.Updates.Connected() {
			return httpapi.ConnectError(status.Error(codes.Unavailable, "Draft listener disconnected"))
		}
		if err := stream.Send(&apppb.WatchDraftChangesResponse{}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.DrainDone:
			return nil
		case <-changes:
		}
	}
}
