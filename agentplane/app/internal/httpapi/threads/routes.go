package threads

import (
	"context"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// RegisterRoutes mounts Connect handlers behind the app's authentication boundary.
func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) {
	httpapi.RegisterUnary(server, apppb.AppService_GetThreadMetadata_FullMethodName, h.GetThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_RenameThread_FullMethodName, h.RenameThread, false)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadMetadata_FullMethodName, h.ListThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_AcknowledgeCommandNotice_FullMethodName, h.AcknowledgeCommandNotice, true)
	httpapi.RegisterUnary(server, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName, h.BatchGetCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, h.ListCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListDraftThreads_FullMethodName, h.ListDraftThreads, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadDrafts_FullMethodName, h.ListThreadDrafts, true)
	httpapi.RegisterUnary(server, apppb.AppService_WriteThreadDraft_FullMethodName, h.WriteThreadDraft, true)
	const drafts = apppb.AppService_WatchDraftChanges_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+drafts, connect.NewServerStreamHandler(drafts, h.watchDrafts), true)
	const watch = apppb.AppService_WatchThreadMetadata_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+watch, connect.NewServerStreamHandler(watch, h.connectWatch), false)
}

func (h *Handler) subscribeThreadMetadata(ctx context.Context) (<-chan struct{}, func(), error) {
	if h.updates == nil {
		return nil, nil, status.Error(codes.Unavailable, "Thread metadata updates are unavailable")
	}
	updates, unsubscribe, err := h.updates.Subscribe(threadstore.UpdatesChannel)
	if err != nil {
		return nil, nil, rpcerror.Withhold(ctx, codes.Internal, "subscribe to Thread metadata updates", err)
	}
	return updates, unsubscribe, nil
}

func (h *Handler) connectWatch(ctx context.Context, _ *connect.Request[apppb.WatchThreadMetadataRequest], stream *connect.ServerStream[apppb.WatchThreadMetadataResponse]) error {
	// Subscribe before the first invalidation so changes during the refresh wake the client.
	updates, unsubscribe, err := h.subscribeThreadMetadata(ctx)
	if err != nil {
		return httpapi.ConnectError(err)
	}
	defer unsubscribe()
	for {
		if err := stream.Send(&apppb.WatchThreadMetadataResponse{
			Changed: &emptypb.Empty{}, UpdatesConnected: h.updates.Connected(),
		}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return httpapi.ConnectError(status.FromContextError(ctx.Err()).Err())
		case <-h.drainDone:
			return nil
		case <-updates:
		}
	}
}

func (h *Handler) watchDrafts(ctx context.Context, request *connect.Request[apppb.WatchDraftChangesRequest], stream *connect.ServerStream[apppb.WatchDraftChangesResponse]) error {
	op, err := verifiedOperator(ctx)
	if err != nil {
		return httpapi.ConnectError(err)
	}
	key := threadstore.DraftAccountKey(op)
	if a := request.Msg.GetAttachment(); a != nil {
		scope, _, err := h.draftScope(ctx, a)
		if err != nil {
			return httpapi.ConnectError(err)
		}
		key = threadstore.DraftKey(scope)
	}
	if h.updates == nil {
		return httpapi.ConnectError(status.Error(codes.Unavailable, "Draft changes unavailable"))
	}
	changes, stop, err := h.updates.SubscribeKey(threadstore.DraftChannel, key)
	if err != nil {
		return httpapi.ConnectError(rpcerror.Withhold(ctx, codes.Unavailable, "Draft changes unavailable", err))
	}
	defer stop()
	for {
		if !h.updates.Connected() {
			return httpapi.ConnectError(status.Error(codes.Unavailable, "Draft listener disconnected"))
		}
		if err := stream.Send(&apppb.WatchDraftChangesResponse{}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.drainDone:
			return nil
		case <-changes:
		}
	}
}
