package main

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

type cleanupRemoval struct{ started bool }

const maxConcurrentBaseRemovals = 2

func (cleanupRemoval) gitEvent()   {}
func (cleanupRemoval) cacheEvent() {}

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

type baseStartup struct {
	locations  []baseLocation
	operations baseOperations
	err        error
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
	ctx context.Context, prepare func(context.Context) baseStartup, workers int, prune bool,
	report *baseReport, gitEvents <-chan gitEvent, cache *repoCachePlan, cloneBases chan baseFinding,
) error {
	var startup <-chan baseStartup
	if prepare != nil {
		started := make(chan baseStartup, 1)
		startup = started
		go func() { started <- prepare(ctx) }()
	}
	var findings <-chan baseFinding
	var jobs chan baseFinding
	var results <-chan removalResult
	var cacheEvents <-chan cacheEvent
	var detachedBases, cacheNotifications chan string
	if cache != nil {
		events := make(chan cacheEvent)
		cacheEvents = events
		notifications := make(chan string)
		cacheNotifications = notifications
		go func() {
			defer close(events)
			runRepoCache(ctx, *cache, prune, notifications, events)
		}()
	}
	done := ctx.Done()
	// Forward dependencies without making the producer wait for another lane.
	var waiting, cloneOffers []baseFinding
	var cacheOffers []string
	waitingForWorkspace := map[string][]baseFinding{}
	removedWorkspaces := map[string]string{}
	var cleanupErr error
	releaseBases := func(path, reason string) {
		removedWorkspaces[path] = reason
		for _, base := range waitingForWorkspace[path] {
			base.verdict, base.reason = candidate, reason
			report.rows[bazelBases].verdicts[keep]--
			report.inspected(ctx, base)
			if prune && ctx.Err() == nil {
				waiting = append(waiting, base)
			}
		}
		delete(waitingForWorkspace, path)
	}
	update := time.NewTicker(250 * time.Millisecond)
	defer update.Stop()

	for startup != nil || findings != nil || results != nil || gitEvents != nil || cacheEvents != nil {
		if cloneBases != nil && (gitEvents == nil || startup == nil && findings == nil && len(cloneOffers) == 0) {
			close(cloneBases)
			cloneBases = nil
		}
		if startup == nil && findings == nil && gitEvents == nil && len(waiting) == 0 && jobs != nil {
			close(jobs)
			jobs = nil
		}
		if cacheNotifications != nil && (cacheEvents == nil || startup == nil && results == nil && len(cacheOffers) == 0) {
			close(cacheNotifications)
			cacheNotifications = nil
		}
		next, ready := nextQueuedItem(waiting, jobs)
		cloneNext, cloneReady := nextQueuedItem(cloneOffers, cloneBases)
		cacheNext, cacheReady := nextQueuedItem(cacheOffers, cacheNotifications)
		select {
		case <-done:
			// Inspectors can be blocked in a filesystem read. They have no
			// mutations to finish, unlike a worker that is detaching a base.
			startup, findings, done, waiting, cloneOffers, cacheOffers = nil, nil, nil, nil, nil, nil
		case prepared := <-startup:
			startup = nil
			if prepared.err != nil {
				cleanupErr = errors.Join(cleanupErr, prepared.err)
				continue
			}
			locations := prepared.locations
			row := report.rows[bazelBases]
			row.total = len(locations)
			report.rows[bazelBases] = row
			findings = scanBases(ctx, locations, workers, prepared.operations.inspect)
			if prune && len(locations) != 0 {
				jobs = make(chan baseFinding)
				if cacheNotifications != nil {
					detachedBases = make(chan string)
				}
				// Limit simultaneous recursive erasure to bound disk I/O.
				results = removeBases(
					ctx, jobs, min(workers, maxConcurrentBaseRemovals), prepared.operations.remove, detachedBases,
				)
			}
		case finding, ok := <-findings:
			if !ok {
				findings = nil
				continue
			}
			if cloneBases != nil && finding.workspace != "" {
				cloneOffers = append(cloneOffers, finding)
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
			case cleanupRemoval:
				report.removalActivity(item)
			case gitInventory:
				report.addInventory(item.kind, item.total)
			case gitCheckingPRs:
				if item.active {
					report.checkingPRs++
				} else {
					report.checkingPRs--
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
			case gitRepositoryUnavailable:
				if ctx.Err() != nil {
					continue
				}
				report.log.Warn("Git scan skipped", "error", item.err)
				if prepare == nil && cache == nil {
					cleanupErr = errors.Join(cleanupErr, item.err)
				} else {
					report.skippedScans = append(report.skippedScans, item.err)
				}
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
			case repoCacheActivity:
				report.cacheActivity = string(item)
			case cleanupRemoval:
				report.removalActivity(item)
			case repoCacheInventory:
				report.addInventory(repoCacheEntries, item.total)
			case repoCacheFinding:
				report.cacheInspected(ctx, item)
			case repoCacheOutcome:
				report.cacheFinished(item)
			case repoCacheProblem:
				if ctx.Err() == nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("repo cache: %w", item.err))
				}
			}
		case ready <- next:
			waiting = waiting[1:]
			report.activeRemovals++
		case cloneReady <- cloneNext:
			cloneOffers = cloneOffers[1:]
		case cacheReady <- cacheNext:
			cacheOffers = cacheOffers[1:]
		case base := <-detachedBases:
			if cacheNotifications != nil && ctx.Err() == nil {
				cacheOffers = append(cacheOffers, base)
			}
		case result, ok := <-results:
			if !ok {
				results = nil
				detachedBases = nil
				continue
			}
			report.activeRemovals--
			report.finished(result)
		case <-update.C:
			report.progress(ctx.Err() != nil)
		}
	}
	if report.sizes {
		report.measureSizes(ctx)
	}
	return cleanupErr
}
