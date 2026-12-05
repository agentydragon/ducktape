package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/prometheus/procfs"
	"github.com/spf13/cobra"
)

func newCommand() *cobra.Command {
	var (
		outputRoot string
		prune      bool
		showAll    bool
		sizes      bool
		workers    int
	)
	root := &cobra.Command{
		Use: "workspace-gc", Short: "Inspect and reclaim stale local development state",
		SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	bases := &cobra.Command{
		Use: "bazel-bases", Short: "Inspect unused Bazel output bases",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			ctx := command.Context()
			if workers < 1 {
				return errors.New("--workers must be at least 1")
			}
			if sizes && prune {
				return errors.New("--sizes is available in preview mode")
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if outputRoot == "" {
				cache, err := os.UserCacheDir()
				if err != nil {
					return err
				}
				account, err := user.Current()
				if err != nil {
					return err
				}
				outputRoot = filepath.Join(cache, "bazel", "_bazel_"+account.Username)
			}
			locations, discoveryErr := discoverBases(outputRoot, filepath.Join(home, ".claude", "session-env"))
			report := newReport(command.OutOrStdout(), command.ErrOrStderr(), prune, showAll, sizes, locations)
			if log, err := report.openLog(home); err == nil {
				defer log.Close()
			} else {
				report.warn("Cannot open detail log: " + err.Error())
			}
			report.progress(false)

			if len(locations) != 0 {
				proc, err := procfs.NewDefaultFS()
				if err != nil {
					return err
				}
				read := func(ctx context.Context) (hostState, error) { return readHost(ctx, proc) }
				initial, err := read(ctx)
				if err != nil {
					report.finish(ctx.Err() != nil)
					return err
				}
				runBases(ctx, locations, workers, prune, baseOperations{
					inspect: func(location baseLocation) baseFinding { return inspectBase(location, initial) },
					remove:  func(ctx context.Context, item baseFinding) removalResult { return removeBase(ctx, item, read) },
				}, report)
			}
			report.finish(ctx.Err() != nil)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if report.removals[failed]+report.removals[pending] > 0 {
				return errors.Join(discoveryErr, errors.New("some output-base deletions are incomplete"))
			}
			return discoveryErr
		},
	}
	bases.Flags().StringVar(&outputRoot, "bazel-output-user-root", "", "Override the default Bazel output user root")
	bases.Flags().BoolVar(&prune, "delete", false, "Remove eligible output bases")
	bases.Flags().BoolVar(&showAll, "all", false, "Show individual findings and removals")
	bases.Flags().BoolVar(&sizes, "sizes", false, "Measure allocated size of eligible bases in preview")
	bases.Flags().IntVar(&workers, "workers", min(runtime.GOMAXPROCS(0), 8), "Concurrent inspections")
	root.AddCommand(bases)
	return root
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newCommand().ExecuteContext(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "workspace-gc:", err)
		os.Exit(1)
	}
}
