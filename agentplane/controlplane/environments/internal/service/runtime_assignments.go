package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

const runtimeAssignmentPage = 64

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

func runtimeAssignment(environment *environmentapi.Environment) (*environmentpb.RuntimeAssignment, error) {
	assignment := environment.Status.RuntimeAssignment
	if assignment == nil {
		return nil, nil
	}
	if assignment.Generation < 0 {
		return nil, status.Error(codes.Internal, "stored Runtime assignment generation is negative")
	}
	port := assignment.Port
	if port == 0 {
		port = environmentapi.EnvironmentRuntimeServicePort
	}
	return &environmentpb.RuntimeAssignment{
		EnvironmentUid:  string(environment.UID),
		EnvironmentName: environment.Name,
		Generation:      uint64(assignment.Generation),
		IncarnationUid:  assignment.IncarnationUID,
		Host:            assignment.Host,
		Port:            uint32(port),
		ExpectedPeerUri: assignment.ExpectedPeerURI,
		Admission:       assignment.Admission,
		AcceptedBootId:  assignment.AcceptedBootID,
	}, nil
}

// WatchRuntimeAssignments opens with one upsert per assignment, then caught_up. It reads the records again on each
// change and every five seconds, sends what changed since the last read, and ends every read with caught_up: a
// reader takes that as proof its view is current.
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
	send := func(frame *environmentpb.WatchRuntimeAssignmentsResponse) error {
		return sendEnvironmentWatch(ctx, s.watchWriteTimeout, stream.Send, frame)
	}
	sent := map[string]*environmentpb.RuntimeAssignment{}
	for {
		items, err := s.readRuntimeAssignments(ctx)
		if err != nil {
			return err
		}
		if sent, err = sendRuntimeAssignmentChanges(send, sent, items); err != nil {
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

func (s *Service) readRuntimeAssignments(ctx context.Context) ([]*environmentpb.RuntimeAssignment, error) {
	var items []*environmentpb.RuntimeAssignment
	for after := ""; ; {
		rows, next, err := s.records.ListPage(ctx, s.namespace, after, runtimeAssignmentPage)
		if err != nil {
			return nil, watchFailure(ctx, err)
		}
		for i := range rows {
			assignment, err := runtimeAssignment(&rows[i])
			if err != nil {
				return nil, err
			}
			if assignment != nil {
				items = append(items, assignment)
			}
		}
		if next == "" {
			return items, nil
		}
		after = next
	}
}

// sendRuntimeAssignmentChanges sends an upsert for each of items that differs from sent, a removal for each
// Environment in sent but not in items, then caught_up. It returns items by Environment UID.
func sendRuntimeAssignmentChanges(
	send func(*environmentpb.WatchRuntimeAssignmentsResponse) error,
	sent map[string]*environmentpb.RuntimeAssignment,
	items []*environmentpb.RuntimeAssignment,
) (map[string]*environmentpb.RuntimeAssignment, error) {
	current := make(map[string]*environmentpb.RuntimeAssignment, len(items))
	for _, item := range items {
		uid := item.GetEnvironmentUid()
		current[uid] = item
		if old, ok := sent[uid]; ok && proto.Equal(old, item) {
			continue
		}
		if err := send(&environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Upsert{Upsert: item}}); err != nil {
			return nil, err
		}
	}
	for _, uid := range slices.Sorted(maps.Keys(sent)) {
		if _, ok := current[uid]; ok {
			continue
		}
		removed := &environmentpb.RuntimeAssignmentRemoval{EnvironmentUid: uid}
		if err := send(&environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Removed{Removed: removed}}); err != nil {
			return nil, err
		}
	}
	return current, send(&environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}})
}
