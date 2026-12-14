package environments

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/spf13/cobra"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const maxEnvironmentPage = 100

func (a *commands) environmentsCommand() *cobra.Command {
	return invocation.Group("environments", "Discover existing environments this account may use",
		`Discovers Sandboxes and refreshes exact Sandbox identities for the authenticated caller.
Uses AGENTPLANE_ENVIRONMENTS_URL and its optional AGENTPLANE_ENVIRONMENTS_CREDENTIAL bearer.
For manager commands use https and configure AGENTPLANE_ENVIRONMENTS_CA_FILE,
AGENTPLANE_ENVIRONMENTS_CERT_FILE, AGENTPLANE_ENVIRONMENTS_KEY_FILE and
AGENTPLANE_ENVIRONMENTS_CLIENT_URI instead of a bearer credential.
Explicit resume still requires current backend policy.`,
		a.listEnvironmentsCommand(), a.getEnvironmentCommand(), a.resumeEnvironmentCommand(), a.volumesCommand(), a.createEnvironmentCommand())
}

func (a *commands) resumeEnvironmentCommand() *cobra.Command {
	var resumeToken string
	resume := a.environmentCommand(func(ctx context.Context, client environmentpb.EnvironmentServiceClient, args []string) error {
		target := exactTarget(args)
		request := &environmentpb.ResumeEnvironmentRequest{ResumeToken: resumeToken}
		if target.GetName() != "" || target.GetNamespace() != "" {
			if _, err := ReadExact(ctx, client, target); err != nil {
				return err
			}
		}
		request.Environment = &environmentpb.EnvironmentSelector{Uid: target.GetUid()}
		response, err := client.ResumeEnvironment(ctx, request)
		if err != nil {
			return resumeFailure(ctx, err)
		}
		if !matchesExactTarget(response.GetTarget(), target) {
			return invocation.InvalidResponse("ResumeEnvironment returned a different target")
		}
		if a.JSON() {
			return a.writeProtoJSON(response)
		}
		if _, err := fmt.Fprintln(a.Stdout(), environmentResumeText(response)); err != nil {
			return invocation.ClientFailure(invocation.ExitRefused, "INTERNAL", "write stdout: %v", err)
		}
		return nil
	})
	command := &cobra.Command{
		Use:   "resume [[NAMESPACE] NAME] UID --resume-token TOKEN",
		Short: "Request resume of one exact eligible environment",
		Long: `Requests desired running state for the exact existing Sandbox using a fresh opaque token from environments get.
The token binds the request to the Sandbox UID and observed wake generation; the backend rechecks current caller policy.
REQUESTED is acceptance, not readiness. Refresh with environments get to read current readiness before issuing new
work. If the reply is uncertain, refresh the exact target and use only a fresh descriptor's token for another explicit
request. This command never retries the mutation or replays an earlier command.`,
		Args: cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			if resumeToken == "" {
				return invocation.UsageFailure("--resume-token must not be empty")
			}
			return resume(cmd, args)
		},
	}
	command.Flags().StringVar(&resumeToken, "resume-token", "", "opaque precondition returned by environments get for this exact Sandbox generation")
	_ = command.MarkFlagRequired("resume-token")
	return command
}

func resumeFailure(ctx context.Context, err error) error {
	failureErr := invocation.GRPCFailure(ctx, err)
	if failure, ok := failureErr.(*invocation.Failure); ok {
		var detailError error
		if converted, isStatus := status.FromError(err); isStatus {
			for _, detail := range converted.Details() {
				switch typed := detail.(type) {
				case *environmentlifecyclepb.ResumeEligibility:
					encoded, marshalErr := invocation.ProtoJSONWithOptions(typed, protojson.MarshalOptions{UseProtoNames: true})
					if marshalErr != nil {
						detailError = errors.Join(detailError, fmt.Errorf("encode resume eligibility: %w", marshalErr))
					} else {
						failure.ResumeEligibility = encoded
					}
				case *environmentlifecyclepb.WakeAssessment:
					encoded, marshalErr := invocation.ProtoJSONWithOptions(typed, protojson.MarshalOptions{UseProtoNames: true})
					if marshalErr != nil {
						detailError = errors.Join(detailError, fmt.Errorf("encode wake assessment: %w", marshalErr))
					} else {
						failure.WakeAssessment = encoded
					}
					if typed.GetState() == environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN {
						failure.Exit = invocation.ExitExecutionUnknown
					}
				}
			}
		}
		if detailError != nil {
			failure.Message += "; " + detailError.Error()
		}
	}
	return failureErr
}

func (a *commands) environmentCommand(run func(context.Context, environmentpb.EnvironmentServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, "ENVIRONMENTS", environmentpb.NewEnvironmentServiceClient, run)
}

func (a *commands) listEnvironmentsCommand() *cobra.Command {
	var limit int
	var pageToken string
	command := &cobra.Command{
		Use:   "list [--limit N] [--after TOKEN]",
		Short: "List one page of usable existing environments",
		Long: `Lists current Sandboxes bound to the authenticated Identity. Follow the returned continuation using
--after with the same Identity. An empty list can mean the target is outside this Identity's view.
Refresh the same Sandbox with environments get --uid UID.`,
		Args: cobra.NoArgs,
		RunE: a.environmentCommand(func(ctx context.Context, client environmentpb.EnvironmentServiceClient, _ []string) error {
			if limit < 1 || limit > maxEnvironmentPage {
				return invocation.UsageFailure("--limit must be between 1 and %d", maxEnvironmentPage)
			}
			response, err := client.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: uint32(limit), PageToken: pageToken})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showEnvironmentPage(response)
		}),
	}
	command.Flags().IntVar(&limit, "limit", 50, "maximum Sandbox objects inspected (1-100)")
	command.Flags().StringVar(&pageToken, "after", "", "continue with the previous page's next_page_token")
	return command
}

func (a *commands) getEnvironmentCommand() *cobra.Command {
	var byUID bool
	cmd := &cobra.Command{
		Use:   "get {NAME | --uid UID | [NAMESPACE] NAME UID}",
		Short: "Discover a Sandbox by name or refresh an exact UID",
		Long: `Fetch current readiness, explicit-resume eligibility, token and runtime facts.
Use the returned target UID for follow-up operations on the same Sandbox.`,
		Args: cobra.RangeArgs(1, 3),
		RunE: a.environmentCommand(func(ctx context.Context, client environmentpb.EnvironmentServiceClient, args []string) error {
			if byUID && len(args) != 1 {
				return errors.New("--uid takes one UID")
			}
			if !byUID && len(args) == 1 {
				response, err := LookupByName(ctx, client, args[0])
				if err != nil {
					return err
				}
				return a.showEnvironment(response)
			}
			response, err := ReadExact(ctx, client, exactTarget(args))
			if err != nil {
				return err
			}
			return a.showEnvironment(response)
		}),
	}
	cmd.Flags().BoolVar(&byUID, "uid", false, "Interpret the argument as an immutable Environment UID")
	return cmd
}

func exactTarget(args []string) *identitypb.EnvironmentTarget {
	if len(args) == 1 {
		return &identitypb.EnvironmentTarget{Uid: args[0]}
	}
	if len(args) == 3 {
		return &identitypb.EnvironmentTarget{Namespace: args[0], Name: args[1], Uid: args[2]}
	}
	return &identitypb.EnvironmentTarget{Name: args[0], Uid: args[1]}
}

func matchesExactTarget(actual, requested *identitypb.EnvironmentTarget) bool {
	namespace := requested.GetNamespace()
	return actual != nil && actual.GetUid() != "" && actual.GetName() != "" && (requested.GetName() == "" || actual.GetName() == requested.GetName()) &&
		actual.GetUid() == requested.GetUid() && (namespace == "" || actual.GetNamespace() == namespace)
}

func ReadExact(ctx context.Context, client environmentpb.EnvironmentServiceClient, target *identitypb.EnvironmentTarget) (*environmentpb.EnvironmentDescriptor, error) {
	request := &environmentpb.GetEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: target.GetUid()}}
	response, err := client.GetEnvironment(ctx, request)
	if err != nil {
		return nil, invocation.GRPCFailure(ctx, err)
	}
	if !matchesExactTarget(response.GetTarget(), target) {
		return nil, invocation.InvalidResponse("GetEnvironment returned an incomplete or different target")
	}
	return response, nil
}

func LookupByName(ctx context.Context, client environmentpb.EnvironmentServiceClient, name string) (*environmentpb.EnvironmentDescriptor, error) {
	response, err := client.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{Name: name})
	if err != nil {
		return nil, invocation.GRPCFailure(ctx, err)
	}
	target := response.GetTarget()
	if target.GetName() != name || target.GetUid() == "" {
		return nil, invocation.InvalidResponse("GetEnvironmentByName returned an incomplete or different target")
	}
	return response, nil
}

func (a *commands) showEnvironmentPage(response *environmentpb.ListEnvironmentsResponse) error {
	if a.JSON() {
		return a.writeProtoJSON(response)
	}
	for _, environment := range response.GetItems() {
		if _, err := fmt.Fprintln(a.Stdout(), environmentText(environment)); err != nil {
			return invocation.ClientFailure(invocation.ExitRefused, "INTERNAL", "write stdout: %v", err)
		}
	}
	if response.GetNextPageToken() != "" {
		fmt.Fprintf(a.Stderr(), "more may follow: --after %s\n", response.GetNextPageToken())
	}
	return nil
}

func (a *commands) showEnvironment(environment *environmentpb.EnvironmentDescriptor) error {
	if a.JSON() {
		return a.writeProtoJSON(environment)
	}
	if _, err := fmt.Fprintln(a.Stdout(), environmentText(environment)); err != nil {
		return invocation.ClientFailure(invocation.ExitRefused, "INTERNAL", "write stdout: %v", err)
	}
	return nil
}

func (a *commands) writeProtoJSON(message proto.Message) error {
	return invocation.ShowProto(a.Invocation, []proto.Message{message}, nil, protojson.MarshalOptions{UseProtoNames: true})
}

func environmentText(environment *environmentpb.EnvironmentDescriptor) string {
	var output strings.Builder
	target := environment.GetTarget()
	configuration := environment.GetConfiguration()
	state := environment.GetObservedState()
	actions := environment.GetActions()
	fmt.Fprintf(&output, "%s/%s uid=%s readiness=%s", target.GetNamespace(), target.GetName(), target.GetUid(), state.GetReadiness().GetState())
	if environment.GetIdentityName() != "" {
		fmt.Fprintf(&output, " identity=%s", environment.GetIdentityName())
	} else if account := environment.GetExecutionAccount(); account != nil && account.GetAccount() != nil {
		fmt.Fprintf(&output, " account=%s/%s uid=%s", account.GetAccount().GetNamespace(), account.GetAccount().GetName(), account.GetUid())
	}
	fmt.Fprintf(&output, " mode=%s automatic_wake=%s wake_on_send=%t", state.GetOperatingMode(), actions.GetAutomaticWake(), configuration.GetWakeOnSend())
	eligibility := actions.GetResumeEligibility()
	fmt.Fprintf(&output, " explicit_resume=%s reason=%s wake_generation=%d", eligibility.GetState(), eligibility.GetReason(), actions.GetWakeGeneration())
	if actions.GetResumeToken() != "" {
		fmt.Fprintf(&output, "\n  resume_token=%s", actions.GetResumeToken())
	}
	workspace := configuration.GetWorkspace()
	fmt.Fprintf(&output, " workspace=%s", workspace.GetAvailability())
	if workspace.GetAvailability() == environmentpb.Availability_AVAILABILITY_CONFIGURED {
		fmt.Fprintf(&output, " root=%s provenance=%s root_enforced=%t creates_missing_cwd=%t", workspace.GetRoot(), workspace.GetProvenance(), workspace.GetRootEnforced(), workspace.GetCreatesMissingCwd())
	}
	fmt.Fprintf(&output, " configurations=%s", configuration.GetConfigurationsAvailability())
	for _, runtime := range configuration.GetConfigurations() {
		fmt.Fprintf(&output, "\n  %s %s (%s) efforts=%s", runtime.GetHarness(), runtime.GetModel(), runtime.GetDisplayName(), strings.Join(runtime.GetReasoningEfforts(), ","))
	}
	if readiness := state.GetReadiness(); readiness.GetReason() != "" || readiness.GetDetail() != "" {
		fmt.Fprintf(&output, "\n  readiness_reason=%s detail=%q", readiness.GetReason(), readiness.GetDetail())
	}
	return output.String()
}

func environmentResumeText(response *environmentpb.ResumeEnvironmentResponse) string {
	target := response.GetTarget()
	line := fmt.Sprintf("%s/%s uid=%s outcome=%s", target.GetNamespace(), target.GetName(), target.GetUid(), response.GetOutcome())
	if response.WakeGeneration != nil {
		line += fmt.Sprintf(" wake_generation=%d", response.GetWakeGeneration())
	}
	return line + " ready=not-established"
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).environmentsCommand()
}
