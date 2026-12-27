package dispatcher

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentruntimeclient"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// HarnessHostClient reaches Environment-hosted harnesses through the Runtime gateway.
type HarnessHostClient struct {
	Namespace string
	Timeout   time.Duration
	// GatewayTLS pins the Runtime Gateway server SVID and presents the Sessions role SVID.
	GatewayTLS *peertls.ClientTLS
	// A template of `{namespace}`, defaulting to the Runtime gateway when empty. It can also
	// be a fixed target for host-process integration tests.
	TargetTemplate string
}

func (r *HarnessHostClient) target() string {
	template := r.TargetTemplate
	if template == "" {
		template = "runtime-gateway.{namespace}.svc:8082"
	}
	return environmentruntimeclient.ExpandTarget(template, r.Namespace)
}

// A resolved host owns the transport for both commands and activity watches.
type harnessHostTarget struct {
	guard    *harnesshostpb.DeliveryGuard
	timeout  time.Duration
	address  string
	tls      *peertls.ClientTLS
	metadata metadata.MD
}

func (r *HarnessHostClient) proxyTarget(environment EnvironmentSnapshot) (harnessHostTarget, error) {
	if environment.UID == "" {
		return harnessHostTarget{}, errors.New("environment UID is required for HarnessHost proxy")
	}
	if r.GatewayTLS == nil || r.GatewayTLS.ServerURI != peertls.RuntimeProxyURI {
		return harnessHostTarget{}, errors.New("HarnessHost requires Runtime Gateway credentials")
	}
	return harnessHostTarget{
		address: r.target(), tls: r.GatewayTLS,
		metadata: metadata.Pairs(environmentruntimeclient.EnvironmentUIDMetadataKey, environment.UID), timeout: r.Timeout,
	}, nil
}

// A fresh connection per call lets the Service select a ready replica. Command
// IDs reconcile uncertain replies. svidclient.Dial disables retries and bounds
// unary RPCs. Activity watches apply the timeout only until headers arrive.
func (target harnessHostTarget) withClient(ctx context.Context, call func(context.Context, harnesshostpb.HarnessHostClient) error) error {
	conn, err := svidclient.Dial(target.address, target.timeout, target.tls)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Replace caller metadata. The transport supplies the service credential.
	return call(metadata.NewOutgoingContext(ctx, target.metadata), harnesshostpb.NewHarnessHostClient(conn))
}

func (r *HarnessHostClient) CreateSession(ctx context.Context, environment EnvironmentSnapshot, sessionID string, spec *sessionpb.SessionSpec, setupScript *string, execution store.SessionExecution) error {
	target, err := r.proxyTarget(environment)
	if err != nil {
		return err
	}
	return target.createSession(ctx, sessionID, spec, setupScript, execution)
}

func (target harnessHostTarget) createSession(ctx context.Context, sessionID string, spec *sessionpb.SessionSpec, setupScript *string, execution store.SessionExecution) error {
	return target.withClient(ctx, func(ctx context.Context, client harnesshostpb.HarnessHostClient) error {
		_, err := client.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{
			Guard: target.guard, SessionId: sessionID, Spec: spec, SetupScript: setupScript,
			ExecutionIdentity: execution.Identity,
		})
		return err
	})
}

func (r *HarnessHostClient) Deliver(ctx context.Context, environment EnvironmentSnapshot, sessionID string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	target, err := r.proxyTarget(environment)
	if err != nil {
		return nil, err
	}
	return target.deliver(ctx, sessionID, command)
}

func (target harnessHostTarget) deliver(ctx context.Context, sessionID string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	var admission *eventlogpb.EventEntry
	err := target.withClient(ctx, func(ctx context.Context, client harnesshostpb.HarnessHostClient) error {
		switch payload := command.GetOperation().(type) {
		case *commandpb.Command_SubmitInput:
			response, err := client.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{
				Guard: target.guard, SessionId: sessionID, CommandId: command.GetCommandId(), Text: payload.SubmitInput.GetText(),
			})
			if err == nil {
				admission = response.GetAdmission()
			}
			return err
		case *commandpb.Command_ChangeModel:
			response, err := client.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{
				Guard: target.guard, SessionId: sessionID, CommandId: command.GetCommandId(), Model: payload.ChangeModel.GetModel(),
			})
			if err == nil {
				admission = response.GetAdmission()
			}
			return err
		case *commandpb.Command_ChangeReasoningEffort:
			response, err := client.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{
				Guard: target.guard, SessionId: sessionID, CommandId: command.GetCommandId(), Effort: payload.ChangeReasoningEffort.GetEffort(),
			})
			if err == nil {
				admission = response.GetAdmission()
			}
			return err
		case *commandpb.Command_InterruptTurn:
			response, err := client.InterruptTurn(ctx, &harnesshostpb.InterruptTurnRequest{
				Guard: target.guard, SessionId: sessionID, CommandId: command.GetCommandId(), TurnId: payload.InterruptTurn.GetTurnId(),
			})
			if err == nil {
				admission = response.GetAdmission()
			}
			return err
		default:
			return status.Error(codes.InvalidArgument, "unsupported HarnessHost command")
		}
	})
	return admission, err
}
