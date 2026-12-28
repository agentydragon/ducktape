package runtimecontrol

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/observability"

	"google.golang.org/protobuf/types/known/timestamppb"

	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func quiesceResult(response *sessionpb.QuiesceResponse) sandboxcontroller.QuiesceResult {
	return sandboxcontroller.QuiesceResult{Quiescing: response.GetStage() != sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED}
}

// LifecycleGateway uses one channel for controller-only RPCs. Each durable attempt
// chooses exactly one transport, even on an ambiguous Unavailable response.
type LifecycleGateway struct {
	holder         string
	conn           *grpc.ClientConn
	client         environmentruntimepb.GatewayLifecycleServiceClient
	quiesceTimeout time.Duration
}

func NewLifecycleGateway(target string, controller *peertls.ClientTLS, holder string, quiesceTimeout time.Duration) (*LifecycleGateway, error) {
	tls := *controller
	tls.ServerURI = peertls.RuntimeProxyURI
	creds, err := tls.Credentials()
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(target, observability.GRPCClientOptions(creds, grpc.WithNoProxy(), grpc.WithDisableRetry())...)
	if err != nil {
		return nil, err
	}
	return &LifecycleGateway{
		holder: holder, conn: conn, client: environmentruntimepb.NewGatewayLifecycleServiceClient(conn),
		quiesceTimeout: quiesceTimeout,
	}, nil
}

func (g *LifecycleGateway) Close() error { return g.conn.Close() }

func (g *LifecycleGateway) fence(sb *environmentapi.Environment, op environmentruntimepb.LifecycleFence_Operation) *environmentruntimepb.LifecycleFence {
	return &environmentruntimepb.LifecycleFence{
		IncarnationUid: sb.Status.RuntimeAssignment.IncarnationUID, AcceptedBootId: sb.Status.RuntimeAssignment.AcceptedBootID,
		Holder: g.holder, EnvironmentUid: string(sb.UID),
		ResourceVersion: sb.Revision, AssignmentGeneration: uint64(sb.Status.RuntimeAssignment.Generation), Operation: op,
	}
}

func drainingAssignment(sb *environmentapi.Environment) (*environmentapi.RuntimeAssignment, error) {
	a := sb.Status.RuntimeAssignment
	if sb.UID == "" || a == nil || a.Generation <= 0 || a.Admission != environmentapi.RuntimeDraining ||
		a.AcceptedBootID == "" || a.IncarnationUID == "" || sb.Status.Incarnation == nil || sb.Status.Incarnation.UID != a.IncarnationUID {
		return nil, status.Error(codes.Unavailable, "no bound draining Runtime assignment")
	}
	return a, nil
}

func (g *LifecycleGateway) Quiesce(ctx context.Context, sb *environmentapi.Environment, idle *time.Time) (sandboxcontroller.QuiesceResult, error) {
	a, err := drainingAssignment(sb)
	if err != nil {
		return sandboxcontroller.QuiesceResult{}, err
	}
	if attempt := sb.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != a.IncarnationUID {
		return sandboxcontroller.QuiesceResult{}, status.Error(codes.FailedPrecondition, "no matching quiesce attempt")
	}
	request := &sessionpb.QuiesceRequest{}
	if idle != nil {
		request.IfIdleSince = timestamppb.New(*idle)
	}
	ctx, cancel := context.WithTimeout(ctx, g.quiesceTimeout)
	defer cancel()
	response, err := g.client.Quiesce(ctx, &environmentruntimepb.GatewayLifecycleServiceQuiesceRequest{
		Fence:          g.fence(sb, environmentruntimepb.LifecycleFence_OPERATION_QUIESCE),
		EnvironmentUid: string(sb.UID), AssignmentGeneration: uint64(a.Generation),
		IncarnationUid: a.IncarnationUID, AcceptedBootId: a.AcceptedBootID, Request: request,
	})
	if err != nil {
		return sandboxcontroller.QuiesceResult{}, err
	}
	return quiesceResult(response.GetResponse()), nil
}
