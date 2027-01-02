package dispatcher

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// centralHostTarget dials the deployment-owned Central Sampler; the Dispatcher selects it for new sessions.
func centralHostTarget(c *dispatcherconfig.CentralSampler, timeout time.Duration) harnessHostTarget {
	return harnessHostTarget{
		address: c.GetTarget(), tls: peertls.ClientTLSFromConfig(c.GetTls()), timeout: timeout,
	}
}

type sessionReader interface {
	GetSession(context.Context, string) (*store.Session, error)
}

// SessionDeliveryRouter keeps Environment-hosted execution local and routes centrally persisted
// Sessions directly to their sampler. The execution Environment is a binding,
// not the authority for the central conversation's lifetime.
type SessionDeliveryRouter struct {
	Host   *HarnessHostClient
	Store  sessionReader
	Target *dispatcherconfig.CentralSampler
}

func validateSessionExecutor(session *store.Session, environment EnvironmentSnapshot) error {
	if session.PlacementGeneration != environment.PlacementGeneration {
		return status.Error(codes.FailedPrecondition, "session placement generation changed")
	}
	if session.EnvironmentUID != environment.UID {
		return status.Error(codes.FailedPrecondition, "session executor identity changed")
	}
	return nil
}

func ValidateRuntime(sessionPlacement placement.SessionPlacement, setup *string, target *dispatcherconfig.CentralSampler) error {
	if sessionPlacement != placement.CentralSampler {
		return nil
	}
	if target == nil {
		return status.Error(codes.FailedPrecondition, "central sampler is not configured")
	}
	if setup != nil && len(*setup) > 65536 {
		return status.Error(codes.InvalidArgument, "setup_script exceeds 65536 UTF-8 bytes")
	}
	return nil
}

func (r *SessionDeliveryRouter) CheckMidRequestInputSupport(ctx context.Context) error {
	if r.Target == nil {
		return status.Error(codes.FailedPrecondition, "central Sampler is not configured")
	}
	target := centralHostTarget(r.Target, r.Host.Timeout)
	conn, err := svidclient.Dial(target.address, target.timeout, target.tls)
	if err != nil {
		return status.Error(codes.Unavailable, "cannot connect to the central Sampler to validate mid_request_input")
	}
	defer conn.Close()
	ctx = metadata.NewOutgoingContext(ctx, metadata.MD{})
	_, err = sampleradminpb.NewSamplerAdminServiceClient(conn).CheckMidRequestInputSupport(ctx, &sampleradminpb.CheckMidRequestInputSupportRequest{})
	if status.Code(err) == codes.Unimplemented {
		return status.Error(codes.FailedPrecondition, "the central Sampler does not support explicit mid_request_input")
	}
	return err
}

func (r *SessionDeliveryRouter) hostTarget(session *store.Session, environment EnvironmentSnapshot) (harnessHostTarget, error) {
	if session.Placement == placement.EnvironmentHosted {
		target, err := r.Host.proxyTarget(environment)
		target.guard = &harnesshostpb.DeliveryGuard{
			Continuation: session.Continuation, PlacementGeneration: session.PlacementGeneration, EnvironmentUid: session.EnvironmentUID,
		}
		return target, err
	}
	if r.Target == nil {
		return harnessHostTarget{}, status.Error(codes.FailedPrecondition, "central sampler service is not enabled")
	}
	if r.Target.GetTarget() == "" {
		return harnessHostTarget{}, status.Error(codes.Internal, "invalid configured central sampler target")
	}
	return centralHostTarget(r.Target, r.Host.Timeout), nil
}

func (r *SessionDeliveryRouter) CreateSession(ctx context.Context, environment EnvironmentSnapshot, id string, spec *sessionpb.SessionSpec, setup *string, execution store.SessionExecution) error {
	if execution.Identity == nil || execution.Identity.GetName() == "" || execution.Identity.GetUid() == "" {
		return status.Error(codes.FailedPrecondition, "central Session requires a complete execution Identity")
	}
	session, err := r.Store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if err := validateSessionExecutor(session, environment); err != nil {
		return err
	}
	if err := ValidateRuntime(session.Placement, setup, r.Target); err != nil {
		return err
	}
	target, err := r.hostTarget(session, environment)
	if err != nil {
		return err
	}
	return target.createSession(ctx, id, spec, setup, execution)
}

func (r *SessionDeliveryRouter) Deliver(ctx context.Context, environment EnvironmentSnapshot, id string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	session, err := r.Store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := validateSessionExecutor(session, environment); err != nil {
		return nil, err
	}
	target, err := r.hostTarget(session, environment)
	if err != nil {
		return nil, err
	}
	return target.deliver(ctx, id, command)
}
