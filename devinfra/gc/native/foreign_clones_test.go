package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureClone(t *testing.T, source, remote string) string {
	t.Helper()
	clone := filepath.Join(canonicalTemp(t), "clone")
	fixtureCloneAt(t, source, remote, clone)
	return clone
}

func fixtureCloneAt(t *testing.T, source, remote, clone string) {
	t.Helper()
	fixtureGit(t, source, "clone", "--no-local", "--", source, clone)
	fixtureGit(t, clone, "remote", "set-url", "origin", remote)
	fixtureGit(t, clone, "config", "user.name", "workspace-gc Test")
	fixtureGit(t, clone, "config", "user.email", "workspace-gc-test@example.invalid")
}

func fixtureCloneDiscovery(t *testing.T, source, clone string) ([]foreignClone, error) {
	t.Helper()
	repo, err := openGitRepository(t.Context(), source)
	if err != nil {
		return nil, err
	}
	trees, err := repo.worktrees(t.Context())
	if err != nil {
		return nil, err
	}
	bases := make(chan baseFinding, 1)
	bases <- baseFinding{workspace: clone}
	close(bases)
	return discoverForeignClones(t.Context(), repo, trees, bases)
}

func installRemoteLookupWrapper(t *testing.T, clone, mode string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "git")
	writeFixture(t, wrapper, []byte(`#!/bin/sh
if [ "$1" = "-C" ] && [ "$2" = "$GC_REMOTE_LOOKUP_PATH" ] && [ "$3" = "remote" ] && [ "$4" = "get-url" ]; then
  case "$GC_REMOTE_LOOKUP_MODE" in
    failed) exit 1 ;;
    malformed) printf 'https://\n'; exit 0 ;;
  esac
fi
exec "$GC_REAL_GIT" "$@"
`))
	if err := os.Chmod(wrapper, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GC_REAL_GIT", git)
	t.Setenv("GC_REMOTE_LOOKUP_PATH", clone)
	t.Setenv("GC_REMOTE_LOOKUP_MODE", mode)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestForeignCloneDiscoveryUsesEffectiveFetchURLs(t *testing.T) {
	source := createGitRepository(t)
	const rawURL = "https://github.example/acme/widgets"
	fixtureGit(t, source, "remote", "add", "origin", rawURL)
	clone := fixtureClone(t, source, rawURL)
	const rewritePrefix = "https://github.example/acme/"
	fixtureGit(t, source, "config", "url.https://source.example/acme/.insteadOf", rewritePrefix)
	fixtureGit(t, clone, "config", "url.https://clone.example/acme/.insteadOf", rewritePrefix)
	if got := fixtureGit(t, source, "config", "--get", "remote.origin.url"); got != fixtureGit(t, clone, "config", "--get", "remote.origin.url") {
		t.Fatalf("fixture raw remote URLs differ: source %q, clone %q", got, fixtureGit(t, clone, "config", "--get", "remote.origin.url"))
	}
	sourceURLs, err := remoteURLs(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	cloneURLs, err := remoteURLs(t.Context(), clone)
	if err != nil {
		t.Fatal(err)
	}
	if sourceURLs["origin"][0] == cloneURLs["origin"][0] {
		t.Fatalf("Git URL rewrites did not produce distinct effective fetch URLs: %q", sourceURLs["origin"][0])
	}
	clones, err := fixtureCloneDiscovery(t, source, clone)
	if err != nil {
		t.Fatal(err)
	}
	if len(clones) != 0 {
		t.Fatalf("clone with a different effective fetch URL was treated as shared: %+v", clones)
	}
}

func TestForeignCloneDiscoveryRejectsFailedOrMalformedEffectiveURLs(t *testing.T) {
	for _, mode := range []string{"failed", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			source := createGitRepository(t)
			const remote = "https://github.example/acme/widgets"
			fixtureGit(t, source, "remote", "add", "origin", remote)
			clone := fixtureClone(t, source, remote)
			installRemoteLookupWrapper(t, clone, mode)
			clones, err := fixtureCloneDiscovery(t, source, clone)
			if err == nil {
				t.Fatalf("effective URL lookup mode %q unexpectedly succeeded", mode)
			}
			if len(clones) != 0 {
				t.Fatalf("effective URL lookup mode %q authorized clone removal: %+v", mode, clones)
			}
		})
	}
}

func assertClonePath(t *testing.T, path string, present bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if (present && err != nil) || (!present && !errors.Is(err, os.ErrNotExist)) {
		t.Errorf("%q: expected present=%t, stat returned %v", path, present, err)
	}
}

func TestForeignCloneCleanupCLI(t *testing.T) {
	source := createGitRepository(t)
	fixtureGit(t, source, "remote", "add", "origin", "https://github.example/acme/widgets")
	remote := "git@github.example:acme/widgets.git"
	safe := fixtureClone(t, source, remote)
	fixtureGit(t, safe, "remote", "rename", "origin", "upstream")
	linked := fixtureWorktree(t, safe, "landed")
	nestedWorkspace := filepath.Join(linked, "vendor", "workspace")
	if err := os.MkdirAll(nestedWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	dirty := fixtureClone(t, source, remote)
	writeFixture(t, filepath.Join(dirty, "untracked"), []byte("uncommitted"))
	unique := fixtureClone(t, source, remote)
	fixtureGit(t, unique, "switch", "-c", "private")
	writeFixture(t, filepath.Join(unique, "unique"), []byte("unlanded"))
	fixtureGit(t, unique, "add", "unique")
	fixtureGit(t, unique, "commit", "-m", "private work")
	uniqueTip := fixtureGit(t, unique, "rev-parse", "HEAD")
	fixtureGit(t, unique, "update-ref", "refs/remotes/origin/devel", uniqueTip)
	fixtureGit(t, unique, "switch", "devel")
	if _, err := gitOutput(gitCommand(t.Context(), source, "cat-file", "-e", uniqueTip)); err == nil {
		t.Fatal("source unexpectedly contains the commit from the independent clone")
	}
	stashed := fixtureClone(t, source, remote)
	writeFixture(t, filepath.Join(stashed, "scratch"), []byte("local stash"))
	fixtureGit(t, stashed, "stash", "--include-untracked")
	unrelated := fixtureClone(t, source, "https://github.example/acme/unrelated")
	outer := fixtureClone(t, source, remote)
	writeFixture(t, filepath.Join(outer, ".git", "info", "exclude"), []byte("ignored/\n"))
	inner := filepath.Join(outer, "ignored", "inner")
	if err := os.Mkdir(filepath.Dir(inner), 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureCloneAt(t, source, "https://github.example/acme/nested-independent", inner)
	writeFixture(t, filepath.Join(inner, "scratch"), []byte("do not delete through the enclosing clone"))

	run := func(args ...string) (string, string) {
		t.Helper()
		plan := newCacheFixture(t)
		t.Setenv("HOME", plan.outputRoot)
		t.Setenv("XDG_STATE_HOME", filepath.Join(plan.outputRoot, "state"))
		for _, workspace := range []string{nestedWorkspace, dirty, unique, stashed, unrelated, outer, inner, source} {
			createBase(t, plan.outputRoot, workspace)
		}
		// A base under the opt-in clone may also be eligible under the
		// normal /tmp rule. In either case its cache ref is releasable.
		safeBase := createBase(t, plan.outputRoot, nestedWorkspace)
		cacheEntry := createCacheEntry(t, plan, 1)
		linkCacheEntry(t, safeBase.path, "cache", cacheEntry)
		var output bytes.Buffer
		cmd := newCommand()
		cmd.SetOut(&output)
		cmd.SetErr(&output)
		cmd.SetArgs(append(args, "--repo", source, "--no-prs", "--bazel-output-user-root", plan.outputRoot))
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("workspace-gc %v: %v\n%s", args, err, &output)
		}
		if !strings.Contains(output.String(), "Foreign clones 5/5 inspected · 1 eligible · 2 kept · 2 review") {
			t.Fatalf("unexpected clone report: %s", &output)
		}
		return output.String(), cacheEntry
	}

	output, _ := run("all", "--delete-foreign-clones")
	if !strings.Contains(output, "Use --prune --delete-foreign-clones") {
		t.Fatalf("expected the preview to explain the opt-in: %s", output)
	}
	assertClonePath(t, safe, true)

	output, _ = run("--prune")
	if !strings.Contains(output, "Use --prune --delete-foreign-clones") {
		t.Fatalf("expected ordinary prune to preserve clones: %s", output)
	}
	assertClonePath(t, safe, true)
	assertClonePath(t, linked, true)

	output, cacheEntry := run("all", "--prune", "--delete-foreign-clones")
	if !strings.Contains(output, "Foreign clones 5/5 inspected · 1 eligible · 2 kept · 2 review · 1 removed · 0 skipped · 0 failed") {
		t.Fatalf("expected one clone removal: %s", output)
	}
	assertClonePath(t, safe, false)
	assertClonePath(t, linked, false)
	for _, path := range []string{source, dirty, unique, stashed, unrelated, outer, inner} {
		assertClonePath(t, path, true)
	}
	if tip := fixtureGit(t, unique, "rev-parse", "refs/heads/private"); tip != uniqueTip {
		t.Fatalf("unchecked-out clone branch tip = %s, want %s", tip, uniqueTip)
	}
	assertCacheEntry(t, cacheEntry, false)
}

func TestForeignCloneCleanupPreservesBrokenRef(t *testing.T) {
	source := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	fixtureGit(t, source, "remote", "add", "origin", remote)
	clone := fixtureClone(t, source, remote)
	fixtureGit(t, clone, "switch", "-c", "private")
	writeFixture(t, filepath.Join(clone, "private"), []byte("unpublished work"))
	fixtureGit(t, clone, "add", "private")
	fixtureGit(t, clone, "commit", "-m", "private work")
	tip := fixtureGit(t, clone, "rev-parse", "HEAD")
	fixtureGit(t, clone, "switch", "devel")
	// Git warns and omits this broken local ref, but exits successfully.
	writeFixture(t, filepath.Join(clone, ".git", "refs", "heads", "private"), []byte(tip[:20]+"z"+tip[21:]+"\n"))
	if _, err := gitOutput(gitCommand(t.Context(), source, "cat-file", "-e", tip)); err == nil {
		t.Fatal("source unexpectedly contains the unpublished commit")
	}

	plan := newCacheFixture(t)
	t.Setenv("HOME", plan.outputRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(plan.outputRoot, "state"))
	createBase(t, plan.outputRoot, clone)
	var output bytes.Buffer
	cmd := newCommand()
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetArgs([]string{"all", "--repo", source, "--no-prs", "--all", "--prune", "--delete-foreign-clones", "--bazel-output-user-root", plan.outputRoot})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("workspace-gc: %v\n%s", err, &output)
	}
	if !strings.Contains(output.String(), "Foreign clones 1/1 inspected · 0 eligible · 0 kept · 1 review") {
		t.Fatalf("broken ref was not classified for review: %s", &output)
	}
	assertClonePath(t, clone, true)
	fixtureGit(t, clone, "cat-file", "-e", tip+"^{commit}")
}

func TestForeignCloneRevalidatesBrokenRef(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	root := fixtureClone(t, path, remote)
	fixtureGit(t, root, "switch", "-c", "private")
	writeFixture(t, filepath.Join(root, "private"), []byte("unpublished work"))
	fixtureGit(t, root, "add", "private")
	fixtureGit(t, root, "commit", "-m", "private work")
	tip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "switch", "devel")
	fixtureGit(t, root, "branch", "-D", "private")

	source, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	snapshot, err := clone.snapshot(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, reason := inspectForeignClone(t.Context(), source, snapshot, nil, nil); got != candidate {
		t.Fatalf("initial clone classification = %s (%s), want candidate", got, reason)
	}
	writeFixture(t, filepath.Join(root, ".git", "refs", "heads", "private"), []byte(tip[:20]+"z"+tip[21:]+"\n"))
	var skip gitSkip
	if err := clone.remove(t.Context(), source, snapshot, nil, t.TempDir(), path); !errors.As(err, &skip) {
		t.Fatalf("expected a broken ref to prevent removal during revalidation, got %v", err)
	}
	assertClonePath(t, root, true)
	fixtureGit(t, root, "cat-file", "-e", tip+"^{commit}")
}

func TestForeignCloneSourceBranchProof(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	root := fixtureClone(t, path, remote)
	const ref = "refs/heads/topic"
	fixtureGit(t, root, "switch", "-c", "topic")
	writeFixture(t, filepath.Join(root, "feature"), []byte("new feature"))
	fixtureGit(t, root, "add", "feature")
	fixtureGit(t, root, "commit", "-m", "topic work")
	tip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "switch", "devel")
	// Make the object available in the source without adding a retained ref.
	fixtureGit(t, path, "fetch", "--no-tags", root, ref)
	source, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	item, err := clone.snapshot(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	classify := func(repo gitRepository, prs pullRequestStatus, want verdict) {
		t.Helper()
		if got, reason := inspectForeignClone(t.Context(), repo, item, map[string]pullRequestStatus{ref: prs}, nil); got != want {
			t.Fatalf("clone classification = %s (%s), want %s", got, reason, want)
		}
	}
	merged := pullRequestStatus{prs: []pullRequest{{Number: 7, State: "MERGED", Head: tip, Base: "devel"}}}
	classify(source, merged, review)

	fixtureGit(t, path, "update-ref", ref, tip)
	classify(source, pullRequestStatus{}, candidate)
	classify(source, pullRequestStatus{prs: []pullRequest{{Number: 8, State: "OPEN"}}}, keep)
	classify(source, pullRequestStatus{unknown: true}, review)

	fixtureGit(t, path, "update-ref", "-d", ref)
	var skip gitSkip
	if err := clone.remove(t.Context(), source, item, nil, t.TempDir(), path); !errors.As(err, &skip) {
		t.Fatalf("expected removal to skip after the retained source ref was deleted, got %v", err)
	}
	if got := fixtureGit(t, root, "rev-parse", ref); got != tip {
		t.Fatalf("retained clone ref = %s, want %s", got, tip)
	}

	// A different commit on the source default can still contain the work.
	originalDefault := source.mainTip
	fixtureGit(t, path, "commit", "--allow-empty", "-m", "advance source default")
	fixtureGit(t, path, "cherry-pick", tip)
	setFixtureDefault(t, path)
	source, err = openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	classify(source, pullRequestStatus{}, candidate)
	fixtureGit(t, path, "update-ref", source.defaultRef, originalDefault)
	if err := clone.remove(t.Context(), source, item, nil, t.TempDir(), path); !errors.As(err, &skip) {
		t.Fatalf("expected removal to skip after the source default moved, got %v", err)
	}
	fixtureGit(t, path, "update-ref", source.defaultRef, source.mainTip)

	// Ref listing can report a broken source ref while exiting with status 0.
	writeFixture(t, filepath.Join(path, ".git", ref), []byte("broken ref\n"))
	classify(source, pullRequestStatus{}, review)
}

func TestForeignCloneRetainsUnsharedBranchAfterLinkedCheckoutRemoval(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	root := fixtureClone(t, path, remote)
	linked := fixtureWorktree(t, root, "topic")
	writeFixture(t, filepath.Join(linked, "feature"), []byte("new feature"))
	fixtureGit(t, linked, "add", "feature")
	fixtureGit(t, linked, "commit", "-m", "topic work")
	tip := fixtureGit(t, linked, "rev-parse", "HEAD")
	fixtureGit(t, root, "update-ref", "refs/remotes/origin/devel", tip)
	source, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	item, err := clone.snapshot(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, reason := inspectForeignClone(t.Context(), source, item, nil, nil); got != candidate {
		t.Fatalf("clone with topic checked out = %s (%s), want candidate", got, reason)
	}
	var skip gitSkip
	if err := clone.remove(t.Context(), source, item, nil, t.TempDir(), path); !errors.As(err, &skip) {
		t.Fatalf("expected removal to skip when the topic became unchecked out, got %v", err)
	}
	assertClonePath(t, linked, false)
	if got := fixtureGit(t, root, "rev-parse", "refs/heads/topic"); got != tip {
		t.Fatalf("retained linked checkout branch = %s, want %s", got, tip)
	}
}

func TestForeignCloneCleanupWithMergedPRIntoSourceUpstream(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.com/test-owner/test-project.git"
	fixtureGit(t, path, "remote", "add", "origin", "https://github.com/test-owner/test-fork.git")
	fixtureGit(t, path, "remote", "add", "upstream", remote)
	root := fixtureClone(t, path, remote)
	baseTip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "update-ref", "refs/remotes/origin/clone-default", baseTip)
	fixtureGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/clone-default")
	fixtureGit(t, root, "switch", "-c", "topic")
	writeFixture(t, filepath.Join(root, "feature"), []byte("new feature"))
	fixtureGit(t, root, "add", "feature")
	fixtureGit(t, root, "commit", "-m", "topic work")
	tip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "advance PR head")
	head := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "switch", "-c", "squash", "devel")
	fixtureGit(t, root, "merge", "--squash", head)
	fixtureGit(t, root, "commit", "-m", "squash topic")
	fixtureGit(t, path, "fetch", "--no-tags", root, "refs/heads/squash:refs/remotes/upstream/main")
	fixtureGit(t, path, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/main")
	fixtureGit(t, root, "switch", "devel")
	fixtureGit(t, root, "branch", "-f", "topic", tip)
	fixtureGit(t, root, "branch", "-D", "squash")
	fixtureGit(t, root, "update-ref", "refs/remotes/origin/pr-7", head)
	if _, err := gitOutput(gitCommand(t.Context(), path, "cat-file", "-e", tip)); err == nil {
		t.Fatal("source unexpectedly contains the original topic commit after fetching the squash")
	}
	plan := newCacheFixture(t)
	base := inspectBase(createBase(t, plan.outputRoot, root), hostState{})
	run := func(pr pullRequest, want verdict, wantOutcome removalStatus) {
		t.Helper()
		bases := make(chan baseFinding, 1)
		bases <- base
		close(bases)
		var got verdict
		var outcome removalStatus
		for event := range startGitCleanup(t.Context(), gitPlan{
			path: path, cloneBases: bases, deleteForeignClones: true, cloneRecoveryDir: t.TempDir(),
			lookup: func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
				statuses := make(map[string]pullRequestStatus, len(refs))
				for _, ref := range refs {
					statuses[ref] = pullRequestStatus{}
					if ref == "refs/heads/topic" {
						statuses[ref] = pullRequestStatus{prs: []pullRequest{pr}}
					}
				}
				batches <- pullRequestBatch{refs: refs, results: statuses}
			},
		}) {
			switch item := event.(type) {
			case gitFinding:
				if item.item == root {
					got = item.verdict
				}
			case gitOutcome:
				if item.item == root {
					outcome = item.status
				}
			case gitProblem:
				t.Errorf("cleanup problem: %v", item.err)
			}
		}
		if got != want || outcome != wantOutcome {
			t.Fatalf("clone classification/removal = %s/%s, want %s/%s", got, outcome, want, wantOutcome)
		}
	}
	run(pullRequest{Number: 7, State: "MERGED", Head: head, Base: "clone-default"}, review, "")
	run(pullRequest{Number: 7, State: "MERGED", Head: baseTip, Base: "main"}, review, "")
	assertClonePath(t, root, true)
	run(pullRequest{Number: 7, State: "MERGED", Head: head, Base: "main"}, candidate, removed)
	assertClonePath(t, root, false)
}

func TestForeignCloneDeletionWaitsOnlyForItsOwnPRs(t *testing.T) {
	source := createGitRepository(t)
	remote := "https://github.com/acme/widgets"
	fixtureGit(t, source, "remote", "add", "origin", remote)
	parent := canonicalTemp(t)
	slow := filepath.Join(parent, "slow")
	ready := filepath.Join(parent, "ready")
	fixtureCloneAt(t, source, remote, slow)
	fixtureCloneAt(t, source, remote, ready)
	fixtureGit(t, slow, "branch", "slow")
	fixtureGit(t, ready, "branch", "ready")

	bazel := newCacheFixture(t)
	bases := make(chan baseFinding, 2)
	for _, clone := range []string{slow, ready} {
		base := createBase(t, bazel.outputRoot, clone)
		bases <- inspectBase(base, hostState{})
	}
	close(bases)

	const defaultRef = "refs/heads/devel"
	var defaultQueries atomic.Int64
	slowStarted, releaseSlow := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	events := startGitCleanup(ctx, gitPlan{
		path: source, cloneBases: bases, deleteForeignClones: true,
		cloneRecoveryDir: t.TempDir(),
		lookup: func(ctx context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
			if slices.Contains(refs, defaultRef) {
				defaultQueries.Add(1)
				batches <- pullRequestBatch{refs: []string{defaultRef}, results: map[string]pullRequestStatus{defaultRef: {}}}
			}
			if slices.Contains(refs, "refs/heads/slow") {
				close(slowStarted)
				select {
				case <-releaseSlow:
				case <-ctx.Done():
					return
				}
				batches <- pullRequestBatch{refs: []string{"refs/heads/slow"}, results: map[string]pullRequestStatus{
					"refs/heads/slow": {prs: []pullRequest{{Number: 17, State: "OPEN"}}},
				}}
			}
			if slices.Contains(refs, "refs/heads/ready") {
				select {
				case <-slowStarted:
				case <-ctx.Done():
					return
				}
				batches <- pullRequestBatch{refs: []string{"refs/heads/ready"}, results: map[string]pullRequestStatus{"refs/heads/ready": {}}}
			}
		},
	})
	defer func() {
		cancel()
		close(releaseSlow)
		for range events {
		}
	}()

	for {
		select {
		case <-ctx.Done():
			t.Fatal("clone deletion stalled behind an unrelated PR")
		case event, ok := <-events:
			if !ok {
				t.Fatal("cleanup finished without deleting the ready clone")
			}
			if result, ok := event.(gitOutcome); ok && result.item == ready {
				if result.status != removed {
					t.Fatalf("expected ready clone to be removed, got %+v", result)
				}
				assertClonePath(t, slow, true)
				assertClonePath(t, ready, false)
				if queries := defaultQueries.Load(); queries != 1 {
					t.Fatalf("expected both clones to share one PR lookup for %s, got %d", defaultRef, queries)
				}
				return
			}
		}
	}
}

func TestPausedRebaseInForeignClonePrimaryCheckoutRequiresReview(t *testing.T) {
	source := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	fixtureGit(t, source, "remote", "add", "origin", remote)
	root := fixtureClone(t, source, remote)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "unlanded work")
	mainTip := fixtureGit(t, source, "rev-parse", "HEAD")
	state := pauseBeforeFirstRebaseReplay(t, root, mainTip)

	repo, err := openGitRepository(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := repo.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	snapshot, err := clone.snapshot(t.Context(), trees)
	if err != nil {
		t.Fatal(err)
	}
	if verdict, reason := inspectForeignClone(t.Context(), repo, snapshot, nil, nil); verdict != keep || !strings.Contains(reason, "rebase in progress") {
		t.Fatalf("foreign clone primary checkout with a paused rebase was not kept: %s: %s", verdict, reason)
	}
	var skip gitSkip
	if err := clone.remove(t.Context(), repo, snapshot, nil, canonicalTemp(t), source); !errors.As(err, &skip) || !strings.Contains(skip.Error(), "rebase in progress") {
		t.Fatalf("foreign clone removal did not recheck the paused rebase: %v", err)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("paused rebase state was removed: %v", err)
	}
}

func TestForeignCloneUsesMatchedGitHubUpstreamForPRProtection(t *testing.T) {
	sourcePath := createGitRepository(t)
	fixtureGit(t, sourcePath, "remote", "add", "origin", "https://github.com/example-owner/source.git")
	fixtureGit(t, sourcePath, "remote", "add", "upstream", "https://github.com/acme/widgets.git")
	root := fixtureClone(t, sourcePath, "https://github.com/contributor/fork.git")
	fixtureGit(t, root, "remote", "add", "upstream", "https://github.com/acme/widgets.git")
	tip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "update-ref", "refs/remotes/upstream/devel", tip)
	fixtureGit(t, root, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/devel")
	fixtureGit(t, root, "switch", "-c", "feature")

	source, err := openGitRepository(t.Context(), sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := source.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bases := make(chan baseFinding, 1)
	bases <- baseFinding{workspace: root}
	close(bases)
	clones, err := discoverForeignClones(t.Context(), source, trees, bases)
	if err != nil {
		t.Fatal(err)
	}
	if len(clones) != 1 {
		t.Fatalf("discovered %d clones, want one: %+v", len(clones), clones)
	}
	clone := clones[0]
	if clone.upstream != "upstream" || clone.githubRepo != "acme/widgets" {
		t.Fatalf("clone identity = remote %q, GitHub repo %q; want upstream acme/widgets", clone.upstream, clone.githubRepo)
	}
	snapshot, err := clone.snapshot(t.Context(), trees)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.repo.remote != "upstream" || snapshot.repo.githubRepository != "acme/widgets" {
		t.Fatalf("PR lookup context = remote %q, repo %q", snapshot.repo.remote, snapshot.repo.githubRepository)
	}

	var called bool
	lookup := func(ctx context.Context, repo gitRepository, refs []string, batches chan<- pullRequestBatch) {
		called = true
		slug, isGitHub, err := pullRequestRepositoryIdentity(ctx, repo)
		if err != nil || !isGitHub || slug != "acme/widgets" {
			t.Errorf("PR target = %q, GitHub %t, error %v; want acme/widgets", slug, isGitHub, err)
		}
		if repo.remote != "upstream" {
			t.Errorf("PR lookup used remote %q, want upstream", repo.remote)
		}
		statuses := make(map[string]pullRequestStatus, len(refs))
		for _, ref := range refs {
			statuses[ref] = pullRequestStatus{}
		}
		statuses["refs/heads/feature"] = pullRequestStatus{prs: []pullRequest{{Number: 42, State: "OPEN"}}}
		batches <- pullRequestBatch{refs: refs, results: statuses}
	}
	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	statuses := cache.check(t.Context(), snapshot.repo, clone.githubRepo, snapshot.refs, lookup, make(chan gitEvent, 8))
	if !called {
		t.Fatal("GitHub lookup was not called for the matched upstream")
	}
	if verdict, reason := inspectForeignClone(t.Context(), source, snapshot, statuses, nil); verdict != keep || reason != "\""+root+"\": PR #42 is open" {
		t.Fatalf("open PR in matched upstream did not protect the clone: %s: %s", verdict, reason)
	}
}

func TestForeignClonePRCacheSkipsLookupWhenDisabled(t *testing.T) {
	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	ref := gitBranch{ref: "refs/heads/feature", tip: "tip"}
	statuses := cache.check(t.Context(), gitRepository{}, "acme/widgets", []gitBranch{ref}, nil, make(chan gitEvent, 8))
	if statuses != nil {
		t.Fatalf("disabled PR lookup returned statuses: %+v", statuses)
	}
}

func TestForeignClonePRCacheIsScopedToGitHubRepository(t *testing.T) {
	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	ref := gitBranch{ref: "refs/heads/feature", tip: "tip"}
	events := make(chan gitEvent, 8)
	var calls atomic.Int64
	failed := cache.check(t.Context(), gitRepository{}, "acme/widgets", []gitBranch{ref}, func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
		calls.Add(1)
		batches <- pullRequestBatch{refs: refs, err: errors.New("GitHub unavailable")}
	}, events)
	if !failed[ref.ref].unknown {
		t.Fatal("failed PR status was treated as a confirmed negative")
	}

	other := cache.check(t.Context(), gitRepository{}, "other/widgets", []gitBranch{ref}, func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
		calls.Add(1)
		results := map[string]pullRequestStatus{ref.ref: {}}
		batches <- pullRequestBatch{refs: refs, results: results}
	}, events)
	if other[ref.ref].unknown {
		t.Fatal("one repository's failed PR check contaminated another repository")
	}
	if calls.Load() != 2 {
		t.Fatalf("lookups = %d, want one per GitHub repository", calls.Load())
	}
}

func TestForeignClonePRCacheMarksMissingBatchResultUnknown(t *testing.T) {
	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	ref := gitBranch{ref: "refs/heads/feature", tip: "tip"}
	statuses := cache.check(t.Context(), gitRepository{}, "acme/widgets", []gitBranch{ref}, func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
		batches <- pullRequestBatch{refs: refs}
	}, make(chan gitEvent, 8))
	if !statuses[ref.ref].unknown {
		t.Fatal("a ref named in a result batch without status was treated as a confirmed negative")
	}
}

func TestForeignClonePRCacheMarksOmittedResultsUnknown(t *testing.T) {
	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	ref := gitBranch{ref: "refs/heads/feature", tip: "tip"}
	statuses := cache.check(t.Context(), gitRepository{}, "acme/widgets", []gitBranch{ref}, func(context.Context, gitRepository, []string, chan<- pullRequestBatch) {}, make(chan gitEvent, 8))
	if !statuses[ref.ref].unknown {
		t.Fatal("a GitHub lookup that returned no result was treated as a confirmed negative")
	}
}

func TestForeignClonePRLookupFailureRequiresReview(t *testing.T) {
	sourcePath := createGitRepository(t)
	remote := "https://github.com/acme/widgets"
	fixtureGit(t, sourcePath, "remote", "add", "origin", remote)
	root := fixtureClone(t, sourcePath, remote)
	source, err := openGitRepository(t.Context(), sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	known, err := source.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote), githubRepo: "acme/widgets"}
	snapshot, err := clone.snapshot(t.Context(), known)
	if err != nil {
		t.Fatal(err)
	}

	cache := clonePRCache{refs: map[clonePRKey]*clonePRResult{}}
	lookup := func(_ context.Context, _ gitRepository, refs []string, batches chan<- pullRequestBatch) {
		batches <- pullRequestBatch{refs: refs, err: errors.New("GitHub unavailable")}
	}
	events := make(chan gitEvent, 8)
	statuses := cache.check(t.Context(), snapshot.repo, clone.githubRepo, snapshot.refs, lookup, events)
	if verdict, reason := inspectForeignClone(t.Context(), source, snapshot, statuses, nil); verdict != review || !strings.Contains(reason, "GitHub PR status is unknown") {
		t.Fatalf("failed PR lookup was treated as no open PR: %s: %s", verdict, reason)
	}
}

func TestForeignCloneRevalidatesBeforeRemovingIt(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	fixtureGit(t, path, "remote", "add", "origin", remote)
	root := fixtureClone(t, path, remote)
	source, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := source.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	item, err := clone.snapshot(t.Context(), trees)
	if err != nil {
		t.Fatal(err)
	}
	if verdict, reason := inspectForeignClone(t.Context(), source, item, nil, nil); verdict != candidate {
		t.Fatalf("expected a clean landed clone, got %s: %s", verdict, reason)
	}

	untracked := filepath.Join(root, "new-work")
	writeFixture(t, untracked, []byte("keep"))
	var skip gitSkip
	if err := clone.remove(t.Context(), source, item, nil, t.TempDir(), source.path); !errors.As(err, &skip) || !strings.Contains(skip.Error(), "uncommitted changes") {
		t.Fatalf("expected the newly dirty clone to be skipped, got %v", err)
	}
	assertClonePath(t, untracked, true)
}

func TestForeignCloneKeepsDetachedTipInMissingWorktree(t *testing.T) {
	path := createGitRepository(t)
	remote := "https://github.example/acme/widgets"
	fixtureGit(t, path, "remote", "add", "origin", remote)
	root := fixtureClone(t, path, remote)
	linked := fixtureWorktree(t, root, "landed")
	fixtureGit(t, linked, "switch", "--detach")
	writeFixture(t, filepath.Join(linked, "unique"), []byte("detached work"))
	fixtureGit(t, linked, "add", "unique")
	fixtureGit(t, linked, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "detached work")
	if err := os.Rename(linked, linked+"-moved"); err != nil {
		t.Fatal(err)
	}
	source, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := source.worktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clone := foreignClone{root: root, upstream: "origin", remoteURL: normalizeRemote(root, remote)}
	item, err := clone.snapshot(t.Context(), trees)
	if err != nil {
		t.Fatal(err)
	}
	if verdict, reason := inspectForeignClone(t.Context(), source, item, nil, nil); verdict != review || !strings.Contains(reason, linked) {
		t.Fatalf("missing checkout with detached work should require review, got %s: %s", verdict, reason)
	}
}

func TestForeignCloneRemovalReleasesWaitingBaseAndCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	plan := newCacheFixture(t)
	workspace := filepath.Join(plan.outputRoot, "removed-clone")
	base := createBase(t, plan.outputRoot, workspace)
	entry := createCacheEntry(t, plan, 1)
	linkCacheEntry(t, base.path, "cache", entry)

	provenance := make(chan baseFinding, 1)
	events := make(chan gitEvent)
	go func() {
		defer close(events)
		select {
		case finding := <-provenance:
			events <- gitRemovedCloneWorkspace(finding.workspace)
		case <-ctx.Done():
		}
	}()
	operations := baseOperations{
		inspect: func(location baseLocation) baseFinding {
			finding := inspectBase(location, hostState{})
			finding.verdict, finding.waitsForWorkspace = keep, true
			return finding
		},
		remove: func(ctx context.Context, finding baseFinding, onDetach func(string)) removalResult {
			return removeBase(ctx, finding, absentHost, onDetach)
		},
	}
	report := newReport(io.Discard, io.Discard, true, false, false, []baseLocation{base})
	if err := runCleanup(ctx, func(context.Context) baseStartup {
		return baseStartup{locations: []baseLocation{base}, operations: operations}
	}, 1, true, report, events, &plan, provenance); err != nil {
		t.Fatal(err)
	}
	if report.rows[bazelBases].removals[removed] != 1 || report.rows[repoCacheEntries].removals[removed] != 1 {
		t.Fatalf("expected the clone event to release the base and cache, got %v and %v", report.rows[bazelBases].removals, report.rows[repoCacheEntries])
	}
	assertCacheEntry(t, entry, false)
}

func TestForeignCloneResumesInterruptedEraseWithoutBazelBase(t *testing.T) {
	source := createGitRepository(t)
	clone := fixtureClone(t, source, "https://github.example/acme/widgets")
	parent := filepath.Dir(clone)
	quarantine, err := os.MkdirTemp(parent, cloneTrashPrefix)
	if err != nil {
		t.Fatal(err)
	}
	dirID, err := ownedCloneDirectory(quarantine)
	if err != nil {
		t.Fatal(err)
	}
	payloadID, err := ownedCloneDirectory(clone)
	if err != nil {
		t.Fatal(err)
	}
	plan := newCacheFixture(t)
	t.Setenv("HOME", plan.outputRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(plan.outputRoot, "state"))
	recoveryDir := filepath.Join(stateDirectory(plan.outputRoot), "clone-recovery")
	record := cloneReceipt{Source: source, Original: clone, Quarantine: quarantine, Directory: dirID, Payload: payloadID}
	receiptPath, err := saveCloneReceipt(recoveryDir, record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, filepath.Join(quarantine, trashPayload)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	item := detachedClone{record, receiptPath}
	if err := item.recover(ctx); !errors.As(err, new(cloneErasePending)) {
		t.Fatalf("interrupted erase = %v, want pending recovery", err)
	}

	run := func(flags ...string) {
		t.Helper()
		var output bytes.Buffer
		cmd := newCommand()
		cmd.SetOut(&output)
		cmd.SetErr(&output)
		cmd.SetArgs(append([]string{"--repo", source, "--no-prs", "--bazel-output-user-root", plan.outputRoot}, flags...))
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("workspace-gc %v: %v\n%s", flags, err, &output)
		}
		if !strings.Contains(output.String(), "Foreign clones 1/1 inspected · 1 eligible") {
			t.Fatalf("missing recovery in summary: %s", &output)
		}
	}
	run("--prune")
	assertClonePath(t, quarantine, true)
	assertClonePath(t, receiptPath, true)
	run("--prune", "--delete-foreign-clones")
	assertClonePath(t, quarantine, false)
	assertClonePath(t, receiptPath, false)
}
