package cli

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
)

func (a *app) egressCommand() *cobra.Command {
	return invocation.Group("egress", "Read this account's effective egress rules",
		"Calls the EgressRulesService entry in AGENTPLANE_RPC_SERVICES.",
		&cobra.Command{
			Use:   "rules",
			Short: "Show the egress rules that apply to this account",
			Long: `EgressRulesService.GetRules: the ServiceAccount (subject) or Identity the credential proves, and the hosts, methods and paths its
egress policies allow. A rule with a credential also says where to send its placeholder, which you must
do yourself: the proxy swaps in the real value only where the placeholder is presented. Select a rule from
the output, for example with jq; the proxy alone decides what matches a call.`,
			Args: cobra.NoArgs,
			RunE: invocation.GRPCCommand(a.Invocation, egressrulespb.EgressRulesService_ServiceDesc.ServiceName, egressrulespb.NewEgressRulesServiceClient, func(ctx context.Context, client egressrulespb.EgressRulesServiceClient, _ []string) error {
				response, err := client.GetRules(ctx, &egressrulespb.GetRulesRequest{})
				if err != nil {
					return invocation.GRPCFailure(ctx, err)
				}
				return invocation.ShowProto(a.Invocation, []*egressrulespb.GetRulesResponse{response}, rulesText, protojson.MarshalOptions{EmitUnpopulated: true})
			}),
		})
}
