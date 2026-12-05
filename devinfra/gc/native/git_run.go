package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type itemKind string

const (
	bazelBases       itemKind = "Bazel bases"
	gitWorktrees     itemKind = "Worktrees"
	gitBranches      itemKind = "Branches"
	gitForeignClones itemKind = "Foreign clones"
)

type gitPlan struct {
	path                string
	worktrees, branches bool
	prune               bool
	lookup              pullRequests
	cloneBases          <-chan baseFinding
	deleteForeignClones bool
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

type gitRemovedCloneWorkspace string

func inspectWorktree(ctx context.Context, tree gitWorktree, primary bool, use worktreeUse) gitFinding {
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
	// A clean checkout still needs landed-work and open-PR checks.
	return result("", "")
}

type gitTarget struct {
	worktree *gitWorktree
	branch   gitBranch
}

func (t gitTarget) revision() gitBranch {
	if t.worktree != nil {
		return gitBranch{ref: t.worktree.ref, tip: t.worktree.tip}
	}
	return t.branch
}

func (t gitTarget) finding(status verdict, reason string) gitFinding {
	if t.worktree != nil {
		return gitFinding{gitWorktrees, t.worktree.path, status, reason}
	}
	return gitFinding{gitBranches, strings.TrimPrefix(t.branch.ref, "refs/heads/"), status, reason}
}

func (t gitTarget) remove(ctx context.Context, repo gitRepository) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if t.worktree != nil {
		return repo.removeWorktree(ctx, *t.worktree)
	}
	return repo.removeBranch(ctx, t.branch)
}

func findLandedGitItem(ctx context.Context, repo gitRepository, target gitTarget, prs []pullRequest) gitFinding {
	if number := openPR(prs); number != 0 {
		return target.finding(keep, fmt.Sprintf("PR #%d is open", number))
	}
	if reason := repo.landed(ctx, target.revision().tip, prs); reason != "" {
		if target.worktree != nil {
			flagged, err := hasWorktreeIndexFlags(ctx, target.worktree.path)
			if err != nil {
				return target.finding(review, err.Error())
			}
			if flagged {
				return target.finding(keep, worktreeIndexFlagsReason)
			}
		}
		return target.finding(candidate, reason)
	}
	if target.worktree != nil {
		return target.finding(review, "worktree tip is not proven to have landed")
	}
	return target.finding(review, "branch tip is not proven to have landed")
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
	if plan.cloneBases != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			runForeignClones(ctx, repo, trees, plan, events)
		}()
		defer func() { <-done }()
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

	var batches <-chan pullRequestBatch
	if plan.lookup != nil && len(refs) != 0 && ctx.Err() == nil {
		results := make(chan pullRequestBatch)
		batches = results
		events <- gitCheckingPRs{true}
		go func() {
			defer close(results)
			plan.lookup(ctx, repo, refs, results)
		}()
	}
	var inspections <-chan gitInspection
	if plan.worktrees {
		inspections = inspectGitWorktrees(ctx, trees, use)
	}
	runGitPipeline(ctx, repo, plan.prune, trees, branches, inspections, batches, events)
}

type gitInspection struct {
	target  gitTarget
	finding gitFinding
}

func inspectGitWorktrees(ctx context.Context, trees []gitWorktree, use worktreeUse) <-chan gitInspection {
	results := make(chan gitInspection)
	go func() {
		defer close(results)
		for i := range trees {
			if ctx.Err() != nil {
				return
			}
			tree := &trees[i]
			finding := inspectWorktree(ctx, *tree, i == 0, use)
			select {
			case results <- gitInspection{gitTarget{worktree: tree}, finding}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return results
}

type gitProofJob struct {
	target gitTarget
	prs    []pullRequest
}

type gitRemovalResult struct {
	target  gitTarget
	outcome gitOutcome
}

func runGitPipeline(
	ctx context.Context, repo gitRepository, prune bool, trees []gitWorktree, branches []gitBranch,
	inspections <-chan gitInspection, batches <-chan pullRequestBatch, events chan<- any,
) {
	// The coordinator owns queue state and ref dependencies. The workers
	// return exactly one result for each dispatched job, even on cancellation.
	var workers sync.WaitGroup
	defer workers.Wait()
	proofs, proved := make(chan gitProofJob), make(chan gitInspection)
	defer close(proofs)
	for range 2 {
		workers.Go(func() {
			for job := range proofs {
				proved <- gitInspection{job.target, findLandedGitItem(ctx, repo, job.target, job.prs)}
			}
		})
	}
	removedItems := make(chan gitRemovalResult)
	worktreeDeletes, branchDeletes := make(chan gitTarget), make(chan gitTarget)
	for _, jobs := range []chan gitTarget{worktreeDeletes, branchDeletes} {
		defer close(jobs)
		workers.Go(func() {
			for target := range jobs {
				outcome := gitRemoval(target.finding(candidate, ""), target.remove(ctx, repo))
				removedItems <- gitRemovalResult{target, outcome}
			}
		})
	}

	var worktreeProofs, branchProofs []gitProofJob
	var worktreeQueue, branchQueue []gitTarget
	prsByRef := map[string][]pullRequest{}
	waitingForPR := map[string][]gitTarget{}
	queueProof := func(target gitTarget) {
		ref := target.revision().ref
		prs, ready := prsByRef[ref]
		if batches != nil && ref != "" && !ready {
			waitingForPR[ref] = append(waitingForPR[ref], target)
			return
		}
		job := gitProofJob{target, prs}
		if target.worktree != nil {
			worktreeProofs = append(worktreeProofs, job)
		} else {
			branchProofs = append(branchProofs, job)
		}
	}

	holders := map[string]int{}
	for _, tree := range trees {
		holders[tree.ref]++
	}
	waitingForWorktree := map[string]gitTarget{}
	for _, branch := range branches {
		target := gitTarget{branch: branch}
		switch {
		case branch.ref == "refs/heads/"+repo.name():
			events <- target.finding(keep, "default branch")
		case holders[branch.ref] != 0 && inspections == nil:
			events <- target.finding(keep, "checked out in a retained worktree")
		case holders[branch.ref] != 0:
			waitingForWorktree[branch.ref] = target
		default:
			queueProof(target)
		}
	}
	resolveWorktree := func(tree *gitWorktree, retained bool) {
		ref := tree.ref
		branch, waiting := waitingForWorktree[ref]
		if !waiting {
			return
		}
		holders[ref]--
		if retained {
			events <- branch.finding(keep, "checked out in a retained worktree")
			delete(waitingForWorktree, ref)
		} else if holders[ref] == 0 {
			queueProof(branch)
			delete(waitingForWorktree, ref)
		}
	}
	handleFinding := func(scan gitInspection) {
		events <- scan.finding
		if prune && scan.finding.verdict == candidate {
			if scan.target.worktree != nil {
				worktreeQueue = append(worktreeQueue, scan.target)
			} else {
				branchQueue = append(branchQueue, scan.target)
			}
		} else if scan.target.worktree != nil {
			resolveWorktree(scan.target.worktree, scan.finding.verdict != candidate)
		}
	}

	done := ctx.Done()
	inFlight := 0
	var lookupErr error
	for inspections != nil || batches != nil ||
		len(worktreeProofs)+len(branchProofs)+len(worktreeQueue)+len(branchQueue)+inFlight > 0 {
		// Prioritize freeing checkout space when branch evidence also awaits.
		proofQueue := &worktreeProofs
		if len(worktreeProofs) == 0 {
			proofQueue = &branchProofs
		}
		var nextProof gitProofJob
		var nextWorktree, nextBranch gitTarget
		var proofReady chan<- gitProofJob
		var worktreeReady, branchReady chan<- gitTarget
		if len(*proofQueue) != 0 {
			nextProof, proofReady = (*proofQueue)[0], proofs
		}
		if len(worktreeQueue) != 0 {
			nextWorktree, worktreeReady = worktreeQueue[0], worktreeDeletes
		}
		if len(branchQueue) != 0 {
			nextBranch, branchReady = branchQueue[0], branchDeletes
		}
		select {
		case <-done:
			done = nil
			worktreeProofs, branchProofs, worktreeQueue, branchQueue = nil, nil, nil, nil
		case scan, ok := <-inspections:
			if !ok {
				inspections = nil
			} else if ctx.Err() == nil {
				if scan.finding.verdict == "" {
					queueProof(scan.target)
				} else {
					handleFinding(scan)
				}
			}
		case batch, ok := <-batches:
			if !ok {
				batches = nil
				events <- gitCheckingPRs{false}
				if ctx.Err() == nil {
					if lookupErr != nil {
						events <- gitProblem{lookupErr, false}
					}
					// A non-GitHub origin or unavailable lookup can leave refs
					// without results. Use the same local evidence as --no-prs.
					for _, targets := range waitingForPR {
						for _, target := range targets {
							queueProof(target)
						}
					}
					waitingForPR = nil
				}
			} else if ctx.Err() == nil {
				if batch.err != nil {
					lookupErr = errors.Join(lookupErr, batch.err)
				}
				for _, ref := range batch.refs {
					prsByRef[ref] = batch.prs[ref]
					for _, target := range waitingForPR[ref] {
						queueProof(target)
					}
					delete(waitingForPR, ref)
				}
			}
		case proofReady <- nextProof:
			*proofQueue = (*proofQueue)[1:]
			inFlight++
		case scan := <-proved:
			inFlight--
			if ctx.Err() == nil {
				handleFinding(scan)
			}
		case worktreeReady <- nextWorktree:
			worktreeQueue = worktreeQueue[1:]
			inFlight++
		case branchReady <- nextBranch:
			branchQueue = branchQueue[1:]
			inFlight++
		case result := <-removedItems:
			inFlight--
			events <- result.outcome
			if result.target.worktree != nil && ctx.Err() == nil {
				resolveWorktree(result.target.worktree, result.outcome.status != removed)
			}
		}
	}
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
