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

type commandOptions struct {
	outputRoot, repo      string
	showAll, sizes, noPRs bool
	workers               int
}

type cleanupScope struct {
	bases, worktrees, branches, repoCache, foreignClones bool
}

func newCommand() *cobra.Command {
	opts := commandOptions{}
	root := &cobra.Command{
		Use: "workspace-gc", Short: "Inspect and reclaim stale local development state",
		SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	flags := root.PersistentFlags()
	flags.StringVar(&opts.outputRoot, "bazel-output-user-root", "", "Override the default Bazel output user root")
	flags.StringVar(&opts.repo, "repo", ".", "Path inside the Git repository to inspect")
	flags.BoolVar(&opts.noPRs, "no-prs", false, "Skip GitHub PR lookups")
	flags.BoolVar(&opts.showAll, "all", false, "Show individual findings and removals")
	flags.BoolVar(&opts.sizes, "sizes", false, "Measure allocated size of eligible Bazel bases and repo-cache entries in preview")
	flags.IntVar(&opts.workers, "workers", min(runtime.GOMAXPROCS(0), 8), "Concurrent Bazel inspections")

	all := cleanupScope{bases: true, worktrees: true, branches: true, repoCache: true, foreignClones: true}
	opts.bind(root, all, "prune")
	root.AddCommand(
		opts.bind(&cobra.Command{Use: "all", Short: "Inspect Git worktrees, local branches, independent clones, and Bazel caches"}, all, "prune"),
		opts.bind(&cobra.Command{Use: "worktrees", Short: "Inspect Git worktrees"}, cleanupScope{worktrees: true}, "prune"),
		opts.bind(&cobra.Command{Use: "branches", Short: "Inspect local Git branches"}, cleanupScope{branches: true}, "prune"),
		opts.bind(&cobra.Command{Use: "bazel-bases", Short: "Inspect unused Bazel output bases"}, cleanupScope{bases: true}, "delete"),
		opts.bind(&cobra.Command{Use: "repo-cache", Short: "Inspect unreferenced Bazel repository contents"}, cleanupScope{repoCache: true}, "delete"),
	)
	return root
}

func (opts *commandOptions) bind(command *cobra.Command, scope cleanupScope, flag string) *cobra.Command {
	var prune, deleteForeignClones bool
	if scope.foreignClones {
		command.Flags().BoolVar(&deleteForeignClones, "delete-foreign-clones", false, "With --prune, also remove eligible independent clones of this repo")
	}
	command.Flags().BoolVar(&prune, flag, false, "Remove eligible items in this command's scope")
	command.Args = cobra.NoArgs
	command.RunE = func(command *cobra.Command, _ []string) error {
		return opts.run(command, scope, prune, prune && deleteForeignClones)
	}
	return command
}

func defaultBazelOutputRoot() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	account, err := user.Current()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "bazel", "_bazel_"+account.Username), nil
}

func (opts commandOptions) run(command *cobra.Command, scope cleanupScope, prune, deleteForeignClones bool) error {
	ctx := command.Context()
	if opts.workers < 1 {
		return errors.New("--workers must be at least 1")
	}
	if opts.sizes && prune {
		return errors.New("--sizes is available in preview mode")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var baseErr error
	if (scope.bases || scope.repoCache) && opts.outputRoot == "" {
		opts.outputRoot, baseErr = defaultBazelOutputRoot()
	}
	sessionRoot := filepath.Join(home, ".claude", "session-env")
	var cache *repoCachePlan
	if scope.repoCache && baseErr == nil {
		cache = &repoCachePlan{outputRoot: opts.outputRoot, sessionRoot: sessionRoot}
	}
	report := newReport(command.OutOrStdout(), command.ErrOrStderr(), prune, opts.showAll, opts.sizes, nil)
	if !scope.bases {
		delete(report.rows, bazelBases)
	}
	report.deleteForeignClones = deleteForeignClones
	if log, err := report.openLog(home); err == nil {
		defer log.Close()
	} else {
		report.warn("Cannot open detail log: " + err.Error())
	}
	defer report.stopProgress()

	var prepare func(context.Context) baseStartup
	if scope.bases && baseErr == nil {
		prepare = func(ctx context.Context) baseStartup {
			return prepareBazel(ctx, opts.outputRoot, sessionRoot, prune)
		}
	}
	var cloneBases chan baseFinding
	if scope.foreignClones {
		cloneBases = make(chan baseFinding)
	}
	var events <-chan gitEvent
	if scope.worktrees || scope.branches {
		plan := gitPlan{
			path: opts.repo, worktrees: scope.worktrees, branches: scope.branches, prune: prune,
			cloneBases: cloneBases, deleteForeignClones: deleteForeignClones,
			cloneRecoveryDir: filepath.Join(stateDirectory(home), "clone-recovery"),
		}
		if !opts.noPRs {
			plan.lookup = lookupPullRequests
		}
		events = startGitCleanup(ctx, plan)
	}
	err = runCleanup(ctx, prepare, opts.workers, prune, report, events, cache, cloneBases)
	report.finish(ctx.Err() != nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if report.failures() > 0 {
		err = errors.Join(err, errors.New("some deletions are incomplete"))
	}
	return errors.Join(baseErr, err)
}

func prepareBazel(ctx context.Context, outputRoot, sessionRoot string, prune bool) baseStartup {
	locations, err := discoverBases(outputRoot, sessionRoot)
	if err != nil || len(locations) == 0 {
		return baseStartup{err: err}
	}
	operations, err := bazelOperations(ctx)
	if err != nil {
		return baseStartup{err: err}
	}
	startup := baseStartup{locations: locations, operations: operations}
	if prune {
		paths := make([]string, 0, len(locations))
		for _, location := range locations {
			paths = append(paths, location.path)
		}
		startup.filesystems = measureFilesystems(paths)
	}
	return startup
}

func bazelOperations(ctx context.Context) (baseOperations, error) {
	proc, err := procfs.NewDefaultFS()
	if err != nil {
		return baseOperations{}, err
	}
	read := func(ctx context.Context) (hostState, error) { return readHost(ctx, proc) }
	initial, err := read(ctx)
	if err != nil {
		return baseOperations{}, err
	}
	return baseOperations{
		inspect: func(location baseLocation) baseFinding { return inspectBase(location, initial) },
		remove: func(ctx context.Context, item baseFinding, onDetach func(string)) removalResult {
			return removeBase(ctx, item, read, onDetach)
		},
	}, nil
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
