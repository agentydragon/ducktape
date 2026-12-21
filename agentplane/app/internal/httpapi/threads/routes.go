package threads

import (
	"context"
	"errors"
	"io"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// RegisterRoutes mounts Connect handlers behind the app's authentication boundary.
func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) error {
	httpapi.RegisterUnary(server, apppb.AppService_GetThreadMetadata_FullMethodName, h.GetThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_RenameThread_FullMethodName, h.RenameThread, false)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadMetadata_FullMethodName, h.ListThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_AcknowledgeCommandNotice_FullMethodName, h.AcknowledgeCommandNotice, true)
	httpapi.RegisterUnary(server, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName, h.BatchGetCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, h.ListCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListDraftThreads_FullMethodName, h.ListDraftThreads, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadDrafts_FullMethodName, h.ListThreadDrafts, true)
	httpapi.RegisterUnary(server, apppb.AppService_WriteThreadDraft_FullMethodName, h.WriteThreadDraft, true)
	const watch = apppb.AppService_WatchThreadMetadata_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+watch, connect.NewServerStreamHandler(watch, h.connectWatch), false)
	return nil
}

func (h *Handler) subscribeThreadMetadata() (<-chan struct{}, func(), error) {
	if h.updates == nil {
		return nil, nil, status.Error(codes.Unavailable, "Thread metadata updates are unavailable")
	}
	updates, unsubscribe, err := h.updates.Subscribe(threadstore.UpdatesChannel)
	if err != nil {
		return nil, nil, status.Error(codes.Internal, "subscribe to Thread metadata updates")
	}
	return updates, unsubscribe, nil
}

func (h *Handler) connectWatch(ctx context.Context, _ *connect.Request[apppb.WatchThreadMetadataRequest], stream *connect.ServerStream[apppb.WatchThreadMetadataResponse]) error {
	next, unsubscribe := h.metadataReceiver(ctx)
	defer unsubscribe()
	for {
		frame, err := next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return httpapi.ConnectError(err)
		}
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
}

// Subscribe before the first frame so changes during the initial refresh wake the client.
func (h *Handler) metadataReceiver(ctx context.Context) (func() (*apppb.WatchThreadMetadataResponse, error), func()) {
	updates, unsubscribe, err := h.subscribeThreadMetadata()
	if err != nil {
		return func() (*apppb.WatchThreadMetadataResponse, error) { return nil, err }, func() {}
	}
	initial := true
	return func() (*apppb.WatchThreadMetadataResponse, error) {
		if !initial {
			select {
			case <-ctx.Done():
				return nil, status.FromContextError(ctx.Err()).Err()
			case <-h.drainDone:
				return nil, io.EOF
			case <-updates:
			}
		}
		initial = false
		return &apppb.WatchThreadMetadataResponse{
			Changed: &emptypb.Empty{}, UpdatesConnected: h.updates.Connected(),
		}, nil
	}, unsubscribe
}
