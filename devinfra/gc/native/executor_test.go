package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A blocked read-only discovery source must not hold cancellation. The
// admitted mutation still owns its result and the next queued mutation stops.
func TestExecutorCancellationJoinsMutationAndDropsQueuedJobs(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := executor{ctx: ctx}
	started, release := make(chan struct{}), make(chan struct{})
	var executions, outcomes atomic.Int64
	q := workQueue[int, int]{
		executor: &e,
		idle: []func(int) int{func(i int) int {
			if executions.Add(1) == 1 {
				close(started)
			}
			<-release
			return i
		}},
		finish: func(_, result int) { outcomes.Add(int64(result)) },
	}
	observe(&e, make(chan int), ctx.Done(), func(int) {}, nil)
	e.apply(func() { q.submit(1); q.submit(2) })
	<-started
	cancel()
	done := make(chan struct{})
	go func() {
		e.tasks.Wait()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("returned before the admitted mutation completed")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blocked read-only discovery held shutdown")
	}
	if executions.Load() != 1 || outcomes.Load() != 1 {
		t.Fatalf("executed %d jobs and reported %d", executions.Load(), outcomes.Load())
	}
}

func TestSharedBranchReleasesOnlyEligibleWorkspace(t *testing.T) {
	for _, mode := range []string{"preview", "prune"} {
		t.Run(mode, func(t *testing.T) {
			prune := mode == "prune"
			root := createGitRepository(t)
			clean := fixtureWorktree(t, root, "shared")
			dirty := filepath.Join(canonicalTemp(t), "second-checkout")
			fixtureGit(t, root, "worktree", "add", "--force", "--", dirty, "shared")
			writeFixture(t, filepath.Join(dirty, "unsaved"), []byte("keep"))
			bases := canonicalTemp(t)
			cleanBase, dirtyBase := createBase(t, bases, clean), createBase(t, bases, dirty)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			git := startGitCleanup(ctx, gitPlan{path: root, worktrees: true, branches: true, prune: prune})
			report := newReport(io.Discard, io.Discard, prune, false, false)
			err := runCleanup(ctx, func(context.Context) baseStartup {
				return prepareTestBases([]baseLocation{cleanBase, dirtyBase}, baseOperations{
					inspect: func(loc baseLocation) baseFinding {
						f := inspectBase(loc, hostState{})
						// Fixtures under /tmp would otherwise match the scratch policy.
						f.verdict, f.waitsForWorkspace = keep, true
						return f
					},
					remove: func(ctx context.Context, f baseFinding, detached func(string)) removalResult {
						return removeBase(ctx, f, absentHost, detached)
					},
				})
			}, 1, prune, report, git, nil, nil)
			if err != nil || ctx.Err() != nil {
				t.Fatalf("cleanup: %v (context %v)", err, ctx.Err())
			}
			if got := report.rows[bazelBases]; got.verdicts[candidate] != 1 || got.verdicts[keep] != 1 {
				t.Fatalf("expected only the clean checkout's base as candidate: %+v", got)
			}
			if got := report.rows[gitBranches]; got.verdicts[keep] != 2 {
				t.Fatalf("expected default and shared branches retained: %+v", got)
			}
			for _, path := range []string{clean, cleanBase.path, dirty, dirtyBase.path} {
				_, err := os.Stat(path)
				if prune && (path == clean || path == cleanBase.path) {
					if !errors.Is(err, os.ErrNotExist) {
						t.Errorf("expected removal of %s, stat: %v", path, err)
					}
				} else if err != nil {
					t.Errorf("expected %s retained: %v", path, err)
				}
			}
		})
	}
}
