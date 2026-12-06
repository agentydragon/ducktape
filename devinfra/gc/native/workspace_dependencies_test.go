package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestWorkspaceDependencies(t *testing.T) {
	s := newWorkspaceDependencies()
	var dispatched []workspaceDisposition
	record := func(result workspaceDisposition) { dispatched = append(dispatched, result) }
	s.resolve(workspaceResolved{"a", worktreeReleased})
	s.afterAll([]string{"a", "b"}, record)
	s.afterAll([]string{"b"}, record)
	s.afterAll([]string{"a", "c", "d"}, record)
	s.resolve(workspaceResolved{"c", workspaceRetained})
	if !slices.Equal(dispatched, []workspaceDisposition{workspaceRetained}) {
		t.Fatalf("premature or missing dispatch: %v", dispatched)
	}
	s.resolve(workspaceResolved{"b", worktreeReleased})
	s.resolve(workspaceResolved{"d", worktreeReleased})
	s.afterAll([]string{"a", "b"}, record)
	s.resolve(workspaceResolved{"b", worktreeReleased})
	if !slices.Equal(dispatched, []workspaceDisposition{workspaceRetained, worktreeReleased, worktreeReleased, worktreeReleased}) {
		t.Fatalf("fan-in, late dependent, or duplicate release: %v", dispatched)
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
