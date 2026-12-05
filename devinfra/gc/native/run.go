package main

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

// cleanupPhase sets the live activity for a kind. Empty activity clears it.
type cleanupPhase struct {
	kind     itemKind
	activity string
}

type cleanupRemoval struct{ started bool }

func (r *baseReport) removalActivity(event cleanupRemoval) {
	if event.started {
		r.activeRemovals++
	} else {
		r.activeRemovals--
	}
}

type baseOperations struct {
	inspect func(baseLocation) baseFinding
	remove  func(context.Context, baseFinding, func(string)) removalResult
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

func removeBases(ctx context.Context, jobs <-chan baseFinding, workers int,
	remove func(context.Context, baseFinding, func(string)) removalResult, detachedBases chan<- string,
) <-chan removalResult {
	results := make(chan removalResult)
	var onDetach func(string)
	if detachedBases != nil {
		onDetach = func(path string) { detachedBases <- path }
	}
	var removals errgroup.Group
	for range workers {
		removals.Go(func() error {
			for job := range jobs {
				if err := ctx.Err(); err != nil {
					results <- removalResult{path: job.location.path, status: skipped, reason: err.Error()}
					break
				}
				results <- remove(ctx, job, onDetach)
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
	report *baseReport, gitEvents <-chan any, cache *repoCachePlan, cloneBases chan baseFinding,
) error {
	findings := scanBases(ctx, locations, workers, operations.inspect)
	var jobs chan baseFinding
	var results <-chan removalResult
	var cacheEvents <-chan any
	var detachedBases chan string
	if cache != nil {
		events := make(chan any)
		cacheEvents = events
		// Each output base can be removed at most once. This buffer lets
		// base removal continue while the cache scans or detaches entries.
		notifications := make(chan string, len(locations))
		detachedBases = notifications
		go func() {
			defer close(events)
			runRepoCache(ctx, *cache, prune, notifications, events)
		}()
	}
	if prune && len(locations) > 0 {
		jobs = make(chan baseFinding)
		// Two simultaneous recursive deletions are enough to let progress
		// continue around a busy disk without flooding it with metadata I/O.
		results = removeBases(ctx, jobs, min(workers, 2), operations.remove, detachedBases)
	}
	done := ctx.Done()
	var waiting []baseFinding
	waitingForWorkspace := map[string][]baseFinding{}
	removedWorkspaces := map[string]string{}
	var cleanupErr error
	releaseBases := func(path, reason string) {
		removedWorkspaces[path] = reason
		for _, base := range waitingForWorkspace[path] {
			base.verdict, base.reason = candidate, reason
			report.verdicts[keep]--
			report.inspected(ctx, base)
			if prune && ctx.Err() == nil {
				waiting = append(waiting, base)
			}
		}
		delete(waitingForWorkspace, path)
	}
	update := time.NewTicker(250 * time.Millisecond)
	defer update.Stop()

	for findings != nil || results != nil || gitEvents != nil || cacheEvents != nil {
		if findings == nil && cloneBases != nil {
			close(cloneBases)
			cloneBases = nil
		}
		if findings == nil && gitEvents == nil && len(waiting) == 0 && jobs != nil {
			close(jobs)
			jobs = nil
		}
		if results == nil && detachedBases != nil {
			close(detachedBases)
			detachedBases = nil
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
			if cloneBases != nil && finding.workspace != "" {
				cloneBases <- finding
			}
			if finding.waitsForWorkspace {
				if reason := removedWorkspaces[finding.workspace]; reason != "" {
					finding.verdict, finding.reason = candidate, reason
				} else if gitEvents != nil {
					waitingForWorkspace[finding.workspace] = append(waitingForWorkspace[finding.workspace], finding)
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
			case cleanupPhase:
				report.activities[item.kind] = item.activity
			case cleanupRemoval:
				report.removalActivity(item)
			case gitInventory:
				report.addGitInventory(item)
			case gitCheckingPRs:
				if item.active {
					report.checkingPRs++
				} else {
					report.checkingPRs--
				}
			case gitComparingPatches:
				if item.active {
					report.patchComparisons++
				} else {
					report.patchComparisons--
				}
			case gitFinding:
				report.gitInspected(item)
				if !prune && item.kind == gitWorktrees && item.verdict == candidate {
					releaseBases(item.item, "eligible after worktree cleanup")
				}
			case gitOutcome:
				report.gitFinished(item)
				if item.kind == gitWorktrees && item.status == removed {
					releaseBases(item.item, "eligible after worktree cleanup")
				}
			case gitRemovedCloneWorkspace:
				releaseBases(string(item), "eligible after independent clone cleanup")
			case gitProblem:
				report.log.Warn("Git cleanup", "error", item.err)
				if item.fatal {
					cleanupErr = errors.Join(cleanupErr, item.err)
				} else {
					report.warn(item.err.Error())
				}
			}
		case event, ok := <-cacheEvents:
			if !ok {
				cacheEvents = nil
				continue
			}
			switch item := event.(type) {
			case cleanupPhase:
				report.activities[item.kind] = item.activity
			case cleanupRemoval:
				report.removalActivity(item)
			case repoCacheInventory:
				report.addInventory(repoCacheEntries, item.total, item.filesystems)
			case repoCacheFinding:
				report.cacheInspected(ctx, item)
			case repoCacheOutcome:
				report.cacheFinished(item.removalResult)
			case repoCacheProblem:
				if ctx.Err() == nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("repo cache: %w", item.err))
				}
			}
		case ready <- next:
			waiting = waiting[1:]
			report.activeRemovals++
		case result, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			report.activeRemovals--
			report.finished(result)
		case <-update.C:
			report.progress(ctx.Err() != nil)
		}
	}
	return cleanupErr
}
