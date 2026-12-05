package main

import (
	"context"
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

func runBases(
	ctx context.Context, locations []baseLocation, workers int, prune bool, operations baseOperations, report *baseReport,
) {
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
	update := time.NewTicker(250 * time.Millisecond)
	defer update.Stop()

	for findings != nil || results != nil {
		if findings == nil && len(waiting) == 0 && jobs != nil {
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
			report.inspected(ctx, finding)
			if prune && finding.verdict == candidate {
				waiting = append(waiting, finding)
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
}
