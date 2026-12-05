package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sync/errgroup"
)

type itemKind string

const (
	bazelBases   itemKind = "Bazel bases"
	gitWorktrees itemKind = "Worktrees"
	gitBranches  itemKind = "Branches"
)

type gitPlan struct {
	path                string
	worktrees, branches bool
	prune               bool
	lookup              pullRequests
}

type gitInventory struct {
	kind        itemKind
	total       int
	filesystems []filesystemUsage
}

type gitFinding struct {
	kind    itemKind
	item    string
	verdict verdict
	reason  string
}

type gitOutcome struct {
	kind   itemKind
	item   string
	status removalStatus
	reason string
}

type gitProblem struct {
	err   error
	fatal bool
}

type gitCheckingPRs struct{ active bool }

func findWorktree(
	ctx context.Context, repo gitRepository, tree gitWorktree, primary bool, use worktreeUse, prs []pullRequest,
) gitFinding {
	result := func(status verdict, reason string) gitFinding {
		return gitFinding{gitWorktrees, tree.path, status, reason}
	}
	if primary || tree.bare {
		return result(keep, "main checkout")
	}
	if reason := use.blocks(tree); reason != "" {
		return result(keep, reason)
	}
	exists, err := checkWorktreePath(tree.path)
	if err != nil {
		return result(review, err.Error())
	}
	if !exists {
		return result(candidate, "worktree directory is absent")
	}
	top, err := gitOutput(gitCommand(ctx, tree.path, "rev-parse", "--show-toplevel"))
	if err != nil || strings.TrimSuffix(top, "\n") != tree.path {
		return result(review, "Git could not confirm the worktree's checkout path")
	}
	status, err := gitOutput(gitCommand(ctx, tree.path, "status", "--porcelain=v1", "-z", "--untracked-files=normal"))
	if err != nil {
		return result(review, err.Error())
	}
	if status != "" {
		return result(keep, "uncommitted changes")
	}
	if number := openPR(prs); number != 0 {
		return result(keep, fmt.Sprintf("PR #%d is open", number))
	}
	if reason := repo.landed(ctx, tree.tip, prs); reason != "" {
		flagged, err := hasWorktreeIndexFlags(ctx, tree.path)
		if err != nil {
			return result(review, err.Error())
		}
		if flagged {
			return result(keep, worktreeIndexFlagsReason)
		}
		return result(candidate, reason)
	}
	return result(review, "worktree tip is not proven to have landed")
}

func findBranch(ctx context.Context, repo gitRepository, branch gitBranch, held int, prs []pullRequest) gitFinding {
	name := strings.TrimPrefix(branch.ref, "refs/heads/")
	result := func(status verdict, reason string) gitFinding {
		return gitFinding{gitBranches, name, status, reason}
	}
	if name == repo.name() {
		return result(keep, "default branch")
	}
	if held > 0 {
		return result(keep, "checked out in a retained worktree")
	}
	if number := openPR(prs); number != 0 {
		return result(keep, fmt.Sprintf("PR #%d is open", number))
	}
	if reason := repo.landed(ctx, branch.tip, prs); reason != "" {
		return result(candidate, reason)
	}
	return result(review, "branch tip is not proven to have landed")
}

func startGitCleanup(ctx context.Context, plan gitPlan) <-chan any {
	events := make(chan any)
	go func() {
		defer close(events)
		runGitCleanup(ctx, plan, events)
	}()
	return events
}

func runGitCleanup(ctx context.Context, plan gitPlan, events chan<- any) {
	repo, err := openGitRepository(ctx, plan.path)
	if err != nil {
		events <- gitProblem{err, true}
		return
	}
	trees, err := repo.worktrees(ctx)
	if err != nil {
		events <- gitProblem{err, true}
		return
	}
	var (
		branches []gitBranch
		refs     []string
		use      worktreeUse
	)
	if plan.worktrees {
		inventory := gitInventory{kind: gitWorktrees, total: len(trees)}
		if plan.prune {
			paths := make([]string, 0, len(trees)-1)
			for _, tree := range trees[1:] {
				paths = append(paths, tree.path)
			}
			inventory.filesystems = measureFilesystems(paths)
		}
		events <- inventory
		for _, tree := range trees {
			if tree.ref != "" {
				refs = append(refs, tree.ref)
			}
		}
		use, err = worktreeUsage(ctx, trees)
		if err != nil {
			events <- gitProblem{err, true}
			plan.worktrees = false
		}
	}
	if plan.branches {
		branches, err = repo.branches(ctx)
		if err != nil {
			events <- gitProblem{err, true}
		}
		events <- gitInventory{kind: gitBranches, total: len(branches)}
		for _, branch := range branches {
			refs = append(refs, branch.ref)
		}
	}

	var prs map[string][]pullRequest
	if plan.lookup != nil && ctx.Err() == nil {
		events <- gitCheckingPRs{true}
		prs, err = plan.lookup(ctx, repo, refs)
		events <- gitCheckingPRs{false}
		if err != nil && ctx.Err() == nil {
			events <- gitProblem{err, false}
		}
	}

	holders := map[string]int{}
	for _, tree := range trees {
		holders[tree.ref]++
	}
	var heldBranches, freeBranches []gitBranch
	for _, branch := range branches {
		if holders[branch.ref] > 0 {
			heldBranches = append(heldBranches, branch)
		} else {
			freeBranches = append(freeBranches, branch)
		}
	}
	handleBranch := func(branch gitBranch, held int) {
		finding := findBranch(ctx, repo, branch, held, prs[branch.ref])
		events <- finding
		if plan.prune && finding.verdict == candidate && ctx.Err() == nil {
			events <- gitRemoval(finding, repo.removeBranch(ctx, branch))
		}
	}

	var independent errgroup.Group
	independent.Go(func() error {
		for _, branch := range freeBranches {
			if ctx.Err() != nil {
				break
			}
			handleBranch(branch, 0)
		}
		return nil
	})

	if plan.worktrees {
		for i, tree := range trees {
			if ctx.Err() != nil {
				break
			}
			finding := findWorktree(ctx, repo, tree, i == 0, use, prs[tree.ref])
			events <- finding
			if finding.verdict != candidate {
				continue
			}
			if !plan.prune {
				holders[tree.ref]--
			} else if ctx.Err() == nil {
				outcome := gitRemoval(finding, repo.removeWorktree(ctx, tree))
				events <- outcome
				if outcome.status == removed {
					holders[tree.ref]--
				}
			}
		}
	}
	for _, branch := range heldBranches {
		if ctx.Err() != nil {
			break
		}
		handleBranch(branch, holders[branch.ref])
	}
	_ = independent.Wait()
}

type gitSkip string

func (s gitSkip) Error() string { return string(s) }

type gitRemovalWarning string

func (w gitRemovalWarning) Error() string { return string(w) }

func gitRemoval(item gitFinding, err error) gitOutcome {
	outcome := gitOutcome{kind: item.kind, item: item.item, status: removed}
	if err != nil {
		outcome.status, outcome.reason = failed, err.Error()
		var skip gitSkip
		var warning gitRemovalWarning
		switch {
		case errors.As(err, &skip), errors.Is(err, context.Canceled):
			outcome.status = skipped
		case errors.As(err, &warning):
			outcome.status = removed
		}
	}
	return outcome
}
