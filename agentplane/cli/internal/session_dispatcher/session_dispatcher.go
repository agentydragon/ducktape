package sessiondispatcher

import (
	"context"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/environments"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
)

const dispatcherHelp = `Calls the SessionDispatcher gRPC API (AGENTPLANE_SESSIONS_URL; optional AGENTPLANE_SESSIONS_CREDENTIAL bearer).
These commands operate on existing Environments and use the Dispatcher's caller authorization.
For combined Dispatcher and History reads, use agentplane guide /actions/session_delegation.md.`

func (a *commands) dispatcherCommand() *cobra.Command {
	return invocation.Group("session-dispatcher", "Call the Session Dispatcher", dispatcherHelp,
		a.createSessionCommand())
}

func (a *commands) sessionCommand(run func(context.Context, dispatcherpb.SessionDispatcherServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, "SESSIONS", dispatcherpb.NewSessionDispatcherServiceClient, run)
}

func (a *commands) createSessionCommand() *cobra.Command {
	var environment, environmentUID, identityUID, specSource, additionalInstructions, setupScript string
	var setupScriptSet bool
	command := &cobra.Command{
		Use:   "create SESSION_ID [--sandbox NAME | --sandbox-uid UID] --spec JSON|@FILE|- --identity-uid UID [--setup-script TEXT|@FILE|-] [--additional-instructions TEXT]",
		Short: "Create a Session in an existing Sandbox",
		Long: `Calls SessionDispatcherService.CreateSession. SESSION_ID is a caller-supplied canonical UUID and is the idempotency key.
--spec is a SessionSpec in ProtoJSON and chooses the placement kind. Pin the Sandbox UID in the
placement or with --sandbox-uid. Use --sandbox NAME only for discovery without a UID.
Always pass --identity-uid UID, even for your own Identity.
The Dispatcher checks both UIDs under the current caller's authority.
--additional-instructions appends standing context to spec.instructions, separated by a blank line.
Send model input separately with submit-input. A setup script may execute during materialization.
After an unknown outcome, use the sessions/get_session Action with the same SESSION_ID. Use the
exact Sandbox and Identity UIDs from the original request if a retry is needed.
The command prints the Session resource and materialization status reported by Dispatcher.`,
		Args: cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			setupScriptSet = cmd.Flags().Changed("setup-script")
			if !canonicaluuid.Valid(args[0]) {
				return invocation.UsageFailure("SESSION_ID must be a canonical UUID")
			}
			for _, name := range []string{"sandbox", "sandbox-uid", "identity-uid"} {
				flag := cmd.Flags().Lookup(name)
				if flag.Changed && flag.Value.String() == "" {
					return invocation.UsageFailure("--%s must not be empty", name)
				}
			}
			return nil
		},
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if specSource == "" {
				return invocation.UsageFailure("--spec is required")
			}
			if specSource == "-" && setupScript == "-" {
				return invocation.UsageFailure("only one of --spec and --setup-script may read stdin")
			}
			spec, err := a.readSessionSpec(specSource, additionalInstructions)
			if err != nil {
				return err
			}
			request := &dispatcherpb.CreateSessionRequest{
				SessionId: args[0], Spec: spec,
				Identity: &identitypb.Identity{Uid: identityUID},
			}
			target, err := createPlacementTarget(spec.GetPlacement())
			if err != nil {
				return err
			}
			if environmentUID != "" {
				if uid := target.GetUid(); uid != "" && uid != environmentUID {
					return invocation.UsageFailure("--spec placement UID must match --sandbox-uid")
				}
				target.Uid = environmentUID
			}
			if environment != "" {
				if target.GetUid() != "" {
					return invocation.UsageFailure("--sandbox is only for discovery without a Sandbox UID")
				}
				if name := target.GetName(); name != "" && name != environment {
					return invocation.UsageFailure("--spec placement name must match --sandbox")
				}
				target.Name = environment
			}
			if target.Name == "" && target.Uid == "" {
				return invocation.UsageFailure("sandbox UID or name is required")
			}
			if setupScriptSet {
				contents, err := a.ReadValue("--setup-script", setupScript)
				if err != nil {
					return err
				}
				request.SetupScript = new(string(contents))
			}
			discovered := target.GetUid() == ""
			if discovered {
				uid, err := a.discoverSandboxUID(ctx, target.Name, identityUID)
				if err != nil {
					return err
				}
				target.Name, target.Uid = "", uid
			}
			// Keep a legacy name supplied in a pinned spec. The Dispatcher
			// verifies it against the live Environment or the creation receipt.
			response, err := client.CreateSession(ctx, request)
			if err != nil {
				failure := invocation.GRPCFailure(ctx, err)
				if details, ok := failure.(*invocation.Failure); ok && discovered {
					details.Message += fmt.Sprintf(" (Sandbox UID %s, Identity UID %s)", target.GetUid(), identityUID)
				}
				return failure
			}
			if response.GetSession() == nil {
				return invocation.InvalidResponse("CreateSession returned no Session")
			}
			line := sessionLine
			if discovered {
				line = createdSessionLine
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Session{response.GetSession()}, line, protojson.MarshalOptions{})
		}),
	}
	command.Flags().StringVar(&environment, "sandbox", "", "discover the Sandbox UID by name")
	command.Flags().StringVar(&environmentUID, "sandbox-uid", "", "pin the exact Sandbox UID")
	command.MarkFlagsMutuallyExclusive("sandbox", "sandbox-uid")
	command.Flags().StringVar(&identityUID, "identity-uid", "", "pin the exact Identity UID")
	command.Flags().StringVar(&specSource, "spec", "", "SessionSpec ProtoJSON, @FILE or - for stdin")
	command.Flags().StringVar(&setupScript, "setup-script", "", "setup script text, @FILE or - for stdin; may execute during materialization")
	command.Flags().StringVar(&additionalInstructions, "additional-instructions", "", "append standing context to spec.instructions")
	_ = command.MarkFlagRequired("spec")
	_ = command.MarkFlagRequired("identity-uid")
	return command
}

func createPlacementTarget(placement *sessionpb.SessionPlacement) (*sessionpb.ExactEnvironment, error) {
	if target := sessionplacement.Target(placement); target != nil {
		if hosted := placement.GetEnvironmentHosted(); hosted.GetEnvironmentUid() != "" || placement.GetCentralSamplerV1().GetExecutorEnvironmentUid() != "" {
			return nil, invocation.UsageFailure("mixed placement encodings")
		}
		return target, nil
	}
	target := &sessionpb.ExactEnvironment{Uid: sessionplacement.TargetUID(placement)}
	switch {
	case placement.GetEnvironmentHosted() != nil:
		placement.GetEnvironmentHosted().EnvironmentUid = ""
		placement.GetEnvironmentHosted().Environment = target
	case placement.GetCentralSamplerV1() != nil:
		placement.GetCentralSamplerV1().ExecutorEnvironmentUid = ""
		placement.GetCentralSamplerV1().ExecutorEnvironment = target
	default:
		return nil, invocation.UsageFailure("--spec must select a placement kind")
	}
	return target, nil
}

func (a *commands) discoverSandboxUID(ctx context.Context, name, identityUID string) (string, error) {
	connection, err := a.ConnectGRPC("ENVIRONMENTS")
	if err != nil {
		return "", err
	}
	defer connection.Close()
	descriptor, err := environments.LookupByName(ctx, environmentpb.NewEnvironmentServiceClient(connection), name)
	if err != nil {
		return "", err
	}
	if uid := descriptor.GetIdentityUid(); uid != "" && uid != identityUID {
		return "", invocation.ClientFailure(invocation.ExitRefused, "FAILED_PRECONDITION",
			"Sandbox %s UID %s acts as Identity UID %s, expected %s", name, descriptor.GetUid(), uid, identityUID)
	}
	return descriptor.GetUid(), nil
}

func (a *commands) readSessionSpec(source, additionalInstructions string) (*sessionpb.SessionSpec, error) {
	data, err := a.ReadValue("--spec", source)
	if err != nil {
		return nil, err
	}
	spec := &sessionpb.SessionSpec{}
	if err := protojson.Unmarshal(data, spec); err != nil {
		return nil, invocation.UsageFailure("--spec: %v", err)
	}
	if additionalInstructions != "" {
		instructions := strings.TrimRight(spec.Instructions, "\r\n")
		if instructions != "" {
			instructions += "\n\n"
		}
		spec.Instructions = instructions + additionalInstructions
	}
	return spec, nil
}

func sessionLine(session *dispatcherpb.Session) (string, error) {
	if session.GetSessionId() == "" {
		return "", invocation.InvalidResponse("no session ID in the Session")
	}
	if session.GetStatus() == nil {
		return "", invocation.InvalidResponse("no materialization status in the Session")
	}
	target := sessionplacement.Target(session.GetPlacement())
	uid := sessionplacement.TargetUID(session.GetPlacement())
	if uid == "" {
		return "", invocation.InvalidResponse("no exact environment target in the Session")
	}
	line := invocation.Fields(
		session.GetSessionId(),
		invocation.EnumSuffix(session.GetStatus().GetMaterialization().String(), "MATERIALIZATION_"),
	)
	if name := target.GetName(); name != "" {
		line = invocation.Fields(line, name)
	}
	line = invocation.Fields(line, "Kubernetes Sandbox UID "+uid)
	if session.GetStatus().GetDetached() {
		line += invocation.Fields("detached", "previous Environment")
	}
	if generation := session.GetPlacementGeneration(); generation > 0 {
		line += invocation.Fields("placement generation", fmt.Sprint(generation))
	}
	if session.GetStatus().Reason != nil {
		line += invocation.Fields("reason", fmt.Sprintf("%q", session.GetStatus().GetReason()))
	}
	return line, nil
}

func createdSessionLine(session *dispatcherpb.Session) (string, error) {
	line, err := sessionLine(session)
	if err != nil {
		return "", err
	}
	identity := session.GetIdentity()
	if identity.GetUid() == "" {
		return "", invocation.InvalidResponse("no exact acting Identity in the Session")
	}
	if name := identity.GetName(); name != "" {
		line = invocation.Fields(line, "Identity "+name)
	}
	return invocation.Fields(line, "Identity UID "+identity.GetUid()), nil
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).dispatcherCommand()
}
