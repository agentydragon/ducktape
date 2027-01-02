package cli

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/spf13/cobra"
)

func (a *app) guideCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "guide [PATH]",
		Short:   "Read an Agentplane guide from the docs service",
		Long:    "Read /index.md or pass a Markdown path exactly as listed in the index.",
		Example: "  agentplane guide /egress/credentials.md",
		Args:    cobra.MaximumNArgs(1),
		RunE: invocation.GRPCCommand(a.Invocation, docspb.DocsService_ServiceDesc.ServiceName, docspb.NewDocsServiceClient, func(ctx context.Context, client docspb.DocsServiceClient, args []string) error {
			request := &docspb.GetGuideRequest{}
			if len(args) == 1 {
				request.Path = args[0]
			}
			guide, err := client.GetGuide(ctx, request)
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showRPCProto(guide)
		}),
	}
}
