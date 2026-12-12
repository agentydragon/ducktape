package actions

import "github.com/spf13/cobra"

func (a *commands) actionsGuideCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "guide [NAME]",
		Short: "Read an Action workflow guide",
		Long:  "Reads the shared docs service (AGENTPLANE_DOCS_URL). Omit NAME for the Action index.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := "actions"
			if len(args) == 1 && args[0] != "index" {
				name = "actions/" + args[0]
			}
			guide, err := a.ReadGuide(name)
			if err != nil {
				return err
			}
			if len(args) == 0 || args[0] == "index" {
				guide.Name = "index"
			} else {
				guide.Name = args[0]
			}
			return a.ShowValue(guide, guide.Markdown)
		},
	}
}
