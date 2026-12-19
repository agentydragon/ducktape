package runtimecontrol

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/environmentruntimeclient"

	"github.com/agentydragon/ducktape/agentplane/observability"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/sethvargo/go-retry"
	"go.opentelemetry.io/otel/attribute"

	"google.golang.org/protobuf/types/known/timestamppb"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/environments/internal/controller"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// quiesceTimeout bounds the whole idempotent handshake, including route-readiness retries.
const quiesceTimeout = 30 * time.Second

// GatewayQuiescer calls the Environment Runtime's `Runner.Quiesce` RPC through the stable Environments Service.
type GatewayQuiescer struct {
	TLS *peertls.ClientTLS
	// Target is a template of `{namespace}`, typically environmentruntimeclient.TargetTemplate.
	Target string
}

func (g GatewayQuiescer) Quiesce(ctx context.Context, sandbox *sandboxapi.Sandbox, ifIdleSince *time.Time) (sandboxcontroller.QuiesceResult, error) {
	if sandbox.Status.Incarnation == nil || sandbox.Status.Incarnation.UID == "" {
		return sandboxcontroller.QuiesceResult{}, fmt.Errorf("quiescing %s requires an Environment Runtime incarnation", sandbox.Name)
	}
	incarnationUID := sandbox.Status.Incarnation.UID
	target := environmentruntimeclient.ExpandTarget(g.Target, sandbox.Namespace)
	request := &sessionpb.QuiesceRequest{}
	if ifIdleSince != nil {
		request.IfIdleSince = timestamppb.New(*ifIdleSince)
	}
	var response *sessionpb.QuiesceResponse
	called := false
	ctx, cancel := context.WithTimeout(ctx, quiesceTimeout)
	defer cancel()
	err := retry.Do(ctx, retry.WithMaxRetries(2, retry.NewConstant(time.Second)), func(ctx context.Context) error {
		// Restore-time WatchState can precede Environments Pod readiness. A fresh connection
		// resolves the shared Service, while the expected UID fences every try.
		err := environmentruntimeclient.WithClient(ctx, environmentruntimeclient.Config{
			Target: target, TLS: g.TLS, Timeout: quiesceTimeout,
			EnvironmentUID: string(sandbox.UID), ExpectedIncarnationUID: incarnationUID,
		}, func(ctx context.Context, client environmentruntimepb.EnvironmentRuntimeClient) error {
			called = true
			callCtx, span := observability.Start(ctx, "agentplane.sandbox_controller.runner_quiesce")
			span.SetAttributes(
				attribute.String("sandbox.name", sandbox.Name),
				attribute.String("sandbox.uid", string(sandbox.UID)),
			)
			var callErr error
			response, callErr = client.Quiesce(callCtx, request)
			span.SetAttributes(attribute.Int("rpc.grpc.status_code", int(status.Code(callErr))))
			observability.End(span, callErr)
			return callErr
		})
		if status.Code(err) == codes.Unavailable {
			return retry.RetryableError(err)
		}
		return err
	})
	if err != nil {
		if called {
			return sandboxcontroller.QuiesceResult{}, fmt.Errorf("quiescing %s through %s: %w", sandbox.Name, target, err)
		}
		return sandboxcontroller.QuiesceResult{}, err
	}
	return quiesceResult(response), nil
}

func quiesceResult(response *sessionpb.QuiesceResponse) sandboxcontroller.QuiesceResult {
	return sandboxcontroller.QuiesceResult{Quiescing: response.GetStage() != sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED}
}

// LifecycleGateway uses one channel for controller-only RPCs. Each durable attempt
// chooses exactly one transport, even on an ambiguous Unavailable response.
type LifecycleGateway struct {
	holder string
	conn   *grpc.ClientConn
	client environmentruntimepb.GatewayLifecycleClient
}

func NewLifecycleGateway(target string, controller *peertls.ClientTLS, holder string) (*LifecycleGateway, error) {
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
	return &LifecycleGateway{holder: holder, conn: conn, client: environmentruntimepb.NewGatewayLifecycleClient(conn)}, nil
}

func (g *LifecycleGateway) Close() error { return g.conn.Close() }

func (g *LifecycleGateway) fence(sb *sandboxapi.Sandbox, op environmentruntimepb.LifecycleFence_Operation) *environmentruntimepb.LifecycleFence {
	return &environmentruntimepb.LifecycleFence{
		IncarnationUid: sb.Status.RuntimeAssignment.IncarnationUID, AcceptedBootId: sb.Status.RuntimeAssignment.AcceptedBootID,
		Holder: g.holder, EnvironmentName: sb.Name, EnvironmentUid: string(sb.UID),
		ResourceVersion: sb.ResourceVersion, AssignmentGeneration: uint64(sb.Status.RuntimeAssignment.Generation), Operation: op,
	}
}

func drainingAssignment(sb *sandboxapi.Sandbox) (*sandboxapi.RuntimeAssignment, error) {
	a := sb.Status.RuntimeAssignment
	if sb.UID == "" || a == nil || a.Generation <= 0 || a.Admission != sandboxapi.RuntimeDraining ||
		a.AcceptedBootID == "" || a.IncarnationUID == "" || sb.Status.Incarnation == nil || sb.Status.Incarnation.UID != a.IncarnationUID {
		return nil, status.Error(codes.Unavailable, "no bound draining Runtime assignment")
	}
	return a, nil
}

func (g *LifecycleGateway) Quiesce(ctx context.Context, sb *sandboxapi.Sandbox, idle *time.Time) (sandboxcontroller.QuiesceResult, error) {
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
	ctx, cancel := context.WithTimeout(ctx, quiesceTimeout)
	defer cancel()
	response, err := g.client.Quiesce(ctx, &environmentruntimepb.GatewayLifecycleQuiesceRequest{
		Fence:          g.fence(sb, environmentruntimepb.LifecycleFence_QUIESCE),
		EnvironmentUid: string(sb.UID), AssignmentGeneration: uint64(a.Generation),
		IncarnationUid: a.IncarnationUID, AcceptedBootId: a.AcceptedBootID, Request: request,
	})
	if err != nil {
		return sandboxcontroller.QuiesceResult{}, err
	}
	return quiesceResult(response), nil
}
