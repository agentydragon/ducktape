package service

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

const runtimeAssignmentChunk = 64

// checkRuntimeAssignmentCaller keeps workload identities and delegated service calls out of this diagnostic API.
func checkRuntimeAssignmentCaller(ctx context.Context) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	if caller, ok := admission.(auth.ServiceAdmission); !ok || caller.Caller.SPIFFEID != peertls.AppURI {
		return status.Error(codes.PermissionDenied, "Runtime assignments require the App service peer")
	}
	return nil
}

func runtimeAssignment(sandbox *sandboxapi.Sandbox) (*environmentpb.RuntimeAssignment, error) {
	assignment := sandbox.Status.RuntimeAssignment
	if assignment == nil {
		return nil, nil
	}
	if assignment.Generation < 0 {
		return nil, status.Error(codes.Internal, "stored Runtime assignment generation is negative")
	}
	port := assignment.Port
	if port == 0 {
		port = sandboxapi.EnvironmentRuntimeServicePort
	}
	return &environmentpb.RuntimeAssignment{
		EnvironmentUid:  string(sandbox.UID),
		EnvironmentName: sandbox.Name,
		Generation:      uint64(assignment.Generation),
		IncarnationUid:  assignment.IncarnationUID,
		Host:            assignment.Host,
		Port:            uint32(port),
		ExpectedPeerUri: assignment.ExpectedPeerURI,
		Admission:       assignment.Admission,
		AcceptedBootId:  assignment.AcceptedBootID,
	}, nil
}

// ListRuntimeAssignments returns one bounded page from the controller's namespace. Sandboxes without an
// assignment are omitted; an assignment with an empty incarnation UID is retained as a withdrawal.
func (s *Service) ListRuntimeAssignments(ctx context.Context, request *environmentpb.ListRuntimeAssignmentsRequest) (*environmentpb.ListRuntimeAssignmentsResponse, error) {
	if err := checkRuntimeAssignmentCaller(ctx); err != nil {
		return nil, err
	}
	if request == nil || request.GetLimit() < 1 || request.GetLimit() > maxLimit {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", maxLimit)
	}
	rows, next, err := s.records.List(ctx, s.namespace, request.GetPageToken(), int64(request.GetLimit()))
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Runtime assignment inventory is unavailable")
	}
	response := &environmentpb.ListRuntimeAssignmentsResponse{
		Items:         make([]*environmentpb.RuntimeAssignment, 0, len(rows)),
		NextPageToken: next,
	}
	for i := range rows {
		assignment, err := runtimeAssignment(&rows[i])
		if err != nil {
			return nil, err
		}
		if assignment != nil {
			response.Items = append(response.Items, assignment)
		}
	}
	response.Gateways, err = s.compareReports(ctx, response.Items)
	if err != nil {
		return nil, err
	}
	return response, nil
}

// GetRuntimeAssignment reads the assignment from the exact current Environment row.
func (s *Service) GetRuntimeAssignment(ctx context.Context, request *environmentpb.GetRuntimeAssignmentRequest) (*environmentpb.GetRuntimeAssignmentResponse, error) {
	// RuntimeProxy may revalidate its watch but never receives operator diagnostics.
	proxy := checkReporter(ctx) == nil
	if err := checkRuntimeAssignmentCaller(ctx); !proxy && err != nil {
		return nil, err
	}
	if request == nil || request.GetEnvironmentUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "environment UID is required")
	}
	target, err := s.exactTarget(ctx, request.GetEnvironmentUid())
	if err != nil {
		return nil, err
	}
	sandbox, err := s.records.Get(ctx, types.NamespacedName{Namespace: target.Namespace, Name: target.Name})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, status.Error(codes.NotFound, "Runtime assignment not found")
		}
		return nil, status.Error(codes.Unavailable, "Runtime assignment lookup failed")
	}
	if string(sandbox.UID) != request.GetEnvironmentUid() {
		return nil, status.Error(codes.NotFound, "Runtime assignment not found")
	}
	assignment, err := runtimeAssignment(sandbox)
	if err != nil {
		return nil, err
	}
	if assignment == nil {
		return nil, status.Error(codes.NotFound, "Runtime assignment not found")
	}
	if proxy {
		return &environmentpb.GetRuntimeAssignmentResponse{Assignment: assignment}, nil
	}
	if _, err := s.compareReports(ctx, []*environmentpb.RuntimeAssignment{assignment}); err != nil {
		return nil, err
	}
	return &environmentpb.GetRuntimeAssignmentResponse{Assignment: assignment}, nil
}

// WatchRuntimeAssignments sends full replacement snapshots on record changes and periodically to RuntimeProxy
// callers, so a quiet but stalled watch is distinguishable from a healthy one. App callers also receive report
// diagnostics and refresh when report liveness expires.
func (s *Service) WatchRuntimeAssignments(_ *emptypb.Empty, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeAssignmentsResponse]) error {
	ctx := stream.Context()
	var reports <-chan struct{}
	var expiry <-chan time.Time
	if err := checkRuntimeAssignmentCaller(ctx); err != nil {
		if peerErr := checkReporter(ctx); peerErr != nil {
			return err
		}
	} else {
		changes, stop, err := s.records.SubscribeReports()
		if err != nil {
			return watchFailure(ctx, err)
		}
		defer stop()
		reports = changes
		// An abruptly lost reporter may expire without a final notification.
		ticker := time.NewTicker(s.reportTiming.Timeout)
		defer ticker.Stop()
		expiry = ticker.C
	}
	var refresh <-chan time.Time
	if reports == nil {
		// Runtime proxies consume a change-only inventory. Periodic complete snapshots let them distinguish
		// a healthy quiet stream from a silently stalled control-plane watch.
		interval := s.reportTiming.Interval
		if interval <= 0 {
			interval = recordstore.DefaultReportTiming().Interval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		refresh = ticker.C
	}
	changed, stop, err := s.records.Subscribe()
	if err != nil {
		return watchFailure(ctx, err)
	}
	defer stop()
	for {
		if err := s.sendRuntimeAssignmentSnapshot(ctx, reports != nil, stream.Send); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-expiry:
		case <-refresh:
		case _, ok := <-reports:
			if !ok {
				return watchFailure(ctx, errors.New("Runtime report listener stopped"))
			}
		case _, ok := <-changed:
			if !ok {
				return watchFailure(ctx, errors.New("Runtime assignment listener stopped"))
			}
		}
	}
}

func (s *Service) sendRuntimeAssignmentSnapshot(ctx context.Context, diagnostics bool, send func(*environmentpb.WatchRuntimeAssignmentsResponse) error) error {
	items := make([]*environmentpb.RuntimeAssignment, 0, runtimeAssignmentChunk)
	after := ""
	for {
		rows, next, err := s.records.List(ctx, s.namespace, after, runtimeAssignmentChunk)
		if err != nil {
			return watchFailure(ctx, err)
		}
		for i := range rows {
			assignment, err := runtimeAssignment(&rows[i])
			if err != nil {
				return err
			}
			if assignment != nil {
				items = append(items, assignment)
			}
		}
		if next == "" {
			break
		}
		after = next
	}
	var gateways []*environmentpb.GatewayStatus
	if diagnostics {
		var err error
		gateways, err = s.compareReports(ctx, items)
		if err != nil {
			return err
		}
	}
	for start := 0; start < len(items); start += runtimeAssignmentChunk {
		end := min(start+runtimeAssignmentChunk, len(items))
		frame := &environmentpb.WatchRuntimeAssignmentsResponse{
			Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: items[start:end]}},
		}
		if err := sendEnvironmentWatch(ctx, send, frame); err != nil {
			return err
		}
	}
	return sendEnvironmentWatch(ctx, send, &environmentpb.WatchRuntimeAssignmentsResponse{
		Gateways: gateways, Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}},
	})
}
