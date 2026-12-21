package threads

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// RegisterRoutes mounts the gateway and Connect handlers behind the app's authentication boundary.
func (h *Handler) RegisterRoutes(server httpapi.RouteRegistrar) error {
	mux := runtime.NewServeMux(runtime.WithErrorHandler(httpapi.AppServiceGatewayError))
	if err := apppb.RegisterAppServiceHandlerServer(context.Background(), mux, h); err != nil {
		return fmt.Errorf("register generated Thread Metadata gateway: %w", err)
	}
	gateway := http.StripPrefix("/upstream/app", mux)
	httpapi.RegisterUnary(server, apppb.AppService_GetThreadMetadata_FullMethodName, h.GetThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_RenameThread_FullMethodName, h.RenameThread, false)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadMetadata_FullMethodName, h.ListThreadMetadata, false)
	httpapi.RegisterUnary(server, apppb.AppService_AcknowledgeCommandNotice_FullMethodName, h.AcknowledgeCommandNotice, true)
	httpapi.RegisterUnary(server, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName, h.BatchGetCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, h.ListCommandNoticeAcknowledgements, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListDraftThreads_FullMethodName, h.ListDraftThreads, true)
	httpapi.RegisterUnary(server, apppb.AppService_ListThreadDrafts_FullMethodName, h.ListThreadDrafts, true)
	httpapi.RegisterUnary(server, apppb.AppService_WriteThreadDraft_FullMethodName, h.WriteThreadDraft, true)
	server.RegisterRawRoute("GET /upstream/app/v1/threads", gateway, false)
	server.RegisterRawRoute("GET /upstream/app/v1/threads/{thread_id}", gateway, false)
	server.RegisterRawRoute("PATCH /upstream/app/v1/threads/{thread_id}", gateway, false)
	// These preferences are shared between operator browsers. Workload credentials cannot
	// inspect which notices the operator has read or suppress their display.
	server.RegisterRawRoute("POST /upstream/app/v1/threads/{thread_id}/notice-acknowledgements", gateway, true)
	server.RegisterRawRoute("POST /upstream/app/v1/threads/{thread_id}/notice-acknowledgements:batchGet", gateway, true)
	server.RegisterRawRoute("GET /upstream/app/v1/threads/{thread_id}/notice-acknowledgements", gateway, true)
	for _, route := range []string{"GET /upstream/app/v1/draft-threads", "GET /upstream/app/v1/threads/{thread_id}/drafts", "POST /upstream/app/v1/threads/{thread_id}/drafts"} {
		server.RegisterRawRoute(route, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			gateway.ServeHTTP(w, r)
		}), true)
	}
	// grpc-gateway's in-process registration supports unary calls only. Forward the same typed
	// watch through its standard stream encoder, without a local gRPC listener or transport.
	server.RegisterRawRoute("GET /upstream/app/v1/threads:watch", h.watchHandler(mux), false)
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

func (h *Handler) watchHandler(mux *runtime.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		ctx := runtime.NewServerMetadataContext(request.Context(), runtime.ServerMetadata{})
		_, marshaler := runtime.MarshalerForRequest(mux, request)
		next, unsubscribe := h.metadataReceiver(ctx)
		defer unsubscribe()
		runtime.ForwardResponseStream(ctx, mux, marshaler, w, request, func() (proto.Message, error) {
			return next()
		})
	})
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
