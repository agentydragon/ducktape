package cli

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/guides"
	"github.com/spf13/cobra"
)

func (a *app) guideCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "guide [PATH]",
		Short:   "Read an Agentplane guide from the docs service",
		Long:    "Read /index.md or pass a Markdown path exactly as listed in the index.",
		Example: "  agentplane guide /egress/credentials.md",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			path := guides.Index
			if len(args) == 1 {
				path = args[0]
			}
			base := a.Getenv("AGENTPLANE_DOCS_URL")
			if base == "" {
				return invocation.UsageFailure("AGENTPLANE_DOCS_URL is required to read guides")
			}
			ctx, cancel := a.Deadline()
			defer cancel()
			guide, err := guides.Read(ctx, base, path)
			if errors.Is(err, guides.ErrUnknownGuide) {
				return invocation.UsageFailure("unknown guide %q; run agentplane guide for the index", path)
			}
			if err != nil {
				return invocation.ClientFailure(invocation.ExitTransient, "UNAVAILABLE", "%v", err)
			}
			return a.WriteOutput([]byte(guide.Markdown))
		},
	}
}
