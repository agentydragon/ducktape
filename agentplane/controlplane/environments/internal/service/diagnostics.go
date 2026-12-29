package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentreader"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// RuntimeDiagnostics is the internal fenced read supplied by the replica-local Runtime transport.
type RuntimeDiagnostics interface {
	RuntimeStatus(context.Context, *identitypb.EnvironmentTarget, string) (*sessionpb.GetStatusResponse, error)
}

// GetRuntimeDiagnostics reads live process and lifecycle evidence without waking or
// mutating the environment. The App checks operator authority at its browser boundary.
func (s *Service) GetRuntimeDiagnostics(ctx context.Context, request *environmentpb.GetRuntimeDiagnosticsRequest) (*environmentpb.GetRuntimeDiagnosticsResponse, error) {
	diagnostics, err := s.readRuntimeDiagnostics(ctx, request)
	if err != nil {
		return nil, err
	}
	return &environmentpb.GetRuntimeDiagnosticsResponse{Diagnostics: diagnostics}, nil
}

func (s *Service) readRuntimeDiagnostics(ctx context.Context, request environmentRequest) (*environmentpb.RuntimeDiagnostics, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok || service.Caller.SPIFFEID != peertls.AppURI {
		return nil, status.Error(codes.PermissionDenied, "Runtime diagnostics require the App service peer")
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	before, err := s.diagnosticEnvironment(ctx, target)
	if err != nil {
		return nil, err
	}
	if s.runtimeDiagnostics == nil || before.Resource.Status.Incarnation == nil {
		return nil, status.Error(codes.Unavailable, "Runtime diagnostics are unavailable")
	}
	incarnation := before.Resource.Status.Incarnation.UID
	snapshot, err := s.runtimeDiagnostics.RuntimeStatus(ctx, target, incarnation)
	if err != nil {
		return nil, err
	}
	after, err := s.diagnosticEnvironment(ctx, target)
	if err != nil {
		return nil, err
	}
	if after.Resource.Status.Incarnation == nil || after.Resource.Status.Incarnation.UID != incarnation {
		return nil, status.Error(codes.Aborted, "environment incarnation changed")
	}
	return &environmentpb.RuntimeDiagnostics{
		EnvironmentUid: target.GetUid(), IncarnationUid: incarnation,
		ObservedAt: timestamppb.New(time.Now().UTC()), Status: snapshot,
	}, nil
}

func (s *Service) diagnosticEnvironment(ctx context.Context, target *environmentreader.Identity) (environmentreader.View, error) {
	view, err := s.environments.Get(ctx, target.GetName())
	if status.Code(err) == codes.NotFound || err == nil && view.Identity.Uid != target.GetUid() {
		return environmentreader.View{}, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		slog.ErrorContext(ctx, "Runtime diagnostics Environment read failed", "error", err)
		return environmentreader.View{}, status.Error(codes.Unavailable, "Environment inventory is unavailable")
	}
	return view, nil
}

// WatchRuntimeDiagnostics samples the live process only while a reader is attached.
// Wait after each send so a slow Runtime never builds up outstanding reads.
func (s *Service) WatchRuntimeDiagnostics(request *environmentpb.WatchRuntimeDiagnosticsRequest, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeDiagnosticsResponse]) error {
	ctx := stream.Context()
	for {
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		read, cancel := context.WithTimeout(ctx, 10*time.Second)
		diagnostics, err := s.readRuntimeDiagnostics(read, request)
		cancel()
		if err != nil {
			return err
		}
		if err := sendEnvironmentWatch(ctx, s.watchWriteTimeout, stream.Send, &environmentpb.WatchRuntimeDiagnosticsResponse{Diagnostics: diagnostics}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-time.After(5 * time.Second):
		}
	}
}
