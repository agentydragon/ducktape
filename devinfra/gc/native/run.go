package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

type baseOperations struct {
	inspect func(baseLocation) baseFinding
	remove  func(context.Context, baseFinding) removalResult
}

func scanBases(ctx context.Context, locations []baseLocation, workers int, inspect func(baseLocation) baseFinding) <-chan baseFinding {
	findings := make(chan baseFinding)
	var index atomic.Int64
	var scans errgroup.Group
	for range min(workers, len(locations)) {
		scans.Go(func() error {
			for ctx.Err() == nil {
				next := int(index.Add(1)) - 1
				if next >= len(locations) {
					break
				}
				finding := inspect(locations[next])
				select {
				case findings <- finding:
				case <-ctx.Done():
					return nil
				}
			}
			return nil
		})
	}
	go func() {
		_ = scans.Wait()
		close(findings)
	}()
	return findings
}

func removeBases(ctx context.Context, jobs <-chan baseFinding, workers int, remove func(context.Context, baseFinding) removalResult) <-chan removalResult {
	results := make(chan removalResult)
	var removals errgroup.Group
	for range workers {
		removals.Go(func() error {
			for job := range jobs {
				if ctx.Err() != nil {
					break
				}
				results <- remove(ctx, job)
			}
			return nil
		})
	}
	go func() {
		_ = removals.Wait()
		close(results)
	}()
	return results
}

func runCleanup(
	ctx context.Context, locations []baseLocation, workers int, prune bool, operations baseOperations,
	report *baseReport, gitEvents <-chan any,
) error {
	findings := scanBases(ctx, locations, workers, operations.inspect)
	var jobs chan baseFinding
	var results <-chan removalResult
	if prune && len(locations) > 0 {
		jobs = make(chan baseFinding)
		// Two simultaneous recursive deletions are enough to let progress
		// continue around a busy disk without flooding it with metadata I/O.
		results = removeBases(ctx, jobs, min(workers, 2), operations.remove)
	}
	done := ctx.Done()
	var waiting []baseFinding
	waitingForWorktree := map[string][]baseFinding{}
	freedWorktrees := map[string]bool{}
	var gitErr error
	releaseBases := func(path string) {
		freedWorktrees[path] = true
		for _, base := range waitingForWorktree[path] {
			base.verdict, base.reason = candidate, "eligible after worktree cleanup"
			report.verdicts[keep]--
			report.inspected(ctx, base)
			if prune && ctx.Err() == nil {
				waiting = append(waiting, base)
			}
		}
		delete(waitingForWorktree, path)
	}
	update := time.NewTicker(250 * time.Millisecond)
	defer update.Stop()

	for findings != nil || results != nil || gitEvents != nil {
		if findings == nil && gitEvents == nil && len(waiting) == 0 && jobs != nil {
			close(jobs)
			jobs = nil
		}
		var next baseFinding
		var ready chan<- baseFinding
		if len(waiting) != 0 {
			next = waiting[0]
			ready = jobs
		}
		select {
		case <-done:
			// Inspectors can be blocked in a filesystem read. They have no
			// mutations to finish, unlike a worker that is detaching a base.
			findings, done, waiting = nil, nil, nil
		case finding, ok := <-findings:
			if !ok {
				findings = nil
				continue
			}
			if finding.waitsForWorkspace {
				if freedWorktrees[finding.workspace] {
					finding.verdict, finding.reason = candidate, "eligible after worktree cleanup"
				} else if gitEvents != nil {
					waitingForWorktree[finding.workspace] = append(waitingForWorktree[finding.workspace], finding)
				}
			}
			report.inspected(ctx, finding)
			if prune && finding.verdict == candidate {
				waiting = append(waiting, finding)
			}
		case event, ok := <-gitEvents:
			if !ok {
				gitEvents = nil
				continue
			}
			switch item := event.(type) {
			case gitInventory:
				report.addGitInventory(item)
			case gitCheckingPRs:
				report.checkingPRs = item.active
			case gitFinding:
				report.gitInspected(item)
				if !prune && item.kind == gitWorktrees && item.verdict == candidate {
					releaseBases(item.item)
				}
			case gitOutcome:
				report.gitFinished(item)
				if item.kind == gitWorktrees && item.status == removed {
					releaseBases(item.item)
				}
			case gitProblem:
				report.log.Warn("Git cleanup", "error", item.err)
				if item.fatal {
					gitErr = errors.Join(gitErr, item.err)
				} else {
					report.warn(item.err.Error())
				}
			}
		case ready <- next:
			waiting = waiting[1:]
		case result, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			report.finished(result)
		case <-update.C:
			report.progress(ctx.Err() != nil)
		}
	}
	return gitErr
}
