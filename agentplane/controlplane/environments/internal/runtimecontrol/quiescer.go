package runtimecontrol

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func quiesceResult(response *sessionpb.QuiesceResponse) controller.QuiesceResult {
	return controller.QuiesceResult{Quiescing: response.GetStage() != sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED}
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
	conn, err := grpc.NewClient(target, grpctracing.ClientOptions(creds, grpc.WithNoProxy(), grpc.WithDisableRetry())...)
	if err != nil {
		return nil, err
	}
	return &LifecycleGateway{
		holder: holder, conn: conn, client: environmentruntimepb.NewGatewayLifecycleServiceClient(conn),
		quiesceTimeout: quiesceTimeout,
	}, nil
}

func (g *LifecycleGateway) Close() error { return g.conn.Close() }

func (g *LifecycleGateway) fence(environment *environmentapi.Environment, op environmentruntimepb.LifecycleFence_Operation) *environmentruntimepb.LifecycleFence {
	return &environmentruntimepb.LifecycleFence{
		IncarnationUid: environment.Status.RuntimeAssignment.IncarnationUID, AcceptedBootId: environment.Status.RuntimeAssignment.AcceptedBootID,
		Holder: g.holder, EnvironmentUid: string(environment.UID),
		ResourceVersion: environment.Revision, AssignmentGeneration: uint64(environment.Status.RuntimeAssignment.Generation), Operation: op,
	}
}

func drainingAssignment(environment *environmentapi.Environment) (*environmentapi.RuntimeAssignment, error) {
	a := environment.Status.RuntimeAssignment
	if environment.UID == "" || a == nil || a.Generation <= 0 || a.Admission != environmentapi.RuntimeDraining ||
		a.AcceptedBootID == "" || a.IncarnationUID == "" || environment.Status.Incarnation == nil || environment.Status.Incarnation.UID != a.IncarnationUID {
		return nil, status.Error(codes.Unavailable, "no bound draining Runtime assignment")
	}
	return a, nil
}

func (g *LifecycleGateway) Quiesce(ctx context.Context, environment *environmentapi.Environment, idle *time.Time) (controller.QuiesceResult, error) {
	a, err := drainingAssignment(environment)
	if err != nil {
		return controller.QuiesceResult{}, err
	}
	if attempt := environment.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != a.IncarnationUID {
		return controller.QuiesceResult{}, status.Error(codes.FailedPrecondition, "no matching quiesce attempt")
	}
	request := &sessionpb.QuiesceRequest{EnvironmentUid: string(environment.UID)}
	if idle != nil {
		request.IfIdleSince = timestamppb.New(*idle)
	}
	ctx, cancel := context.WithTimeout(ctx, g.quiesceTimeout)
	defer cancel()
	response, err := g.client.Quiesce(ctx, &environmentruntimepb.GatewayLifecycleServiceQuiesceRequest{
		Fence:          g.fence(environment, environmentruntimepb.LifecycleFence_OPERATION_QUIESCE),
		EnvironmentUid: string(environment.UID), AssignmentGeneration: uint64(a.Generation),
		IncarnationUid: a.IncarnationUID, AcceptedBootId: a.AcceptedBootID, Request: request,
	})
	if err != nil {
		return controller.QuiesceResult{}, err
	}
	return quiesceResult(response.GetResponse()), nil
}
