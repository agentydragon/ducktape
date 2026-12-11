package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/sys/unix"
)

func TestGitRefsRejectMalformedOutput(t *testing.T) {
	path := createGitRepository(t)
	installGitWrapper(t, t.TempDir(), `
if [ "$3" = "for-each-ref" ]; then
  printf '%b' "$GC_FAKE_REFS"
  exit 0
fi
`)
	for name, output := range map[string]string{
		"empty record":         `\n`,
		"missing tip":          `refs/heads/topic\0000\0000\n`,
		"missing target field": `refs/heads/topic\0000123\n`,
		"extra field":          `refs/heads/topic\0000123\0000\0000extra\n`,
		"missing newline":      `refs/heads/topic\0000123\0000`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GC_FAKE_REFS", output)
			repo := gitRepository{gitSnapshot: gitSnapshot{path: path}}
			if refs, err := repo.refs(t.Context()); err == nil {
				t.Fatalf("malformed output accepted as refs: %+v", refs)
			}
		})
	}
}

func TestGitDoesNotDeleteBranchThatMovedAfterInspection(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "branch", "changes")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	branch := gitBranch{ref: "refs/heads/changes", tip: repo.mainTip}
	finding := findLandedGitItem(t.Context(), repo, gitTarget{branch: branch}, nil)
	if finding.verdict != candidate {
		t.Fatalf("unexpected finding: %+v", finding)
	}
	newTip := fixtureGit(t, path, "commit-tree", "-m", "new work", "-p", branch.tip, branch.tip+"^{tree}")
	fixtureGit(t, path, "update-ref", branch.ref, newTip)
	removed := gitRemoval(finding, repo.removeBranch(t.Context(), branch))
	if removed.status != skipped {
		t.Fatalf("expected skip after branch advanced, got %+v", removed)
	}
	if actual := fixtureGit(t, path, "rev-parse", branch.ref); actual != newTip {
		t.Fatalf("new tip lost: got %s want %s", actual, newTip)
	}
}

func TestGitDoesNotDeleteBranchThatBecameSymbolicAfterInspection(t *testing.T) {
	root := createGitRepository(t)
	fixtureGit(t, root, "branch", "changes")
	repo, err := openGitRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	branch := gitBranch{ref: "refs/heads/changes", tip: repo.mainTip}
	const target = "refs/heads/devel"
	fixtureGit(t, root, "symbolic-ref", branch.ref, target)

	var skipped gitSkip
	if err := repo.removeBranch(t.Context(), branch); !errors.As(err, &skipped) {
		t.Fatalf("expected skip when the same tip becomes symbolic, got %v", err)
	}
	if got := fixtureGit(t, root, "symbolic-ref", "--no-recurse", branch.ref); got != target {
		t.Errorf("branch target after cleanup = %q, want %q", got, target)
	}
}

func TestBranchCleanupPreservesSymbolicCheckout(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		linked        bool
	}{
		{name: "main checkout", command: "all"},
		{name: "linked checkout", command: "branches", linked: true},
		{name: "locked linked checkout", command: "all", linked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := createGitRepository(t)
			checkout, target := root, "refs/heads/devel"
			if tc.linked {
				checkout = fixtureWorktree(t, root, "linked-target")
				target = "refs/heads/linked-target"
				if tc.command == "all" {
					fixtureGit(t, root, "worktree", "lock", checkout)
				}
			}
			const alias = "refs/heads/checkout-alias"
			fixtureGit(t, root, "symbolic-ref", alias, target)
			fixtureGit(t, checkout, "symbolic-ref", "HEAD", alias)
			want := fixtureGit(t, checkout, "rev-parse", "--verify", "HEAD")
			fixtureGit(t, root, "branch", "ordinary-landed")
			fixtureGit(t, root, "branch", "alias-target")
			fixtureGit(t, root, "symbolic-ref", "refs/heads/unused-alias", "refs/heads/alias-target")

			outputRoot := canonicalTemp(t)
			runWorkspaceGC(t, t.Context(), outputRoot, tc.command, "--repo", root, "--no-prs", "--prune",
				"--bazel-output-user-root", outputRoot)

			if got := fixtureGit(t, checkout, "rev-parse", "--verify", "HEAD"); got != want {
				t.Errorf("checkout HEAD after cleanup = %q, want %q", got, want)
			}
			if got := fixtureGit(t, root, "symbolic-ref", "--no-recurse", alias); got != target {
				t.Errorf("checkout alias after cleanup = %q, want %q", got, target)
			}
			if got := fixtureGit(t, root, "rev-parse", "--verify", "refs/heads/unused-alias"); got != want {
				t.Errorf("unchecked-out alias stopped resolving: %q, want %q", got, want)
			}
			if got := fixtureGit(t, root, "for-each-ref", "refs/heads/ordinary-landed"); got != "" {
				t.Errorf("ordinary landed branch was retained: %s", got)
			}
		})
	}
}

func TestGitProofOfLandedWork(t *testing.T) {
	path := createGitRepository(t)
	wt := fixtureWorktree(t, path, "squashed")
	writeFixture(t, filepath.Join(wt, "feature"), []byte("feature"))
	fixtureGit(t, wt, "add", "feature")
	fixtureGit(t, wt, "commit", "-m", "feature one")
	writeFixture(t, filepath.Join(wt, "feature"), []byte("feature improved"))
	fixtureGit(t, wt, "commit", "-am", "feature two")
	tip := fixtureGit(t, wt, "rev-parse", "HEAD")

	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	branch := gitBranch{ref: "refs/heads/squashed", tip: tip}
	closed := []pullRequest{{Number: 1, State: "CLOSED", Head: tip, Base: "devel"}}
	if finding := findLandedGitItem(t.Context(), repo, gitTarget{branch: branch}, closed); finding.verdict != review {
		t.Fatalf("closed PR with unique work should require review: %+v", finding)
	}

	fixtureGit(t, path, "merge", "--squash", branch.ref)
	fixtureGit(t, path, "commit", "-m", "features from squash")
	setFixtureDefault(t, path)
	repo, err = openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if reason := repo.landed(t.Context(), tip, nil); !strings.Contains(reason, "tree unchanged") {
		t.Fatalf("squash merge was not recognized using local proof: %q", reason)
	}
}

func TestGitLandedPatchesPreserveWhitespace(t *testing.T) {
	for _, tt := range []struct {
		name string
		want verdict
	}{
		{name: "whitespace changes the patch", want: review},
		{name: "a cherry-pick moved down the file", want: candidate},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := createGitRepository(t)
			const contextLines = "# first\n# second\n# third\n# fourth\n"
			writeFixture(t, filepath.Join(path, "code.py"), []byte(contextLines+"value = 'old'\n"))
			fixtureGit(t, path, "add", "code.py")
			fixtureGit(t, path, "commit", "-m", "base")
			wt := fixtureWorktree(t, path, "feature")
			writeFixture(t, filepath.Join(wt, "code.py"), []byte(contextLines+"value = 'a b'\n"))
			fixtureGit(t, wt, "commit", "-am", "change value")
			valueTip := fixtureGit(t, wt, "rev-parse", "HEAD")
			writeFixture(t, filepath.Join(wt, "feature.txt"), []byte("another change\n"))
			fixtureGit(t, wt, "add", "feature.txt")
			fixtureGit(t, wt, "commit", "-m", "add a file")
			tip := fixtureGit(t, wt, "rev-parse", "HEAD")

			if tt.want == candidate {
				writeFixture(t, filepath.Join(path, "code.py"), []byte("# upstream header\n"+contextLines+"value = 'old'\n"))
				fixtureGit(t, path, "commit", "-am", "shift lines")
				fixtureGit(t, path, "cherry-pick", valueTip, tip)
			} else {
				writeFixture(t, filepath.Join(path, "code.py"), []byte(contextLines+"value = 'ab'\n"))
				fixtureGit(t, path, "commit", "-am", "change value differently")
				fixtureGit(t, path, "cherry-pick", tip)
			}
			writeFixture(t, filepath.Join(path, "code.py"), []byte(contextLines+"value = 'later'\n"))
			fixtureGit(t, path, "commit", "-am", "edit value again")
			setFixtureDefault(t, path)
			repo, err := openGitRepository(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if repo.sameTreeAfterMerge(t.Context(), tip) {
				t.Fatal("the fixture must exercise the patch-equivalence fallback")
			}
			branch := gitBranch{ref: "refs/heads/feature", tip: tip}
			if found := findLandedGitItem(t.Context(), repo, gitTarget{branch: branch}, nil); found.verdict != tt.want {
				t.Fatalf("got %+v, want %s", found, tt.want)
			}
		})
	}
}

func TestMergeProofBatchContinuesAfterConflict(t *testing.T) {
	path := createGitRepository(t)
	tree := fixtureWorktree(t, path, "conflict")
	const name = "file\nname"
	writeFixture(t, filepath.Join(tree, name), []byte("some work"))
	fixtureGit(t, tree, "add", "--", name)
	fixtureGit(t, tree, "commit", "-m", "side")
	conflict := fixtureGit(t, tree, "rev-parse", "HEAD")
	writeFixture(t, filepath.Join(path, name), []byte("different work"))
	fixtureGit(t, path, "add", "--", name)
	fixtureGit(t, path, "commit", "-m", "main")
	setFixtureDefault(t, path)
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	repo.mergeBatch = new(mergeProofBatch)
	defer repo.mergeBatch.close()
	if repo.sameTreeAfterMerge(t.Context(), conflict) {
		t.Fatal("conflicting merge was classified as a no-op")
	}
	batch := repo.mergeBatch.cmd
	if !repo.sameTreeAfterMerge(t.Context(), repo.mainTip) || batch == nil || repo.mergeBatch.cmd != batch {
		t.Fatal("a conflict prevented the same batch from proving a later no-op")
	}
}

func TestGitLandedPatchesCompareBinaryPaths(t *testing.T) {
	path := createGitRepository(t)
	for _, file := range []string{"a.bin", "b.bin", "c.bin"} {
		writeFixture(t, filepath.Join(path, file), []byte("\x00before"))
	}
	fixtureGit(t, path, "add", ".")
	fixtureGit(t, path, "commit", "-m", "binary files")
	wt := fixtureWorktree(t, path, "feature")
	for _, file := range []string{"a.bin", "b.bin"} {
		writeFixture(t, filepath.Join(wt, file), []byte("\x00after"))
	}
	fixtureGit(t, wt, "commit", "-am", "change a and b")
	tip := fixtureGit(t, wt, "rev-parse", "HEAD")
	for _, file := range []string{"a.bin", "c.bin"} {
		writeFixture(t, filepath.Join(path, file), []byte("\x00after"))
	}
	fixtureGit(t, path, "commit", "-am", "change a and c")
	setFixtureDefault(t, path)
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if reason := repo.landed(t.Context(), tip, nil); reason != "" {
		t.Fatalf("changes to different binary paths must not match: %s", reason)
	}
}

func TestBatchedGitPatchPathsPreserveOpaquePathnames(t *testing.T) {
	path := createGitRepository(t)
	rootCommit := fixtureGit(t, path, "rev-parse", "HEAD")
	for _, name := range []string{"\nleading line break", rootCommit} {
		writeFixture(t, filepath.Join(path, name), []byte(name))
		fixtureGit(t, path, "add", "--", name)
		fixtureGit(t, path, "commit", "-m", "first file")
	}
	first := fixtureGit(t, path, "rev-parse", "HEAD^")
	second := fixtureGit(t, path, "rev-parse", "HEAD")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := repo.patchPaths(t.Context(), []string{first, second, first})
	if err != nil {
		t.Fatal(err)
	}
	if paths[first] != "\nleading line break" || paths[second] != rootCommit {
		t.Fatalf("unexpected changed paths: %q", paths)
	}
}

func TestGitLandedPatchesExcludeSharedHistoryEvenWhenCached(t *testing.T) {
	path := createGitRepository(t)
	writeFixture(t, filepath.Join(path, "feature"), []byte("feature\n"))
	fixtureGit(t, path, "add", "feature")
	fixtureGit(t, path, "commit", "-m", "add feature")
	shared := fixtureGit(t, path, "rev-parse", "HEAD")
	wt := fixtureWorktree(t, path, "reintroduce-feature")
	fixtureGit(t, path, "revert", "--no-edit", shared)
	setFixtureDefault(t, path)

	fixtureGit(t, wt, "revert", "--no-commit", shared)
	fixtureGit(t, wt, "commit", "-m", "remove feature on branch")
	writeFixture(t, filepath.Join(wt, "feature"), []byte("feature\n"))
	fixtureGit(t, wt, "add", "feature")
	fixtureGit(t, wt, "commit", "-m", "reintroduce feature on branch")
	tip := fixtureGit(t, wt, "rev-parse", "HEAD")

	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := repo.patchIDs(t.Context(), []string{shared, tip})
	if err != nil || ids[shared] == "" || ids[shared] != ids[tip] {
		t.Fatalf("expected matching cached patches, got %v, %v", ids, err)
	}
	if repo.patchesLanded(t.Context(), tip) {
		t.Fatal("accepted a matching patch outside the upstream-only range")
	}
}

func TestWorktreeRemovalRejectsNewChanges(t *testing.T) {
	path := createGitRepository(t)
	wt := fixtureWorktree(t, path, "changes")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := repo.worktrees(t.Context())
	if err != nil || len(trees) != 2 {
		t.Fatalf("list worktrees: %v, %v", trees, err)
	}
	tree := trees[1]
	if finding := inspectWorktree(t.Context(), tree, false, worktreeUse{}); finding.verdict != "" {
		t.Fatalf("expected clean worktree to reach landed-work check: %+v", finding)
	}
	if finding := findLandedGitItem(t.Context(), repo, gitTarget{worktree: &tree}, nil); finding.verdict != candidate {
		t.Fatalf("expected landed worktree to be eligible: %+v", finding)
	}
	writeFixture(t, filepath.Join(wt, "unsaved"), []byte("keep this"))
	if err := repo.removeWorktree(t.Context(), tree); err == nil {
		t.Fatal("new untracked file did not prevent removal")
	}
	if _, err := os.Stat(filepath.Join(wt, "unsaved")); err != nil {
		t.Fatalf("untracked file was not preserved: %v", err)
	}
}

func TestPausedRebaseAtLandedTipPreventsWorktreeRemoval(t *testing.T) {
	root := createGitRepository(t)
	repo, err := openGitRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(canonicalTemp(t), "worktree")
	fixtureGit(t, root, "worktree", "add", "--detach", worktree, repo.mainTip)
	unrelated := fixtureWorktree(t, root, "unrelated")
	gitDir := fixtureGit(t, worktree, "rev-parse", "--absolute-git-dir")
	for _, marker := range gitOperationMarkers {
		path := fixtureGit(t, worktree, "rev-parse", "--path-format=absolute", "--git-path", marker.path)
		if want := filepath.Join(gitDir, marker.path); path != want {
			t.Fatalf("Git operation marker %q is not in the worktree's private admin directory: got %q, want %q", marker.path, path, want)
		}
	}
	fixtureGit(t, worktree, "commit", "--allow-empty", "-m", "unlanded work")
	state := pauseBeforeFirstRebaseReplay(t, worktree, repo.mainTip)
	operation, err := gitOperationInProgress(t.Context(), unrelated)
	if err != nil || operation != "" {
		t.Fatalf("paused rebase leaked into an unrelated worktree: %q, %v", operation, err)
	}
	trees, err := repo.worktrees(t.Context())
	if err != nil {
		t.Fatalf("list paused worktrees: %v", err)
	}
	var paused gitWorktree
	for _, tree := range trees {
		if tree.path == worktree {
			paused = tree
		}
	}
	if paused.path == "" {
		t.Fatalf("paused worktree is absent from registrations: %v", trees)
	}
	if finding := inspectWorktree(t.Context(), paused, false, worktreeUse{}); finding.verdict != keep || !strings.Contains(finding.reason, "rebase in progress") {
		t.Fatalf("paused rebase was not protected during inspection: %+v", finding)
	}
	var skip gitSkip
	if err := repo.removeWorktree(t.Context(), paused); !errors.As(err, &skip) || !strings.Contains(skip.Error(), "rebase in progress") {
		t.Fatalf("paused rebase was not protected immediately before removal: %v", err)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("paused rebase state was removed: %v", err)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("worktree was removed: %v", err)
	}
}

func TestWorktreeIndexFlagsPreventPrune(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			root := createGitRepository(t)
			name := "tracked\nfile"
			writeFixture(t, filepath.Join(root, name), []byte("saved"))
			fixtureGit(t, root, "add", "--", name)
			fixtureGit(t, root, "commit", "-m", "track file")
			setFixtureDefault(t, root)
			wt := fixtureWorktree(t, root, "landed")
			repo, err := openGitRepository(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			trees, err := repo.worktrees(t.Context())
			if err != nil || len(trees) != 2 {
				t.Fatalf("list worktrees: %v, %v", trees, err)
			}
			tree := trees[1]
			target := gitTarget{worktree: &tree}
			finding := findLandedGitItem(t.Context(), repo, target, nil)
			if finding.verdict != candidate {
				t.Fatalf("expected clean worktree to be eligible: %+v", finding)
			}

			fixtureGit(t, wt, "update-index", "--"+flag, "--", name)
			path := filepath.Join(wt, name)
			writeFixture(t, path, []byte("uncommitted edit"))
			if status := fixtureGit(t, wt, "status", "--porcelain=v1"); status != "" {
				t.Fatalf("fixture edit is visible to Git status: %q", status)
			}
			preview := findLandedGitItem(t.Context(), repo, target, nil)
			if preview.verdict != keep || preview.reason != worktreeIndexFlagsReason {
				t.Fatalf("preview did not protect the flagged worktree: %+v", preview)
			}
			outcome := gitRemoval(finding, repo.removeWorktree(t.Context(), tree))
			if outcome.status != skipped || outcome.reason != worktreeIndexFlagsReason {
				t.Fatalf("removal did not recheck the index flags: %+v", outcome)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "uncommitted edit" {
				t.Fatalf("hidden edit was not preserved: %q, %v", data, err)
			}
		})
	}
}

func TestWorktreeCleanupAfterMergePreservesItsBranch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		squash, pr bool
	}{
		{name: "merge commit", pr: true},
		{name: "squash with merged PR", squash: true, pr: true},
		{name: "squash with local proof", squash: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := createGitRepository(t)
			worktree := fixtureWorktree(t, root, "topic")
			const ref = "refs/heads/topic"
			writeFixture(t, filepath.Join(worktree, "feature"), []byte("topic work"))
			fixtureGit(t, worktree, "add", "feature")
			fixtureGit(t, worktree, "commit", "-m", "add feature")
			writeFixture(t, filepath.Join(worktree, "feature"), []byte("finish topic work"))
			fixtureGit(t, worktree, "commit", "-am", "finish feature")
			tip := fixtureGit(t, worktree, "rev-parse", "HEAD")
			if tc.squash {
				fixtureGit(t, root, "merge", "--squash", ref)
				fixtureGit(t, root, "commit", "-m", "squash topic")
				if tc.pr {
					// This follow-up stops a no-op merge from proving the squash.
					writeFixture(t, filepath.Join(root, "feature"), []byte("change after the PR landed"))
					fixtureGit(t, root, "commit", "-am", "edit feature after squash")
				}
			} else {
				fixtureGit(t, root, "merge", "--no-ff", "--no-edit", ref)
			}
			setFixtureDefault(t, root)
			plan := gitPlan{path: root, worktrees: true, prune: true}
			if tc.pr {
				plan.lookup = func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
					batches <- pullRequestBatch{refs: refs, results: map[string]pullRequestStatus{
						ref: {prs: []pullRequest{{Number: 7, State: "MERGED", Head: tip, Base: "devel"}}},
					}}
				}
			}
			var finding gitFinding
			var outcome gitOutcome
			for event := range startGitCleanup(t.Context(), plan) {
				switch item := event.(type) {
				case gitFinding:
					if item.item == worktree {
						finding = item
					}
				case gitOutcome:
					if item.item == worktree {
						outcome = item
					}
				case gitProblem:
					t.Errorf("cleanup problem: %v", item.err)
				}
			}
			if finding.verdict != candidate || outcome.status != removed {
				t.Fatalf("expected a landed worktree to be removed, got %+v and %+v", finding, outcome)
			}
			if _, err := os.Stat(worktree); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("linked worktree still exists: %v", err)
			}
			if got := fixtureGit(t, root, "rev-parse", ref); got != tip {
				t.Fatalf("retained worktree branch = %s, want %s", got, tip)
			}
		})
	}
}

func TestGitHubWaitDoesNotHoldBazelAndWorktreeUnblocksItsBase(t *testing.T) {
	root := createGitRepository(t)
	wt := fixtureWorktree(t, root, "already-landed")
	fixtureGit(t, root, "config", "branch.already-landed.remote", "origin")
	output := canonicalTemp(t)
	ready := createBase(t, output, filepath.Join(output, "missing"))
	dependent := createBase(t, output, wt)
	locations := []baseLocation{ready, dependent}
	report := newReport(io.Discard, io.Discard, true, false, false)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	lookupStarted := make(chan struct{})
	readyRemoved := make(chan struct{})
	dependentInspected := make(chan struct{})
	events := startGitCleanup(ctx, gitPlan{path: root, worktrees: true, branches: true, prune: true, lookup: func(ctx context.Context, _ gitRepository, _ []string, _ chan<- pullRequestBatch) {
		close(lookupStarted)
		select {
		case <-readyRemoved:
		case <-ctx.Done():
			return
		}
		select {
		case <-dependentInspected:
		case <-ctx.Done():
			return
		}
	}})

	operations := baseOperations{
		inspect: func(location baseLocation) baseFinding {
			finding := inspectBase(location, hostState{})
			if location == dependent {
				// Test scratch directories may be eligible for removal
				// even while their workspace exists. Exercise the same
				// dependency used for a durable worktree.
				finding.verdict, finding.reason = keep, "workspace still exists"
				finding.waitsForWorkspace = true
				close(dependentInspected)
			}
			return finding
		},
		remove: func(ctx context.Context, finding baseFinding, onDetach func(string)) removalResult {
			if finding.location == ready {
				select {
				case <-lookupStarted:
				case <-ctx.Done():
				}
			}
			if finding.location == dependent {
				if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
					return removalResult{path: finding.location.path, status: failed, reason: fmt.Sprintf("worktree still exists: %v", err)}
				}
			}
			result := removeBase(ctx, finding, absentHost, onDetach)
			if finding.location == ready && result.status == removed {
				close(readyRemoved)
			}
			return result
		},
	}
	err := runCleanup(ctx, func(context.Context) baseStartup {
		return baseStartup{locations: locations, operations: operations}
	}, 2, true, report, events, nil, nil)
	if err != nil || ctx.Err() != nil {
		t.Fatalf("cleanup failed or stalled: %v, %v", err, ctx.Err())
	}
	if report.rows[bazelBases].removals[removed] != 2 || report.rows[gitWorktrees].removals[removed] != 1 ||
		report.rows[gitBranches].removals[removed] != 1 {
		t.Fatalf("expected two bases, one branch and one worktree removed: %+v %+v", report.rows[bazelBases].removals, report.rows)
	}
	if branches := fixtureGit(t, root, "branch", "--format=%(refname:short)"); branches != "devel" {
		t.Fatalf("unexpected remaining branches: %q", branches)
	}
	if _, err := gitOutput(gitCommand(t.Context(), root, "config", "--get", "branch.already-landed.remote")); err == nil {
		t.Fatal("deleted branch retained its tracking configuration")
	}
}

func TestGitCleanupInterleavesInspectionDeletionAndPRBatches(t *testing.T) {
	root := createGitRepository(t)
	first := fixtureWorktree(t, root, "a-landed")
	later := fixtureWorktree(t, root, "b-dirty")
	open := fixtureWorktree(t, root, "c-open")
	writeFixture(t, filepath.Join(later, "unsaved"), []byte("keep this"))

	// Pause one real removal. Make the next checkout's status wait until
	// that removal has started so observing its finding proves overlap.
	bin := canonicalTemp(t)
	started, release := filepath.Join(bin, "started"), filepath.Join(bin, "release")
	installGitWrapper(t, bin, `
if [ "$3" = worktree ] && [ "$4" = remove ] && [ "$6" = "$GC_FIRST_WORKTREE" ]; then
    touch "$GC_REMOVE_STARTED"
    while [ ! -f "$GC_REMOVE_RELEASE" ]; do sleep 0.02; done
elif [ "$3" = status ] && [ "$2" = "$GC_NEXT_WORKTREE" ]; then
    while [ ! -f "$GC_REMOVE_STARTED" ]; do sleep 0.02; done
fi
`)
	t.Setenv("GC_FIRST_WORKTREE", first)
	t.Setenv("GC_NEXT_WORKTREE", later)
	t.Setenv("GC_REMOVE_STARTED", started)
	t.Setenv("GC_REMOVE_RELEASE", release)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	firstBatch, lastBatch := make(chan struct{}), make(chan struct{})
	events := startGitCleanup(ctx, gitPlan{
		path: root, worktrees: true, branches: true, prune: true,
		lookup: func(ctx context.Context, _ gitRepository, _ []string, batches chan<- pullRequestBatch) {
			select {
			case <-firstBatch:
				batches <- pullRequestBatch{refs: []string{"refs/heads/a-landed"}}
			case <-ctx.Done():
				return
			}
			select {
			case <-lastBatch:
				batches <- pullRequestBatch{
					refs: []string{"refs/heads/c-open"},
					results: map[string]pullRequestStatus{"refs/heads/c-open": {
						prs: []pullRequest{{Number: 42, State: "OPEN"}},
					}},
				}
			case <-ctx.Done():
			}
		},
	})
	defer func() {
		cancel()
		// Release the Git mutation even if the scheduling assertion failed.
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Error(err)
		}
		for range events {
		}
	}()

	var inspectedDuringDeletion, removedWorktree, removedBranch, keptOpen bool
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("cleanup stalled (overlap=%t, worktree removed=%t, branch removed=%t)", inspectedDuringDeletion, removedWorktree, removedBranch)
		case event, ok := <-events:
			if !ok {
				if !inspectedDuringDeletion || !removedWorktree || !removedBranch || !keptOpen {
					t.Fatalf("missing cleanup outcomes (overlap=%t, worktree removed=%t, branch removed=%t, open PR kept=%t)",
						inspectedDuringDeletion, removedWorktree, removedBranch, keptOpen)
				}
				return
			}
			switch item := event.(type) {
			case gitFinding:
				switch {
				case item.item == root:
					// Local classification must work before any PR batch completes.
					close(firstBatch)
				case item.item == later && item.verdict == keep:
					if _, err := os.Stat(first); err != nil {
						t.Fatalf("paused worktree should still exist: %v", err)
					}
					inspectedDuringDeletion = true
					writeFixture(t, release, nil)
				case item.item == open && item.verdict == keep && item.reason == "PR #42 is open":
					keptOpen = true
				}
			case gitOutcome:
				switch item.item {
				case first:
					removedWorktree = item.status == removed
				case "a-landed":
					if !removedWorktree || item.status != removed {
						t.Fatalf("branch removal must follow successful worktree removal: %+v", item)
					}
					removedBranch = true
					// A slow unrelated PR batch must not gate either deletion.
					close(lastBatch)
				}
			}
		}
	}
}

func TestGitCleanupReviewsBranchWhenPRLookupFails(t *testing.T) {
	root := createGitRepository(t)
	fixtureGit(t, root, "branch", "feature")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const ref = "refs/heads/feature"
	events := startGitCleanup(ctx, gitPlan{
		path: root, branches: true,
		lookup: func(_ context.Context, _ gitRepository, _ []string, batches chan<- pullRequestBatch) {
			batches <- pullRequestBatch{refs: []string{ref}, err: errors.New("lookup failed")}
		},
	})
	defer func() {
		cancel()
		for range events {
		}
	}()

	for {
		select {
		case <-ctx.Done():
			t.Fatal("cleanup did not classify the branch")
		case event, ok := <-events:
			if !ok {
				t.Fatal("cleanup finished without a branch finding")
			}
			finding, ok := event.(gitFinding)
			if !ok || finding.kind != gitBranches || finding.item != "feature" {
				continue
			}
			if finding.verdict != review || finding.reason != "GitHub PR status is unknown" {
				t.Fatalf("failed PR lookup was treated as no open PR: %+v", finding)
			}
			return
		}
	}
}

func TestGitCleanupKeepsPerRefResultsFromPartialPRBatch(t *testing.T) {
	root := createGitRepository(t)
	fixtureGit(t, root, "branch", "known")
	fixtureGit(t, root, "branch", "uncertain")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	events := startGitCleanup(ctx, gitPlan{
		path: root, branches: true,
		lookup: func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
			results := make(map[string]pullRequestStatus, len(refs))
			for _, ref := range refs {
				results[ref] = pullRequestStatus{}
				if ref == "refs/heads/uncertain" {
					results[ref] = pullRequestStatus{unknown: true}
				}
			}
			batches <- pullRequestBatch{refs: refs, results: results, err: errors.New("partial lookup")}
		},
	})
	defer func() {
		cancel()
		for range events {
		}
	}()

	findings := map[string]gitFinding{}
	for len(findings) != 2 {
		select {
		case <-ctx.Done():
			t.Fatalf("cleanup did not classify both branches: %+v", findings)
		case event, ok := <-events:
			if !ok {
				t.Fatalf("cleanup finished with findings %+v", findings)
			}
			finding, ok := event.(gitFinding)
			if ok && finding.kind == gitBranches && (finding.item == "known" || finding.item == "uncertain") {
				findings[finding.item] = finding
			}
		}
	}
	if findings["known"].verdict != candidate {
		t.Fatalf("complete PR result was blocked by another ref's failure: %+v", findings["known"])
	}
	if findings["uncertain"].verdict != review {
		t.Fatalf("incomplete PR result was not sent to review: %+v", findings["uncertain"])
	}
}

func TestBatchGitAncestry(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "commit", "--allow-empty", "-m", "landed")
	setFixtureDefault(t, path)
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	ancestor := fixtureGit(t, path, "rev-parse", "HEAD~")
	side := fixtureGit(t, path, "commit-tree", "-m", "side", "-p", ancestor, ancestor+"^{tree}")
	sideDescendant := fixtureGit(t, path, "commit-tree", "-m", "descendant", "-p", side, side+"^{tree}")
	fixtureGit(t, path, "tag", "-a", "-m", "annotated side", "side-tag", side)
	sideTag := fixtureGit(t, path, "rev-parse", "refs/tags/side-tag")
	got := batchGitAncestry(t.Context(), repo, []gitWorktree{{tip: repo.mainTip}, {tip: ancestor}}, []gitBranch{
		{tip: repo.mainTip}, {tip: side}, {tip: sideDescendant}, {tip: sideTag},
	}, true)
	for tip, want := range map[string]bool{repo.mainTip: true, ancestor: true, side: false, sideDescendant: false, sideTag: false} {
		if value, ok := got[tip]; !ok || value != want {
			t.Errorf("batched ancestry of %s = %t (present=%t), want %t", tip, value, ok, want)
		}
	}
}

func TestGitCleanupRemovesReadyWorktreeWhileBatchAncestryIsBlocked(t *testing.T) {
	root := createGitRepository(t)
	landed := fixtureWorktree(t, root, "landed")
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "advance default")
	setFixtureDefault(t, root)
	mainTip := fixtureGit(t, root, "rev-parse", "HEAD")

	bin := canonicalTemp(t)
	// Leave the batch blocked until cleanup cancels it. Delay the ready
	// checkout's status until the batch has started to pin the ordering.
	installGitWrapper(t, bin, `
if [ "$3" = rev-list ] && [ "$#" = 4 ] && [ "$4" = "$GC_MAIN_TIP" ]; then
    : > "$GC_BATCH_DIR/started"
    read -r line < "$GC_BATCH_DIR/blocked"
elif [ "$3" = status ] && [ "$2" = "$GC_READY_WORKTREE" ]; then
    while [ ! -f "$GC_BATCH_DIR/started" ]; do sleep 0.02; done
fi
`)
	if err := unix.Mkfifo(filepath.Join(bin, "blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GC_MAIN_TIP", mainTip)
	t.Setenv("GC_BATCH_DIR", bin)
	t.Setenv("GC_READY_WORKTREE", landed)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	events := startGitCleanup(ctx, gitPlan{
		path: root, worktrees: true, branches: true, prune: true,
		lookup: func(ctx context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
			select {
			case batches <- pullRequestBatch{refs: refs}:
			case <-ctx.Done():
			}
		},
	})
	defer func() {
		cancel()
		for range events {
		}
	}()

	var removedWorktree bool
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("cleanup stalled on the batch ancestry walk (worktree removed=%t)", removedWorktree)
		case event, ok := <-events:
			if !ok {
				if !removedWorktree || ctx.Err() != nil {
					t.Fatalf("cleanup did not remove the worktree before canceling the batch (worktree removed=%t, context=%v)",
						removedWorktree, ctx.Err())
				}
				if _, err := os.Stat(landed); !os.IsNotExist(err) {
					t.Fatalf("removed worktree is still present: %v", err)
				}
				return
			}
			if outcome, ok := event.(gitOutcome); ok && outcome.item == landed {
				if outcome.status != removed {
					t.Fatalf("expected worktree removal, got %+v", outcome)
				}
				removedWorktree = true
			}
		}
	}
}

func TestGitWorktreeProofRunsWhileBranchProofsAreBusy(t *testing.T) {
	root := createGitRepository(t)
	landed := fixtureWorktree(t, root, "landed")
	repo, err := openGitRepository(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := repo.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first := fixtureGit(t, root, "commit-tree", "-m", "one", "-p", repo.mainTip, repo.mainTip+"^{tree}")
	second := fixtureGit(t, root, "commit-tree", "-m", "two", "-p", repo.mainTip, repo.mainTip+"^{tree}")
	bin := canonicalTemp(t)
	installGitWrapper(t, bin, `
if [ "$3" = merge-tree ]; then
    read -r main tip
    touch "$GC_PROOF_DIR/$tip.started"
    while [ ! -f "$GC_PROOF_DIR/release" ]; do sleep 0.02; done
    { printf '%s %s\n' "$main" "$tip"; cat; } | "$GC_REAL_GIT" "$@"
    exit $?
fi
`)
	t.Setenv("GC_PROOF_DIR", bin)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	events := make(chan gitEvent)
	inspections := make(chan gitInspection, 1)
	go func() {
		defer close(done)
		defer close(events)
		runGitPipeline(ctx, repo, true, trees,
			[]gitBranch{{ref: "refs/heads/one", tip: first}, {ref: "refs/heads/two", tip: second}},
			nil, nil, inspections, nil, events)
	}()
	defer func() {
		cancel()
		writeFixture(t, filepath.Join(bin, "release"), nil)
		close(inspections)
		for range events {
		}
		<-done
	}()

	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("branch workers did not both start")
		case <-tick.C:
			_, firstErr := os.Stat(filepath.Join(bin, first+".started"))
			_, secondErr := os.Stat(filepath.Join(bin, second+".started"))
			if firstErr != nil || secondErr != nil {
				continue
			}
		}
		break
	}
	inspections <- gitInspection{target: gitTarget{worktree: &trees[1]}}
	for {
		select {
		case <-ctx.Done():
			t.Fatal("busy branch workers held up worktree cleanup")
		case event := <-events:
			if outcome, ok := event.(gitOutcome); ok && outcome.item == landed {
				if outcome.status != removed {
					t.Fatalf("expected worktree removal, got %+v", outcome)
				}
				return
			}
		}
	}
}

func TestTerminalProgressFitsAndAligns(t *testing.T) {
	var out bytes.Buffer
	report := newReport(&out, &out, true, false, false)
	report.addGitInventory(gitInventory{kind: gitWorktrees, total: 2})
	report.addGitInventory(gitInventory{kind: gitBranches, total: 6})
	report.gitInspected(gitFinding{kind: gitWorktrees, item: "a", verdict: candidate})
	report.gitFinished(gitOutcome{kind: gitWorktrees, item: "a", status: removed})
	for _, prune := range []bool{false, true} {
		report.prune = prune
		for _, width := range []int{30, 70, 79, 90} {
			frame := report.progressFrame("Workspace cleanup").render(width)
			if !strings.Contains(frame, "Worktrees") || !strings.Contains(frame, "Branches") || lipgloss.Width(frame) > width {
				t.Fatalf("bad progress layout at width %d in prune=%v:\n%s", width, prune, frame)
			}
			if width >= 70 && (!strings.Contains(frame, "━") || !strings.Contains(frame, "─")) {
				t.Fatalf("missing the live progress bar at width %d in prune=%v:\n%s", width, prune, frame)
			}
		}
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected per-item output: %q", out.String())
	}
}

func TestTerminalProgressAlignsLargeCounts(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	frame := progressFrame{title: "Workspace cleanup", rows: []progressRow{
		{kind: bazelBases, total: 145, eligible: 13, kept: 131, needsReview: 1},
		{kind: gitWorktrees, total: 178, kept: 45, needsReview: 24},
		{kind: repoCacheEntries, total: 10154, eligible: 2336, kept: 7818},
	}}
	lines := strings.Split(frame.render(80), "\n")
	// Every right-aligned column should end at the same position as its heading.
	for _, line := range lines[2:] {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			t.Fatalf("missing progress columns: %q", line)
		}
		cursor := strings.Index(line, fields[len(fields)-5])
		for i, heading := range []string{"Inspected", "Eligible", "Kept", "Review"} {
			value := fields[len(fields)-5+i]
			cursor += strings.Index(line[cursor:], value) + len(value)
			if cursor != strings.Index(lines[1], heading)+len(heading) {
				t.Errorf("%s column is misaligned in %q\n%s", heading, line, frame.render(80))
			}
		}
	}
}

func TestProgressBarColorsMatchCleanupFates(t *testing.T) {
	row := progressRow{total: 12, kept: 4, eligible: 4, needsReview: 2, removed: 2}
	style := lipgloss.NewStyle()
	want := strings.Repeat(style.Foreground(lipgloss.Blue).Render("━"), 4) +
		strings.Repeat(style.Foreground(lipgloss.Green).Render("━"), 2) +
		strings.Repeat(style.Foreground(lipgloss.Cyan).Render("━"), 2) +
		strings.Repeat(style.Foreground(lipgloss.Yellow).Render("━"), 2) +
		"──"
	if got := row.renderBar(12, true); got != want || lipgloss.Width(got) != 12 {
		t.Fatalf("bar = %q, want %q", got, want)
	}

	row.removed = 0
	want = strings.Repeat(style.Foreground(lipgloss.Blue).Render("━"), 4) +
		strings.Repeat(style.Foreground(lipgloss.Cyan).Render("━"), 4) +
		strings.Repeat(style.Foreground(lipgloss.Yellow).Render("━"), 2) +
		"──"
	if got := row.renderBar(12, true); got != want {
		t.Fatalf("preview bar = %q, want %q", got, want)
	}
}

func TestProgressHeadersMatchBarColors(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	frame := progressFrame{title: "Workspace cleanup", prune: true, rows: []progressRow{
		{kind: gitWorktrees, total: 4, eligible: 1, kept: 1, needsReview: 1, removed: 1},
	}}
	lines := strings.Split(frame.render(80), "\n")
	for heading, color := range map[string]color.Color{
		"Eligible": lipgloss.Cyan, "Kept": lipgloss.Blue,
		"Review": lipgloss.Yellow, "Removed": lipgloss.Green,
	} {
		want := lipgloss.NewStyle().Foreground(color).Render(heading)
		if !strings.Contains(lines[1], want) {
			t.Errorf("header %s does not match its bar color: %q", heading, lines[1])
		}
	}
}

func TestProgressBarWithoutColorsHasNoAnsi(t *testing.T) {
	row := progressRow{total: 12, kept: 4, eligible: 4, needsReview: 2, removed: 2}
	got := row.renderBar(12, false)
	if got != "━━━━━━━━━━──" || strings.ContainsRune(got, '\x1b') {
		t.Fatalf("monochrome bar = %q", got)
	}
}

func TestProgressBarColorsPreserveCumulativeRounding(t *testing.T) {
	row := progressRow{total: 12, kept: 2, eligible: 5, needsReview: 2, removed: 1}
	style := lipgloss.NewStyle()
	want := style.Foreground(lipgloss.Blue).Render("━") +
		strings.Repeat(style.Foreground(lipgloss.Cyan).Render("━"), 3) +
		style.Foreground(lipgloss.Yellow).Render("━") +
		"──"
	if got := row.renderBar(7, true); got != want || lipgloss.Width(got) != 7 {
		t.Fatalf("fractional fate bar = %q, want %q", got, want)
	}
}

func TestProgressBarFitsWhenFatesRoundToFractionalCells(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	row := progressRow{kind: gitWorktrees, total: 12, kept: 2, eligible: 5, needsReview: 2, removed: 1}
	frame := progressFrame{title: "Workspace cleanup", prune: true, rows: []progressRow{row}}
	// The row has space for a seven-cell bar. Individual fate counts don't
	// divide evenly, but 9/12 inspected still fills five cells.
	view := frame.render(48)
	if !strings.HasSuffix(view, "  ━━━━━──") || strings.ContainsRune(view, '\x1b') {
		t.Fatalf("unexpected monochrome bar: %q", view)
	}
}

func TestInlineProgressViewResizesAndClearsWithBubbleTea(t *testing.T) {
	report := newReport(io.Discard, io.Discard, false, false, false)
	report.addGitInventory(gitInventory{kind: gitWorktrees, total: 2})
	report.gitInspected(gitFinding{kind: gitWorktrees, verdict: keep})
	model := progressModel{frame: report.progressFrame("Workspace cleanup"), width: 80}
	report.gitInspected(gitFinding{kind: gitWorktrees, verdict: candidate})

	wide := model.View()
	if wide.AltScreen || !strings.Contains(wide.Content, "━") || !strings.Contains(wide.Content, "1/2") {
		t.Fatalf("unexpected wide view: %q", wide.Content)
	}
	next, _ := model.Update(tea.WindowSizeMsg{Width: 30, Height: 24})
	narrow := next.View()
	if narrow.AltScreen || !strings.Contains(narrow.Content, "Worktrees 1/2") || lipgloss.Width(narrow.Content) >= 30 {
		t.Fatalf("unexpected narrow view: %q", narrow.Content)
	}
	finished, quit := next.Update(stopProgressMsg{})
	if view := finished.View(); view.AltScreen || view.Content != "" {
		t.Fatalf("the live view should clear before the summary: %+v", view)
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("expected the renderer to quit")
	}
}

func TestProgressReportsActivePhaseBeforeInventory(t *testing.T) {
	report := newReport(io.Discard, io.Discard, true, false, false)
	delete(report.rows, bazelBases)
	report.cacheActivity = "Checking Bazel references"
	frame := report.liveFrame(false).render(60)
	if !strings.Contains(frame, "Checking Bazel references") || strings.Contains(frame, "\n") {
		t.Fatalf("expected the activity on the only line before inventory:\n%s", frame)
	}
	report.removalActivity(cleanupRemoval{started: true})
	stopping := report.liveFrame(true).render(60)
	if !strings.Contains(stopping, "Finishing current removal") || strings.Contains(stopping, "Checking Bazel references") {
		t.Fatalf("wrong stopping state:\n%s", stopping)
	}
	report.removalActivity(cleanupRemoval{})
	if current := report.liveFrame(true); len(current.activities) != 0 {
		t.Fatalf("completed removal still shown: %+v", current)
	}
	if summary := report.progressFrame("Workspace cleanup interrupted"); len(summary.activities) != 0 {
		t.Fatalf("activities in final summary: %+v", summary)
	}
}

func TestProgressActivityKeepsTableInPlace(t *testing.T) {
	report := newReport(io.Discard, io.Discard, false, false, false)
	report.addGitInventory(gitInventory{kind: gitBranches, total: 6})
	report.addInventory(repoCacheEntries, 9)
	for _, width := range []int{30, 100} {
		report.checkingPRs = 0
		report.cacheActivity = ""
		_, idleTable, _ := strings.Cut(report.liveFrame(false).render(width), "\n")

		report.checkingPRs = 1
		report.cacheActivity = "Checking Bazel references"
		header, busyTable, _ := strings.Cut(report.liveFrame(false).render(width), "\n")
		if idleTable == "" || idleTable != busyTable {
			t.Fatalf("activity moved the table at width %d:\n%s", width, busyTable)
		}
		if width == 100 && (!strings.Contains(header, "Checking GitHub PRs") ||
			!strings.Contains(header, "Checking Bazel references")) {
			t.Fatalf("missing activity in wide heading: %q", header)
		}
		if width == 30 && strings.Contains(header, "Checking") {
			t.Fatalf("expected short heading in narrow terminal: %q", header)
		}
	}
}

func TestProgressShowsSkippedCacheWhileOtherWorkContinues(t *testing.T) {
	report := newReport(io.Discard, io.Discard, true, false, false)
	report.addInventory(repoCacheEntries, 1)
	report.cacheFinished(repoCacheOutcome{removalResult: removalResult{status: skipped}, busy: true})
	header, _, _ := strings.Cut(report.liveFrame(false).render(70), "\n")
	if !strings.Contains(header, "Cache skipped (lock busy)") {
		t.Fatalf("expected busy skip in the heading: %q", header)
	}
}

func TestProgressCoalescesPendingSnapshots(t *testing.T) {
	frames := make(chan progressFrame, 1)
	progress := terminalProgress{frames: frames}
	model := progressModel{frames: frames, width: 80}
	progress.publish(progressFrame{title: "Older snapshot"})
	progress.publish(progressFrame{title: "Latest snapshot"})
	next, cmd := model.Update(model.Init()())
	if !strings.Contains(next.View().Content, "Latest snapshot") {
		t.Fatalf("unexpected progress view: %q", next.View().Content)
	}

	close(frames)
	finished, quit := next.Update(cmd())
	if finished.View().Content != "" {
		t.Fatalf("live view persisted after shutdown: %q", finished.View().Content)
	}
	if _, ok := quit().(tea.QuitMsg); !ok {
		t.Fatal("expected quitting when cleanup closes the frame channel")
	}
}
