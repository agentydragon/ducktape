package service

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const runtimeAssignmentChunk = 64

// checkRuntimeAssignmentCaller keeps workload identities and delegated service calls out of this diagnostic API.
func checkRuntimeAssignmentCaller(ctx context.Context) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	if caller, ok := admission.(auth.ServiceAdmission); !ok || caller.Caller.SPIFFEID != peertls.AppURI && caller.Caller.SPIFFEID != peertls.RuntimeProxyURI {
		return status.Error(codes.PermissionDenied, "Runtime assignments require the App or Runtime proxy service peer")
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

// WatchRuntimeAssignments sends full replacement snapshots on record changes and every five seconds.
func (s *Service) WatchRuntimeAssignments(_ *environmentpb.WatchRuntimeAssignmentsRequest, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeAssignmentsResponse]) error {
	ctx := stream.Context()
	if err := checkRuntimeAssignmentCaller(ctx); err != nil {
		return err
	}
	interval := s.assignmentInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	changed, stop, err := s.records.Subscribe()
	if err != nil {
		return watchFailure(ctx, err)
	}
	defer stop()
	for {
		if err := s.sendRuntimeAssignmentSnapshot(ctx, stream.Send); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-ticker.C:
		case _, ok := <-changed:
			if !ok {
				return watchFailure(ctx, errors.New("Runtime assignment listener stopped"))
			}
		}
	}
}

func (s *Service) sendRuntimeAssignmentSnapshot(ctx context.Context, send func(*environmentpb.WatchRuntimeAssignmentsResponse) error) error {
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
		Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}},
	})
}
