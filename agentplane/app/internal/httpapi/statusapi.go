package httpapi

import (
	"context"
	"time"

	"connectrpc.com/connect"

	"github.com/agentydragon/ducktape/agentplane/app/internal/journalcache"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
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
}

func (h *SystemStatusHandler) GetSystemStatus(ctx context.Context, _ *apppb.GetSystemStatusRequest) (*apppb.GetSystemStatusResponse, error) {
	components, err := h.checkAll(ctx)
	if err != nil {
		return nil, err
	}
	return &apppb.GetSystemStatusResponse{Components: components}, nil
}

func (h *SystemStatusHandler) checkAll(ctx context.Context) ([]*apppb.SystemComponentStatus, error) {
	if h.systemStatus == nil {
		return nil, grpcstatus.Error(codes.Unavailable, "System status checker is not configured")
	}

	components := h.systemStatus.CheckAll(ctx)
	statuses := make([]*apppb.SystemComponentStatus, 0, len(components))
	for _, component := range components {
		state := apppb.SystemComponentState_SYSTEM_COMPONENT_STATE_DOWN
		if component.State == "ok" {
			state = apppb.SystemComponentState_SYSTEM_COMPONENT_STATE_OK
		}
		statuses = append(statuses, &apppb.SystemComponentStatus{
			JournalStore: component.JournalStore, Name: component.Name, State: state, Detail: component.Detail,
			CheckedAt: timestamppb.New(component.CheckedAt),
		})
	}
	return statuses, nil
}

func (h *SystemStatusHandler) watchHealth(ctx context.Context, _ *connect.Request[apppb.WatchSystemStatusRequest], stream *connect.ServerStream[apppb.WatchSystemStatusResponse]) error {
	for {
		components, err := h.checkAll(ctx)
		if err != nil {
			return ConnectError(err)
		}
		if err := stream.Send(&apppb.WatchSystemStatusResponse{Components: components}); err != nil {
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

func (h *SystemStatusHandler) watchJournal(ctx context.Context, _ *connect.Request[apppb.WatchJournalStatsRequest], stream *connect.ServerStream[apppb.WatchJournalStatsResponse]) error {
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
