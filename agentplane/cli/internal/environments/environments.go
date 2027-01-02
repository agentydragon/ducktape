package environments

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/readiness"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/spf13/cobra"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func (a *commands) environmentsCommand() *cobra.Command {
	return invocation.Group("environments", "Wait for or resume an Environment",
		`Calls the EnvironmentService entry in AGENTPLANE_RPC_SERVICES.
For manager commands use https and configure AGENTPLANE_ENVIRONMENTS_CA_FILE,
AGENTPLANE_ENVIRONMENTS_CERT_FILE, AGENTPLANE_ENVIRONMENTS_KEY_FILE and
AGENTPLANE_ENVIRONMENTS_CLIENT_URI instead of a bearer credential.
Explicit resume still requires current backend policy.`,
		a.resumeEnvironmentCommand(), a.waitEnvironmentCommand())
}

func (a *commands) waitEnvironmentCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "wait UID",
		Short: "Watch an exact Environment UID until it is ready",
		Long:  "Watch until observed readiness is READY or --timeout expires. Print the last WatchEnvironmentResponse received. With --timeout 0, read just the initial snapshot.",
		Args:  cobra.ExactArgs(1),
		RunE: a.environmentCommand(func(ctx context.Context, client environmentpb.EnvironmentServiceClient, args []string) error {
			if args[0] == "" {
				return invocation.UsageFailure("Environment UID must not be empty")
			}
			result := readiness.Wait(ctx, client, args[0])
			if result.Last != nil {
				if err := invocation.ShowProto(a.Invocation, []*environmentpb.WatchEnvironmentResponse{result.Last},
					protojson.MarshalOptions{UseProtoNames: true}); err != nil {
					return err
				}
			}
			switch result.Outcome {
			case readiness.Ready:
				return nil
			case readiness.NotReady:
				if _, bounded := ctx.Deadline(); bounded {
					return invocation.ClientFailure(invocation.ExitTransient, "DEADLINE_EXCEEDED", "Environment %s did not reach readiness within the wait", args[0])
				}
				return invocation.ClientFailure(invocation.ExitTransient, "NOT_READY", "Environment %s is not ready", args[0])
			default:
				return invocation.GRPCFailure(ctx, result.Err)
			}
		}),
	}
}

func (a *commands) resumeEnvironmentCommand() *cobra.Command {
	var resumeToken string
	resume := a.environmentCommand(func(ctx context.Context, client environmentpb.EnvironmentServiceClient, args []string) error {
		request := &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: args[0], ResumeToken: resumeToken}
		response, err := client.ResumeEnvironment(ctx, request)
		if err != nil {
			return resumeFailure(ctx, err)
		}
		if response.GetEnvironmentUid() != request.GetEnvironmentUid() {
			return invocation.InvalidResponse("ResumeEnvironment returned a different target")
		}
		return invocation.ShowProto(a.Invocation, []*environmentpb.ResumeEnvironmentResponse{response},
			protojson.MarshalOptions{UseProtoNames: true})
	})
	command := &cobra.Command{
		Use:   "resume UID --resume-token TOKEN",
		Short: "Request resume of one exact eligible environment",
		Long: `Requests desired running state for the exact existing Environment using a fresh opaque token from rpc environments GetEnvironment.
The token binds the request to the Environment UID and observed wake generation; the backend rechecks current caller policy.
REQUESTED is acceptance, not readiness. Use rpc environments GetEnvironment to read current readiness before issuing new
work. If the reply is uncertain, refresh the exact target and use only a fresh descriptor's token for another explicit
request. This command never retries the mutation or replays an earlier command.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return invocation.UsageFailure("Environment UID must not be empty")
			}
			if resumeToken == "" {
				return invocation.UsageFailure("--resume-token must not be empty")
			}
			return resume(cmd, args)
		},
	}
	command.Flags().StringVar(&resumeToken, "resume-token", "", "opaque precondition returned by GetEnvironment for this exact Environment generation")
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
	return invocation.GRPCCommand(a.Invocation, environmentpb.EnvironmentService_ServiceDesc.ServiceName, environmentpb.NewEnvironmentServiceClient, run)
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).environmentsCommand()
}
