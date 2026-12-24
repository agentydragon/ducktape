package httpapi

import (
	"context"
	"time"

	"connectrpc.com/connect"

	"github.com/agentydragon/ducktape/agentplane/app/internal/journalcache"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/status"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SystemStatusHandler serves app dependency health through its generated AppService route.
type SystemStatusHandler struct {
	systemStatus *status.Checker
	stats        *journalcache.Cache
	drain        <-chan struct{}
}

// NewSystemStatusHandler creates a handler backed by the app's dependency health checks.
func NewSystemStatusHandler(systemStatus *status.Checker, stats *journalcache.Cache, drain <-chan struct{}) *SystemStatusHandler {
	return &SystemStatusHandler{systemStatus: systemStatus, stats: stats, drain: drain}
}

// RegisterRoutes mounts the generated AppService system-status route.
func (h *SystemStatusHandler) RegisterRoutes(server RouteRegistrar) {
	const health = apppb.AppService_WatchSystemStatus_FullMethodName
	const journal = apppb.AppService_WatchJournalStats_FullMethodName
	server.RegisterRawRoute("POST /upstream/app"+health, connect.NewServerStreamHandler(health, h.watchHealth), false)
	server.RegisterRawRoute("POST /upstream/app"+journal, connect.NewServerStreamHandler(journal, h.watchJournal), false)
	RegisterUnary(server, apppb.AppService_GetSystemStatus_FullMethodName, h.GetSystemStatus, false)
	RegisterUnary(server, apppb.AppService_GetJournalStats_FullMethodName, h.GetJournalStats, false)
}

func (h *SystemStatusHandler) GetJournalStats(context.Context, *apppb.GetJournalStatsRequest) (*apppb.GetJournalStatsResponse, error) {
	return h.stats.Snapshot(), nil
}

func (h *SystemStatusHandler) GetSystemStatus(ctx context.Context, _ *apppb.GetSystemStatusRequest) (*apppb.GetSystemStatusResponse, error) {
	if h.systemStatus == nil {
		return nil, grpcstatus.Error(codes.Unavailable, "System status checker is not configured")
	}

	components := h.systemStatus.CheckAll(ctx)
	response := &apppb.GetSystemStatusResponse{Components: make([]*apppb.SystemComponentStatus, 0, len(components))}
	for _, component := range components {
		state := apppb.SystemComponentState_SYSTEM_COMPONENT_STATE_DOWN
		if component.State == "ok" {
			state = apppb.SystemComponentState_SYSTEM_COMPONENT_STATE_OK
		}
		response.Components = append(response.Components, &apppb.SystemComponentStatus{
			JournalStore: component.JournalStore, Name: component.Name, State: state, Detail: component.Detail,
			CheckedAt: timestamppb.New(component.CheckedAt),
		})
	}
	return response, nil
}

func (h *SystemStatusHandler) watchHealth(ctx context.Context, request *connect.Request[apppb.GetSystemStatusRequest], stream *connect.ServerStream[apppb.GetSystemStatusResponse]) error {
	for {
		result, err := h.GetSystemStatus(ctx, request.Msg)
		if err != nil {
			return ConnectError(err)
		}
		if err := stream.Send(result); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.drain:
			return nil
		case <-time.After(15 * time.Second):
		}
	}
}

func (h *SystemStatusHandler) watchJournal(ctx context.Context, _ *connect.Request[apppb.GetJournalStatsRequest], stream *connect.ServerStream[apppb.GetJournalStatsResponse]) error {
	for {
		changes := h.stats.Changes()
		if err := stream.Send(h.stats.Snapshot()); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.drain:
			return nil
		case <-changes:
		}
	}
}
