package actions

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
)

func (a *commands) actionsCommand() *cobra.Command {
	return invocation.Group("actions", "Wait for or cancel an Action", "Read agentplane guide /actions/index.md for catalog, submission, and receipt RPCs.", a.waitCommand(), a.cancelCommand())
}

func (a *commands) actionCommand(run func(context.Context, action_servicepb.ActionServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, action_servicepb.ActionService_ServiceDesc.ServiceName, action_servicepb.NewActionServiceClient, run)
}

type target struct{ id, key string }

func newTarget(args []string, key string) (target, error) {
	if (len(args) == 1) == (key != "") {
		return target{}, invocation.UsageFailure("give exactly one of ID or --key KEY")
	}
	if len(args) == 1 {
		return target{id: args[0]}, nil
	}
	return target{key: key}, nil
}

func (a *commands) waitCommand() *cobra.Command {
	var key, until string
	command := &cobra.Command{
		Use:   "wait {ID | --key KEY} [--until decision|terminal]",
		Short: "Wait for an Action request to be decided or to finish",
		Long: `Follows ActionService.WatchActionRequest within --timeout (default 30s; 0 reads once). Prints the full ProtoJSON response it stopped on.
--until terminal (the default) waits for succeeded, failed, denied, cancelled or execution_unknown; decision
waits for the state to leave decision_pending.

Exit 0 only if the condition holds and the Action did not fail: 11 denied, 12 failed, 13 cancelled,
14 execution_unknown, 10 if --timeout ran out first. If the service is unreachable when it does, exit 3
with the last response on stdout. Ending the watch never cancels the Action.`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.actionCommand(func(ctx context.Context, client action_servicepb.ActionServiceClient, args []string) error {
			t, err := newTarget(args, key)
			if err != nil {
				return err
			}
			condition, err := parseUntil(until)
			if err != nil {
				return err
			}
			last, err := t.await(ctx, client, condition)
			if err != nil {
				return a.afterWait(last, err)
			}
			return a.finish(last, condition)
		}),
	}
	command.Flags().StringVar(&key, "key", "", "the idempotency key the request was submitted under")
	command.Flags().StringVar(&until, "until", "terminal", "decision or terminal")
	return command
}

func (a *commands) cancelCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel ID",
		Short: "Cancel an Action request",
		Long: `Calls ActionService.CancelActionRequest. Prints the outcome and receipt.
Exit 0 only for cancelled and already_cancelled, the withdrawal an independent alternative may follow.
16 too_late: dispatch was already claimed; follow the original to its outcome. 17 already_finished: read
the original and do not repeat work. After an ambiguous failure (3), cancel again or read the request.`,
		Args: cobra.ExactArgs(1),
		RunE: a.actionCommand(func(ctx context.Context, client action_servicepb.ActionServiceClient, args []string) error {
			response, err := client.CancelActionRequest(ctx, &action_servicepb.CancelActionRequestRequest{RequestId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			var code int
			switch response.GetOutcome() {
			case action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED,
				action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_CANCELLED:
			case action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_TOO_LATE:
				code = invocation.ExitTooLate
			case action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_FINISHED:
				code = invocation.ExitAlreadyFinished
			default:
				return invocation.InvalidResponse("unrecognized cancellation outcome %q", response.GetOutcome())
			}
			if err := invocation.ShowProto(a.Invocation, []*action_servicepb.CancelActionRequestResponse{response}, protojson.MarshalOptions{}); err != nil {
				return err
			}
			return invocation.ExitWith(code)
		}),
	}
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).actionsCommand()
}
