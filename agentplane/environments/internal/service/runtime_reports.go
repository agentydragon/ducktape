package service

import (
	"context"
	"math"
	"net"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func checkReporter(ctx context.Context) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	caller, ok := admission.(auth.ServiceAdmission)
	if !ok || caller.Caller.SPIFFEID != peertls.RuntimeProxyURI {
		return status.Error(codes.PermissionDenied, "Runtime proxy service peer required")
	}
	return nil
}

type reportReceiver struct {
	environmentpb.UnimplementedRuntimeObservationServiceServer
	store  *recordstore.Store
	timing recordstore.ReportTiming
}

func (s *Service) RegisterReports(server *grpc.Server) {
	environmentpb.RegisterRuntimeObservationServiceServer(server, &reportReceiver{store: s.records, timing: s.reportTiming})
}

func (r *reportReceiver) ReportRuntimeObservations(stream grpc.BidiStreamingServer[environmentpb.RuntimeReport, emptypb.Empty]) error {
	ctx := stream.Context()
	if err := checkReporter(ctx); err != nil {
		return err
	}
	var current *environmentpb.RuntimeReport
	defer func() {
		if current != nil {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = r.store.DisconnectReport(closeCtx, current.ReplicaId, current.StreamGeneration)
		}
	}()
	for {
		report, err := stream.Recv()
		if err != nil {
			return err
		}
		peer, err := peertls.PeerIdentity(ctx)
		if err != nil || peer != peertls.RuntimeProxyURI {
			return status.Error(codes.Unauthenticated, "Runtime proxy certificate no longer valid")
		}
		if current != nil && (current.ReplicaId != report.ReplicaId || current.StreamGeneration != report.StreamGeneration) {
			return status.Error(codes.InvalidArgument, "report stream identity changed")
		}
		if _, _, err := indexReport(report); err != nil {
			return err
		}
		data, err := proto.Marshal(report)
		if err != nil {
			return status.Error(codes.InvalidArgument, "invalid report")
		}
		ok, err := r.store.WriteReport(ctx, report.ReplicaId, report.StreamGeneration, current == nil, data, r.timing)
		if err != nil {
			return status.Error(codes.Unavailable, "cannot save Runtime report")
		}
		if !ok {
			return status.Error(codes.Aborted, "Runtime report superseded or expired")
		}
		current = report
		if err := stream.Send(&emptypb.Empty{}); err != nil {
			return err
		}
	}
}

func indexReport(frame *environmentpb.RuntimeReport) (*environmentpb.GatewayStatus, map[string]*environmentpb.RuntimeObservation, error) {
	id := frame.GetReplicaId()
	if id == "" || len(id) > 128 || frame.StreamGeneration == 0 || frame.StreamGeneration > math.MaxInt64 || len(frame.Version) > 128 || len(frame.Observations) > 4096 {
		return nil, nil, status.Error(codes.InvalidArgument, "invalid Runtime report")
	}
	gateway := &environmentpb.GatewayStatus{ReplicaId: id, Version: frame.Version}
	observations := map[string]*environmentpb.RuntimeObservation{}
	for _, o := range frame.Observations {
		if o.GetEnvironmentUid() == "" || observations[o.EnvironmentUid] != nil || len(o.Endpoint) > 512 || len(o.PeerUri) > 512 || len(o.BootId) > 256 || len(o.EnvironmentUid) > 128 || len(o.IncarnationUid) > 128 {
			return nil, nil, status.Error(codes.InvalidArgument, "invalid or duplicate Runtime observation")
		}
		if _, known := environmentpb.RuntimeConnectionState_name[int32(o.State)]; !known || o.State == environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNSPECIFIED {
			return nil, nil, status.Error(codes.InvalidArgument, "missing or unknown Runtime connection state")
		}
		if o.State == environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED {
			if o.BootId == "" || o.ConnectionGeneration == 0 || !o.LastContact.IsValid() {
				return nil, nil, status.Error(codes.InvalidArgument, "incomplete Runtime contact")
			}
			gateway.Connections++
		} else if o.BootId != "" || o.LastContact != nil {
			return nil, nil, status.Error(codes.InvalidArgument, "disconnected Runtime reported active contact")
		}
		observations[o.EnvironmentUid] = o
	}
	return gateway, observations, nil
}

func (s *Service) compareReports(ctx context.Context, items []*environmentpb.RuntimeAssignment) ([]*environmentpb.GatewayStatus, error) {
	reports, err := s.records.RuntimeReports(ctx, s.reportTiming)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Runtime reports unavailable")
	}
	var gateways []*environmentpb.GatewayStatus
	for _, r := range reports {
		var frame environmentpb.RuntimeReport
		if err := proto.Unmarshal(r.Snapshot, &frame); err != nil {
			return nil, status.Error(codes.Internal, "invalid stored report")
		}
		g, observations, err := indexReport(&frame)
		if err != nil {
			return nil, err
		}
		g.ReportedAt = timestamppb.New(r.Received)
		switch {
		case r.Stale:
			g.SyncState = environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_STALE
		case frame.Synchronized:
			g.SyncState = environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_SYNCHRONIZED
		default:
			g.SyncState = environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_SYNC_PENDING
		}
		gateways = append(gateways, g)
		for _, a := range items {
			o := observations[a.EnvironmentUid]
			a.Comparisons = append(a.Comparisons, &environmentpb.RuntimeComparison{ReplicaId: g.ReplicaId, Observed: o, Diagnostic: compareObservation(a, o, g.SyncState)})
		}
	}
	return gateways, nil
}

func compareObservation(a *environmentpb.RuntimeAssignment, o *environmentpb.RuntimeObservation, syncState environmentpb.GatewaySyncState) environmentpb.RuntimeDiagnostic {
	switch {
	case syncState == environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_STALE:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_STALE_REPORT
	case syncState != environmentpb.GatewaySyncState_GATEWAY_SYNC_STATE_SYNCHRONIZED:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_UNSYNCHRONIZED
	case o == nil:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_MISSING_OBSERVATION
	case o.AssignmentGeneration != a.Generation:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_ASSIGNMENT_CHANGED
	case a.IncarnationUid == "" && o.IncarnationUid == "":
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_WITHDRAWN
	case o.IncarnationUid == "":
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_UNAVAILABLE
	case a.IncarnationUid == "":
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_STILL_OBSERVING_WITHDRAWN_ENDPOINT
	case a.IncarnationUid != o.IncarnationUid:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_INCARNATION_MISMATCH
	case net.JoinHostPort(a.Host, strconv.Itoa(int(a.Port))) != o.Endpoint:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_ENDPOINT_MISMATCH
	case a.ExpectedPeerUri != o.PeerUri:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_PEER_MISMATCH
	case o.State != environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_CONNECTION_FAILED
	case a.AcceptedBootId != "" && a.AcceptedBootId != o.BootId:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_BOOT_MISMATCH
	case a.Admission == environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_CONNECTED_WHILE_DRAINING
	case a.Admission == environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_OBSERVE_ONLY:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_OBSERVING
	case a.Admission != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING || a.AcceptedBootId == "":
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_NO_SERVING_ADMISSION
	default:
		return environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_CONNECTED
	}
}
