package metadata

import (
	"context"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	metadatastore "github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// RegisterRoutes mounts Connect handlers behind the app's authentication boundary.
func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) {
	httpapi.RegisterUnary(server, apppb.AppService_GetSessionMetadata_FullMethodName, h.GetSessionMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_RenameSession_FullMethodName, h.RenameSession, false)
	httpapi.RegisterUnary(server, apppb.AppService_AcknowledgeCommandNotice_FullMethodName, h.AcknowledgeCommandNotice, true)
	httpapi.RegisterUnary(server, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName, h.BatchGetCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, h.ListCommandNoticeAcknowledgements, true)
	const threadStates = apppb.AppService_WatchOperatorThreadStates_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+threadStates, connect.NewServerStreamHandler(threadStates, h.watchOperatorThreadStates), true)
	httpapi.RegisterUnary(server, apppb.AppService_MarkThreadSeen_FullMethodName, h.MarkThreadSeen, true)
	httpapi.RegisterUnary(server, apppb.AppService_SetThreadTitle_FullMethodName, h.SetThreadTitle, true)
	const watch = apppb.AppService_WatchSessionMetadata_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+watch, connect.NewServerStreamHandler(watch, h.connectWatch), false)
}

func (h *Handler) subscribeSessionMetadata(ctx context.Context) (<-chan struct{}, func(), error) {
	if h.updates == nil {
		return nil, nil, status.Error(codes.Unavailable, "Session metadata updates are unavailable")
	}
	updates, unsubscribe, err := h.updates.Subscribe(metadatastore.SessionMetadataChannel)
	if err != nil {
		return nil, nil, rpcerror.Fail(ctx, codes.Internal, "subscribe to Session metadata updates", err)
	}
	return updates, unsubscribe, nil
}

func (h *Handler) connectWatch(ctx context.Context, _ *connect.Request[apppb.WatchSessionMetadataRequest], stream *connect.ServerStream[apppb.WatchSessionMetadataResponse]) error {
	// Subscribe before the first read so a change made during it wakes another read.
	updates, unsubscribe, err := h.subscribeSessionMetadata(ctx)
	if err != nil {
		return httpapi.ConnectError(err)
	}
	defer unsubscribe()
	shown := make(map[string]*apppb.SessionMetadata)
	for {
		// Every change of the listener state wakes this loop, so either order of the two reads is current.
		connected := h.updates.Connected()
		rows, err := h.readSessionMetadata(ctx)
		if err != nil {
			return httpapi.ConnectError(rpcerror.Fail(ctx, codes.Internal, "list Session metadata", err))
		}
		for _, row := range rows {
			if held, ok := shown[row.GetSessionId()]; ok && proto.Equal(held, row) {
				continue
			}
			shown[row.GetSessionId()] = row
			if err := stream.Send(&apppb.WatchSessionMetadataResponse{
				Frame: &apppb.WatchSessionMetadataResponse_Upsert{Upsert: row}, UpdatesConnected: connected,
			}); err != nil {
				return err
			}
		}
		if err := stream.Send(&apppb.WatchSessionMetadataResponse{
			Frame: &apppb.WatchSessionMetadataResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}, UpdatesConnected: connected,
		}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return httpapi.ConnectError(status.FromContextError(ctx.Err()).Err())
		case <-h.drainDone:
			return stream.Send(&apppb.WatchSessionMetadataResponse{
				Frame:            &apppb.WatchSessionMetadataResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
				UpdatesConnected: h.updates.Connected(),
			})
		case <-updates:
		}
	}
}

func (h *Handler) watchOperatorThreadStates(ctx context.Context, _ *connect.Request[apppb.WatchOperatorThreadStatesRequest], stream *connect.ServerStream[apppb.WatchOperatorThreadStatesResponse]) error {
	op, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return httpapi.ConnectError(err)
	}
	if h.updates == nil {
		return httpapi.ConnectError(status.Error(codes.Unavailable, "Operator thread state changes unavailable"))
	}
	// Subscribe before the snapshot so commits during the read wake the next pass.
	changes, stop, err := h.updates.SubscribeKey(metadatastore.OperatorThreadStateChannel, preferences.OperatorKey(op))
	if err != nil {
		return httpapi.ConnectError(rpcerror.Fail(ctx, codes.Unavailable, "Subscribe to Operator thread state", err))
	}
	defer stop()
	var shown map[string]metadatastore.OperatorThreadState
	for {
		if !h.updates.Connected() {
			return httpapi.ConnectError(status.Error(codes.Unavailable, "Operator thread state listener disconnected"))
		}
		threadStates, err := h.store.OperatorThreadStates(ctx, op)
		if err != nil {
			return httpapi.ConnectError(rpcerror.Fail(ctx, codes.Unavailable, "Read Operator thread state", err))
		}
		for id, state := range threadStates {
			if prev, ok := shown[id]; ok && prev == state {
				continue
			}
			row := &apppb.OperatorThreadState{ThreadId: id, SeenChange: state.SeenChange, Title: state.Title}
			if err := stream.Send(&apppb.WatchOperatorThreadStatesResponse{Frame: &apppb.WatchOperatorThreadStatesResponse_Upsert{Upsert: row}}); err != nil {
				return err
			}
		}
		shown = threadStates
		if err := stream.Send(&apppb.WatchOperatorThreadStatesResponse{Frame: &apppb.WatchOperatorThreadStatesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.drainDone:
			return stream.Send(&apppb.WatchOperatorThreadStatesResponse{Frame: &apppb.WatchOperatorThreadStatesResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
		case <-changes:
		}
	}
}
