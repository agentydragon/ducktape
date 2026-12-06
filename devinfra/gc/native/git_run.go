package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

type itemKind string

const (
	bazelBases       itemKind = "Bazel bases"
	gitWorktrees     itemKind = "Worktrees"
	gitBranches      itemKind = "Branches"
	gitForeignClones itemKind = "Foreign clones"
)

// gitEvent is emitted by the Git cleanup lane and consumed by the coordinator.
// Only the lane owns closing the event stream.
type gitEvent interface{ gitEvent() }

type gitPlan struct {
	path                string
	worktrees, branches bool
	prune               bool
	lookup              pullRequests
	cloneBases          <-chan baseFinding
	deleteForeignClones bool
	cloneRecoveryDir    string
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

func (gitInventory) gitEvent()             {}
func (gitFinding) gitEvent()               {}
func (gitOutcome) gitEvent()               {}
func (gitProblem) gitEvent()               {}
func (gitCheckingPRs) gitEvent()           {}
func (gitRemovedCloneWorkspace) gitEvent() {}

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
	operation, err := gitOperationInProgress(ctx, tree.path)
	if err != nil {
		return result(review, err.Error())
	}
	if operation != "" {
		return result(keep, operation)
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
	finished := repo.startRemoval()
	defer finished()
	if t.worktree != nil {
		return repo.removeWorktree(ctx, *t.worktree)
	}
	return repo.removeBranch(ctx, t.branch)
}

func findLandedGitItem(ctx context.Context, repo gitRepository, target gitTarget, prs []pullRequest) gitFinding {
	return classifyGitItem(ctx, repo, target, pullRequestStatus{prs: prs}, nil)
}

func (status pullRequestStatus) block() (verdict, string) {
	if number := openPR(status.prs); number != 0 {
		return keep, fmt.Sprintf("PR #%d is open", number)
	}
	if status.unknown {
		return review, "GitHub PR status is unknown"
	}
	return "", ""
}

func classifyGitItem(ctx context.Context, repo gitRepository, target gitTarget, prs pullRequestStatus, ancestry map[string]bool) gitFinding {
	if blocked, reason := prs.block(); blocked != "" {
		return target.finding(blocked, reason)
	}
	tip := target.revision().tip
	var reason string
	switch landed, known := ancestry[tip]; {
	case landed:
		reason = "commit is in the default branch"
	case known:
		reason = repo.landedAfterAncestry(ctx, tip, prs.prs)
	default:
		reason = repo.landed(ctx, tip, prs.prs)
	}
	if reason != "" {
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

func (r gitRepository) startRemoval() func() {
	if r.events == nil {
		return func() {}
	}
	r.events <- cleanupRemoval{started: true}
	return func() { r.events <- cleanupRemoval{} }
}

func startGitCleanup(ctx context.Context, plan gitPlan) <-chan gitEvent {
	events := make(chan gitEvent)
	go func() {
		defer close(events)
		runGitCleanup(ctx, plan, events)
	}()
	return events
}

func runGitCleanup(ctx context.Context, plan gitPlan, events chan<- gitEvent) {
	repo, err := openGitRepository(ctx, plan.path)
	if err != nil {
		events <- gitProblem{err, true}
		return
	}
	repo.events = events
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
	}

	var batches <-chan pullRequestBatch
	var refs []string
	if plan.lookup != nil && ctx.Err() == nil {
		refs = gitLookupRefs(repo, trees, branches, plan.worktrees, use)
	}
	if len(refs) != 0 {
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
	ancestryCtx, cancelAncestry := context.WithCancel(ctx)
	ancestryResults := make(chan map[string]bool, 1)
	go func() {
		defer close(ancestryResults)
		ancestryResults <- batchGitAncestry(ancestryCtx, repo, trees, branches, plan.worktrees)
	}()
	runGitPipeline(ctx, repo, plan.prune, trees, branches, ancestryResults, inspections, batches, events)
	cancelAncestry()
	// The optional walk can outlive the proofs that would use it.
	for range ancestryResults {
	}
}

// Worktree refs come first because proving a checkout can free disk space.
func gitLookupRefs(repo gitRepository, trees []gitWorktree, branches []gitBranch, scanWorktrees bool, use worktreeUse) []string {
	protected := map[string]bool{"refs/heads/" + repo.name(): true}
	for i, tree := range trees {
		if !scanWorktrees || i == 0 || tree.bare || use.blocks(tree) != "" {
			protected[tree.ref] = true
		}
	}
	var refs []string
	seen := map[string]bool{"": true}
	add := func(ref string) {
		if !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	if scanWorktrees {
		for _, tree := range trees[1:] {
			if !tree.bare && use.blocks(tree) == "" {
				add(tree.ref)
			}
		}
	}
	for _, branch := range branches {
		if !protected[branch.ref] {
			add(branch.ref)
		}
	}
	return refs
}

// One Git walk proves which candidate commit IDs the default branch reaches.
func batchGitAncestry(ctx context.Context, repo gitRepository, trees []gitWorktree, branches []gitBranch, scanWorktrees bool) map[string]bool {
	ancestry := make(map[string]bool)
	for _, branch := range branches {
		if branch.tip != "" {
			ancestry[branch.tip] = false
		}
	}
	if scanWorktrees {
		for _, tree := range trees[1:] {
			if tree.tip != "" {
				ancestry[tree.tip] = false
			}
		}
	}
	if len(ancestry) < 2 {
		return nil
	}
	out, err := repo.read(ctx, "rev-list", repo.mainTip)
	if err != nil {
		// A disappearing commit should not invalidate the other proofs.
		return nil
	}
	for oid := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if _, wanted := ancestry[oid]; wanted {
			ancestry[oid] = true
		}
	}
	return ancestry
}

type gitInspection struct {
	target  gitTarget
	finding gitFinding
}

func inspectGitWorktrees(ctx context.Context, trees []gitWorktree, use worktreeUse) <-chan gitInspection {
	results := make(chan gitInspection)
	var workers sync.WaitGroup
	var next atomic.Int64
	for range min(2, len(trees)) {
		workers.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(trees) {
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
		})
	}
	go func() {
		workers.Wait()
		close(results)
	}()
	return results
}

type gitProofJob struct {
	target gitTarget
	prs    pullRequestStatus
}

func runGitPipeline(
	ctx context.Context, repo gitRepository, prune bool, trees []gitWorktree, branches []gitBranch,
	ancestryResults <-chan map[string]bool, inspections <-chan gitInspection, batches <-chan pullRequestBatch, events chan<- gitEvent,
) {
	exec := executor{ctx: ctx}
	worktreeProofs, branchProofs := workQueue[gitProofJob, gitFinding]{executor: &exec}, workQueue[gitProofJob, gitFinding]{executor: &exec}
	worktreeDeletes, branchDeletes := workQueue[gitTarget, gitOutcome]{executor: &exec}, workQueue[gitTarget, gitOutcome]{executor: &exec}
	prsByRef := map[string]pullRequestStatus{}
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
			worktreeProofs.submit(job)
		} else {
			branchProofs.submit(job)
		}
	}

	holders := map[string]int{}
	for _, tree := range trees {
		holders[tree.ref]++
	}
	waitingForWorktree := map[string]gitTarget{}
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
				worktreeDeletes.submit(scan.target)
			} else {
				branchDeletes.submit(scan.target)
			}
		} else if scan.target.worktree != nil {
			resolveWorktree(scan.target.worktree, scan.finding.verdict != candidate)
		}
	}

	// The batch is an optional acceleration. A worker samples the buffered
	// result when its slot opens without waiting for the walk or another proof.
	var ancestryMu sync.Mutex
	var ancestry map[string]bool
	latestAncestry := func() map[string]bool {
		ancestryMu.Lock()
		defer ancestryMu.Unlock()
		select {
		case ancestry = <-ancestryResults:
			ancestryResults = nil
		default:
		}
		return ancestry
	}
	for _, pool := range []*workQueue[gitProofJob, gitFinding]{&worktreeProofs, &branchProofs, &branchProofs} {
		workerRepo := repo
		workerRepo.mergeBatch = new(mergeProofBatch)
		defer workerRepo.mergeBatch.close()
		pool.idle = append(pool.idle, func(job gitProofJob) gitFinding {
			return classifyGitItem(ctx, workerRepo, job.target, job.prs, latestAncestry())
		})
		pool.finish = func(job gitProofJob, finding gitFinding) {
			if ctx.Err() == nil {
				handleFinding(gitInspection{job.target, finding})
			}
		}
	}
	for _, pool := range []*workQueue[gitTarget, gitOutcome]{&worktreeDeletes, &branchDeletes} {
		pool.idle = append(pool.idle, func(target gitTarget) gitOutcome {
			return gitRemoval(target.finding(candidate, ""), target.remove(ctx, repo))
		})
		pool.finish = func(target gitTarget, outcome gitOutcome) {
			events <- outcome
			if target.worktree != nil && ctx.Err() == nil {
				resolveWorktree(target.worktree, outcome.status != removed)
			}
		}
	}
	exec.apply(func() {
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
	})
	observe(&exec, inspections, ctx.Done(), func(scan gitInspection) {
		if scan.finding.verdict == "" {
			queueProof(scan.target)
		} else {
			handleFinding(scan)
		}
	}, nil)

	var lookupErr error
	observe(&exec, batches, nil, func(batch pullRequestBatch) {
		if batch.err != nil {
			lookupErr = errors.Join(lookupErr, batch.err)
		}
		for _, ref := range batch.refs {
			prs, ok := batch.results[ref]
			if !ok && batch.err != nil {
				prs.unknown = true
			}
			prsByRef[ref] = prs
			for _, target := range waitingForPR[ref] {
				queueProof(target)
			}
			delete(waitingForPR, ref)
		}
	}, func() {
		batches = nil
		events <- gitCheckingPRs{false}
		if ctx.Err() != nil {
			return
		}
		if lookupErr != nil {
			events <- gitProblem{lookupErr, false}
		}
		// Non-GitHub origins skip lookup. An omitted ref after an error needs review.
		for ref, targets := range waitingForPR {
			if _, checked := prsByRef[ref]; !checked && lookupErr != nil {
				prsByRef[ref] = pullRequestStatus{unknown: true}
			}
			for _, target := range targets {
				queueProof(target)
			}
		}
		waitingForPR = nil
	})
	exec.tasks.Wait()
}

// A nil channel disables the select case until its queue has work.
func nextQueuedItem[T any](queue []T, jobs chan<- T) (T, chan<- T) {
	if len(queue) != 0 {
		return queue[0], jobs
	}
	var empty T
	return empty, nil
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
		var recovery cloneErasePending
		switch {
		case errors.As(err, &recovery):
			outcome.status = pending
		case errors.As(err, &skip), errors.Is(err, context.Canceled):
			outcome.status = skipped
		case errors.As(err, &warning):
			outcome.status = removed
		}
	}
	return outcome
}
