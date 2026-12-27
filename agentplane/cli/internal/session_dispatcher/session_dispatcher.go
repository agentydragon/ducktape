package sessiondispatcher

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/environments"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/dispatchstate"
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
		a.createSessionCommand(), a.attachSessionCommand(), a.listSessionsCommand(), a.submitInputCommand(), a.getDispatchCommand(),
		a.cancelInputCommand(), a.interruptTurnCommand())
}

func (a *commands) sessionCommand(run func(context.Context, dispatcherpb.SessionDispatcherServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, "SESSIONS", dispatcherpb.NewSessionDispatcherServiceClient, run)
}

func (a *commands) attachSessionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "attach SESSION_ID GENERATION ENVIRONMENT_UID",
		Short: "Resume a detached native Session on an exact Environment with its retained storage",
		Long:  "Use the placement generation from list. After a timeout repeat the same arguments. Queued input resumes on success.",
		Args:  cobra.ExactArgs(3),
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			generation, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil || generation < 1 || !canonicaluuid.Valid(args[0]) || !canonicaluuid.Valid(args[2]) {
				return invocation.UsageFailure("expected a Session UUID, positive generation and Environment UUID")
			}
			response, err := client.AttachSession(ctx, &dispatcherpb.AttachSessionRequest{
				SessionId: args[0], ExpectedGeneration: generation,
				EnvironmentUid: args[2],
			})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Session{response.GetSession()}, sessionLine, protojson.MarshalOptions{})
		}),
	}
}

func (a *commands) createSessionCommand() *cobra.Command {
	var environment, environmentUID, identity, identityUID, specSource, additionalInstructions, setupScript string
	var setupScriptSet bool
	command := &cobra.Command{
		Use:   "create SESSION_ID --sandbox NAME --spec JSON|@FILE|- [--sandbox-uid UID] --identity-uid UID [--identity NAME] [--setup-script TEXT|@FILE|-] [--additional-instructions TEXT]",
		Short: "Create a Session in an existing Sandbox",
		Long: `Calls SessionDispatcherService.CreateSession. SESSION_ID is a caller-supplied canonical UUID and is the idempotency key.
--spec is a SessionSpec in ProtoJSON and chooses the placement kind. The CLI fills in missing
placement values from EnvironmentService. An existing placement UID or
--sandbox-uid pins the Sandbox. Always pass --identity-uid UID, even for your own Identity.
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
			for _, name := range []string{"sandbox-uid", "identity", "identity-uid"} {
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
				Identity: &identitypb.Identity{Name: identity, Uid: identityUID},
			}
			target, err := createPlacementTarget(spec.GetPlacement())
			if err != nil {
				return err
			}
			if name := target.GetName(); environment != "" && name != "" && name != environment {
				return invocation.UsageFailure("--spec placement name must match --sandbox")
			}
			if uid := target.GetUid(); uid != "" && environmentUID != "" && uid != environmentUID {
				return invocation.UsageFailure("--spec placement UID must match --sandbox-uid")
			}
			if environment != "" {
				target.Name = environment
			}
			if environmentUID != "" {
				target.Uid = environmentUID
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
				if err := a.resolveCreateTarget(ctx, target, request.Identity); err != nil {
					return err
				}
			}
			response, err := client.CreateSession(ctx, request)
			if err != nil {
				failure := invocation.GRPCFailure(ctx, err)
				if details, ok := failure.(*invocation.Failure); ok && discovered {
					details.Message += fmt.Sprintf(" (Sandbox %s UID %s, Identity %s UID %s)",
						target.GetName(), target.GetUid(), request.GetIdentity().GetName(), request.GetIdentity().GetUid())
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
	command.Flags().StringVar(&environment, "sandbox", "", "name of the existing Sandbox")
	command.Flags().StringVar(&environmentUID, "sandbox-uid", "", "pin the exact Sandbox UID")
	command.Flags().StringVar(&identity, "identity", "", "expected name of the Identity the Sandbox runs as")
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

func (a *commands) resolveCreateTarget(ctx context.Context, target *sessionpb.ExactEnvironment, identity *identitypb.Identity) error {
	connection, err := a.ConnectGRPC("ENVIRONMENTS")
	if err != nil {
		return err
	}
	defer connection.Close()
	client := environmentpb.NewEnvironmentServiceClient(connection)
	descriptor, err := environments.LookupByName(ctx, client, target.GetName())
	if err != nil {
		return err
	}
	target.Name = descriptor.GetName()
	target.Uid = descriptor.GetUid()
	name, uid := descriptor.GetIdentityName(), descriptor.GetIdentityUid()
	if name != "" && identity.GetName() != "" && identity.GetName() != name {
		return invocation.ClientFailure(invocation.ExitRefused, "FAILED_PRECONDITION",
			"Sandbox %s UID %s acts as Identity %s, expected %s", target.GetName(), target.GetUid(), name, identity.GetName())
	}
	if uid != "" && identity.GetUid() != uid {
		return invocation.ClientFailure(invocation.ExitRefused, "FAILED_PRECONDITION",
			"Sandbox %s UID %s acts as Identity UID %s, expected %s", target.GetName(), target.GetUid(), uid, identity.GetUid())
	}
	if identity.Name == "" && uid == identity.Uid {
		identity.Name = name
	}
	return nil
}

func (a *commands) submitInputCommand() *cobra.Command {
	var commandID, text string
	command := &cobra.Command{
		Use:   "submit-input SESSION_ID --command-id ID --text TEXT",
		Short: "Queue input for a Session",
		Long: `For follow-ups with an existing worker, prefer agentplane notifications send when authorized.
It uses inbox access without Action approval. See agentplane guide /notifications/messages.md.

Calls SessionDispatcherService.SubmitInput. The caller supplies COMMAND_ID; it is an idempotency key and is
never generated or replaced by this CLI. The response is the Dispatcher record, not proof that the
runner received the input. After an unknown outcome, use get-dispatch with the same command ID.`,
		Args: cobra.ExactArgs(1),
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if args[0] == "" || commandID == "" {
				return invocation.UsageFailure("SESSION_ID and --command-id must be non-empty")
			}
			response, err := client.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
				SessionId: args[0], CommandId: commandID, Text: text,
			})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetDispatch() == nil {
				return invocation.InvalidResponse("SubmitInput returned no dispatch")
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Dispatch{response.GetDispatch()}, dispatchLine, protojson.MarshalOptions{})
		}),
	}
	command.Flags().StringVar(&commandID, "command-id", "", "caller-held idempotency key for this input")
	command.Flags().StringVar(&text, "text", "", "text to submit to the Session")
	for _, flag := range []string{"command-id", "text"} {
		_ = command.MarkFlagRequired(flag)
	}
	return command
}

func (a *commands) listSessionsCommand() *cobra.Command {
	var limit uint32
	var pageToken string
	command := &cobra.Command{
		Use:   "list [--limit N] [--after TOKEN]",
		Short: "Discover current Dispatcher Sessions",
		Long: `Lists one bounded page in Session ID order, including waiting and failed Sessions.
This reads the Dispatcher only: the environment and History may be unavailable or have no record yet.
The caller sees only records authorized by its retained owner identity or configured backend authority.
This is not retained History or environment-free central Session discovery.`,
		Args: cobra.NoArgs,
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, _ []string) error {
			if limit < 1 || limit > 100 {
				return invocation.UsageFailure("--limit must be between 1 and 100")
			}
			response, err := client.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{Limit: limit, PageToken: pageToken})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if a.JSON() {
				return invocation.ShowProto(a.Invocation, []*dispatcherpb.ListSessionsResponse{response}, nil, protojson.MarshalOptions{})
			}
			if err := invocation.ShowProto(a.Invocation, response.GetSessions(), sessionLine, protojson.MarshalOptions{}); err != nil {
				return err
			}
			if response.GetNextPageToken() != "" {
				fmt.Fprintf(a.Stderr(), "more may follow: --after %s\n", response.GetNextPageToken())
			}
			return nil
		}),
	}
	command.Flags().Uint32Var(&limit, "limit", 50, "maximum Sessions returned (1-100)")
	command.Flags().StringVar(&pageToken, "after", "", "continue with the previous page's nextPageToken")
	return command
}

func (a *commands) getDispatchCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get-dispatch COMMAND_ID",
		Short: "Read a Dispatcher command record",
		Long:  "Calls SessionDispatcherService.GetDispatch. Use the caller-held COMMAND_ID to inspect an input's authoritative Dispatcher receipt after an unknown outcome.",
		Args:  cobra.ExactArgs(1),
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if args[0] == "" {
				return invocation.UsageFailure("COMMAND_ID must not be empty")
			}
			response, err := client.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetDispatch() == nil {
				return invocation.InvalidResponse("GetDispatch returned no dispatch")
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Dispatch{response.GetDispatch()}, dispatchLine, protojson.MarshalOptions{})
		}),
	}
}

// TODO: Align cancel-input with the CancelInput Action: require the Session ID and
// command ID so the Dispatcher checks both ownership and command kind. Reserve the
// broader CancelDispatch RPC for explicitly cancelling arbitrary dispatches.
func (a *commands) cancelInputCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel-input COMMAND_ID",
		Short: "Cancel an input before delivery begins",
		Long: `Calls SessionDispatcherService.CancelDispatch for the caller-held input COMMAND_ID. It only cancels while the
Dispatcher has not begun forwarding the input. QUEUED alone does not prove cancellability after a
lost reply. After an unknown outcome, use get-dispatch with the same COMMAND_ID.`,
		Args: cobra.ExactArgs(1),
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if args[0] == "" {
				return invocation.UsageFailure("COMMAND_ID must not be empty")
			}
			response, err := client.CancelDispatch(ctx, &dispatcherpb.CancelDispatchRequest{CommandId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetDispatch() == nil {
				return invocation.InvalidResponse("CancelDispatch returned no dispatch")
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Dispatch{response.GetDispatch()}, dispatchLine, protojson.MarshalOptions{})
		}),
	}
}

func (a *commands) interruptTurnCommand() *cobra.Command {
	var commandID, turnID string
	command := &cobra.Command{
		Use:   "interrupt-turn SESSION_ID --command-id ID --turn-id ID",
		Short: "Interrupt the Session's current turn",
		Long: `Queues an interrupt for the exact turn. COMMAND_ID is caller-held and is
the idempotency key; it is not generated or replaced by this CLI.`,
		Args: cobra.ExactArgs(1),
		RunE: a.sessionCommand(func(ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if args[0] == "" || commandID == "" || turnID == "" {
				return invocation.UsageFailure("SESSION_ID, --command-id and --turn-id must be non-empty")
			}
			response, err := client.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{
				SessionId: args[0], CommandId: commandID, TurnId: turnID,
			})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetDispatch() == nil {
				return invocation.InvalidResponse("InterruptTurn returned no dispatch")
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Dispatch{response.GetDispatch()}, dispatchLine, protojson.MarshalOptions{})
		}),
	}
	command.Flags().StringVar(&commandID, "command-id", "", "caller-held idempotency key")
	command.Flags().StringVar(&turnID, "turn-id", "", "ID of the turn to interrupt")
	for _, flag := range []string{"command-id", "turn-id"} {
		_ = command.MarkFlagRequired(flag)
	}
	return command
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
		target.GetName(),
		"Kubernetes Sandbox UID "+uid,
	)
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
	if identity.GetName() == "" || identity.GetUid() == "" {
		return "", invocation.InvalidResponse("no exact acting Identity in the Session")
	}
	return line + invocation.Fields("Identity "+identity.GetName(), "Identity UID "+identity.GetUid()), nil
}

func dispatchLine(dispatch *dispatcherpb.Dispatch) (string, error) {
	if dispatch.GetCommandId() == "" {
		return "", invocation.InvalidResponse("no command ID in the dispatch")
	}
	line := invocation.Fields(
		dispatch.GetCommandId(),
		invocation.EnumSuffix(dispatchstate.NormalizeDeliveryState(dispatch.GetState()).String(), "DELIVERY_STATE_"),
		invocation.EnumSuffix(dispatch.GetOperation().String(), "OPERATION_"),
		dispatch.GetSessionId(),
		"Environment UID "+dispatch.GetEnvironmentUid(),
	)
	if dispatch.Reason != nil {
		line += invocation.Fields("reason", fmt.Sprintf("%q", dispatch.GetReason()))
	}
	return line, nil
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).dispatcherCommand()
}
