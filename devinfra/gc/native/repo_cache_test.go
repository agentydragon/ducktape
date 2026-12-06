package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newCacheFixture(t *testing.T) repoCachePlan {
	t.Helper()
	root := canonicalTemp(t)
	plan := repoCachePlan{outputRoot: root, sessionRoot: filepath.Join(root, ".claude", "session-env")}
	if err := os.MkdirAll(plan.contents(), 0o700); err != nil {
		t.Fatal(err)
	}
	return plan
}

func createCacheEntry(t *testing.T, plan repoCachePlan, id int) string {
	t.Helper()
	path := filepath.Join(plan.contents(), strings.Repeat("a", 64), fmt.Sprintf("00000000-0000-0000-0000-%012x", id))
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path+recordedInputsSuffix, []byte("inputs"))
	writeFixture(t, filepath.Join(path, "payload"), []byte("cache contents"))
	return path
}

func linkCacheEntry(t *testing.T, base, name, path string) {
	t.Helper()
	external := filepath.Join(base, "external")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(external, name)); err != nil {
		t.Fatal(err)
	}
}

func executeRepoCache(t *testing.T, ctx context.Context, plan repoCachePlan, args ...string) string {
	t.Helper()
	t.Setenv("HOME", plan.outputRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(plan.outputRoot, "state"))
	var output bytes.Buffer
	command := newCommand()
	command.SetOut(&output)
	command.SetErr(&output)
	command.SetArgs(append([]string{"repo-cache", "--bazel-output-user-root", plan.outputRoot, "--repo", "/missing-repo"}, args...))
	if err := command.ExecuteContext(ctx); err != nil {
		t.Fatalf("repo-cache: %v\n%s", err, &output)
	}
	return output.String()
}

func assertCacheEntry(t *testing.T, path string, present bool) {
	t.Helper()
	for _, path := range []string{path, path + recordedInputsSuffix} {
		_, err := os.Lstat(path)
		if (present && err != nil) || (!present && !errors.Is(err, os.ErrNotExist)) {
			t.Errorf("%q: expected present=%t, stat returned %v", path, present, err)
		}
	}
}

func TestRepoCachePreviewAndDelete(t *testing.T) {
	plan := newCacheFixture(t)
	free, rootRef, sessionRef := createCacheEntry(t, plan, 1), createCacheEntry(t, plan, 2), createCacheEntry(t, plan, 3)
	base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "gone"))
	alias := filepath.Join(plan.outputRoot, "cache alias")
	if err := os.Symlink(plan.contents(), alias); err != nil {
		t.Fatal(err)
	}
	aliased := filepath.Join(alias, filepath.Base(filepath.Dir(rootRef)), filepath.Base(rootRef))
	relative, err := filepath.Rel(filepath.Join(base.path, "external"), aliased)
	if err != nil {
		t.Fatal(err)
	}
	linkCacheEntry(t, base.path, "relative-aliased-ref", relative)
	session := filepath.Join(plan.sessionRoot, "session", sessionBaseName)
	linkCacheEntry(t, session, "ref", sessionRef)
	orphan := filepath.Join(filepath.Dir(free), "00000000-0000-0000-0000-000000000004")
	writeFixture(t, orphan+recordedInputsSuffix, nil)

	preview := executeRepoCache(t, t.Context(), plan)
	if !strings.Contains(preview, "Repo cache 4/4 inspected · 1 eligible · 2 kept · 1 review") {
		t.Fatalf("unexpected preview: %s", preview)
	}
	assertCacheEntry(t, free, true)
	result := executeRepoCache(t, t.Context(), plan, "--delete")
	if !strings.Contains(result, "1 removed · 0 skipped · 0 failed") {
		t.Fatalf("unexpected result: %s", result)
	}
	assertCacheEntry(t, free, false)
	assertCacheEntry(t, rootRef, true)
	assertCacheEntry(t, sessionRef, true)
}

func TestRepoCacheRevalidatesBeforeDetaching(t *testing.T) {
	for _, problem := range []string{"late reference", "broken external", "replaced entry"} {
		t.Run(problem, func(t *testing.T) {
			plan := newCacheFixture(t)
			entry := createCacheEntry(t, plan, 1)
			contents, err := openRepoCache(plan.contents())
			if err != nil {
				t.Fatal(err)
			}
			defer contents.Close()
			items, err := scanRepoCache(t.Context(), contents, hostState{})
			if err != nil || len(items) != 1 || items[0].verdict != candidate {
				t.Fatalf("expected one candidate, got %v, %v", items, err)
			}
			switch problem {
			case "late reference":
				base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "new"))
				linkCacheEntry(t, base.path, "new", entry)
			case "broken external":
				base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "new"))
				if err := os.Symlink("missing", filepath.Join(base.path, "external")); err != nil {
					t.Fatal(err)
				}
			case "replaced entry":
				if err := os.Rename(entry, entry+".old"); err != nil {
					t.Fatal(err)
				}
				createCacheEntry(t, plan, 1)
			}
			trash, results, err := plan.detachCacheEntries(t.Context(), contents, items)
			if trash != nil {
				defer trash.Close()
			}
			if err != nil || len(results) != 1 || results[0].status != skipped {
				t.Fatalf("expected a skip after recheck, got %v, %v", results, err)
			}
			assertCacheEntry(t, entry, true)
		})
	}
}

func TestRepoCacheReferenceScanWhenExternalTreeDisappears(t *testing.T) {
	for _, removeBase := range []bool{true, false} {
		t.Run(fmt.Sprintf("removeBase=%t", removeBase), func(t *testing.T) {
			plan := newCacheFixture(t)
			base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "gone"))
			entry := createCacheEntry(t, plan, 1)
			linkCacheEntry(t, base.path, "ref", entry)
			external := filepath.Join(base.path, "external")
			dir, err := os.Open(external)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			path := external
			if removeBase {
				path = base.path
			}
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}

			refs, err := scanExternalCacheLinks(t.Context(), dir, base.path, plan.contents(), map[string]string{})
			if removeBase && (err != nil || len(refs) != 0) {
				t.Fatalf("removed base should carry no references, got %v, %v", refs, err)
			}
			if !removeBase && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("incomplete scan of a present base should report the read error, got %v, %v", refs, err)
			}
		})
	}
}

func TestRepoCacheCancellationAbandonsBlockedReadOnlyScans(t *testing.T) {
	plan := newCacheFixture(t)
	entry := createCacheEntry(t, plan, 1)
	inventoryStarted := make(chan struct{})
	referencesStarted := make(chan struct{})
	releaseInventory := make(chan struct{})
	releaseReferences := make(chan struct{})
	inventoryDone := make(chan struct{})
	referencesDone := make(chan struct{})
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			close(releaseInventory)
			close(releaseReferences)
		})
	}
	defer release()
	plan.scanEntries = func(ctx context.Context, contents *os.File, host hostState) ([]repoCacheFinding, error) {
		items, err := scanRepoCache(ctx, contents, host)
		if err != nil {
			return nil, err
		}
		close(inventoryStarted)
		<-releaseInventory
		close(inventoryDone)
		return items, nil
	}
	plan.scanReferences = func(ctx context.Context, contents string) (map[string][]string, error) {
		refs, err := plan.references(ctx, contents)
		if err != nil {
			return nil, err
		}
		close(referencesStarted)
		<-releaseReferences
		close(referencesDone)
		return refs, nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	report := newReport(io.Discard, io.Discard, true, false, false, nil)
	coordinatorDone := make(chan error, 1)
	go func() {
		coordinatorDone <- runCleanup(ctx, nil, 1, true, report, nil, &plan, nil)
	}()
	for _, started := range []struct {
		name string
		ch   <-chan struct{}
	}{
		{name: "inventory", ch: inventoryStarted},
		{name: "reference", ch: referencesStarted},
	} {
		select {
		case <-started.ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("repo-cache %s scan did not start", started.name)
		}
	}

	cancel()
	select {
	case err := <-coordinatorDone:
		if err != nil {
			t.Fatalf("cleanup returned an error after cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup waited for the blocked read-only inventory scan")
	}

	// The abandoned scans may finish later. Their buffered results must not
	// send to the closed event stream or touch the coordinator's closed descriptors.
	release()
	for _, finished := range []struct {
		name string
		ch   <-chan struct{}
	}{
		{name: "inventory", ch: inventoryDone},
		{name: "reference", ch: referencesDone},
	} {
		select {
		case <-finished.ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("repo-cache %s scan did not leave after release", finished.name)
		}
	}
	assertCacheEntry(t, entry, true)
}

func TestRepoCachePrunesBeforeAndAfterOutputBaseDetachment(t *testing.T) {
	plan := newCacheFixture(t)
	base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "gone"))
	free, dependent := createCacheEntry(t, plan, 1), createCacheEntry(t, plan, 2)
	linkCacheEntry(t, base.path, "ref", dependent)
	locations := []baseLocation{base}
	report := newReport(io.Discard, io.Discard, true, false, false, locations)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	operations := baseOperations{
		inspect: func(location baseLocation) baseFinding {
			// Hold the base scan until the unrelated cache entry is physically
			// gone. Its dependent entry can only be removed after the base.
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := os.Lstat(free); errors.Is(err, os.ErrNotExist) {
					return inspectBase(location, hostState{})
				}
				select {
				case <-ctx.Done():
					return baseFinding{}
				case <-ticker.C:
				}
			}
		},
		remove: func(ctx context.Context, finding baseFinding, onDetach func(string)) removalResult {
			if _, err := os.Stat(dependent); err != nil {
				return removalResult{path: finding.location.path, status: failed, reason: "cache entry disappeared before its referencing base"}
			}
			return removeBase(ctx, finding, absentHost, func(path string) {
				onDetach(path)
				// Keep the detached base on disk until its cache entry is gone.
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					if _, err := os.Lstat(dependent); errors.Is(err, os.ErrNotExist) {
						return
					}
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
				}
			})
		},
	}
	err := runCleanup(ctx, func(context.Context) baseStartup {
		return baseStartup{locations: locations, operations: operations}
	}, 1, true, report, nil, &plan, nil)
	if err != nil || ctx.Err() != nil {
		t.Fatalf("cleanup failed or stalled: %v, %v", err, ctx.Err())
	}
	if report.rows[bazelBases].removals[removed] != 1 || report.rows[repoCacheEntries].removals[removed] != 2 {
		t.Fatalf("unexpected cleanup outcomes: %v, %v", report.rows[bazelBases].removals, report.rows)
	}
	assertCacheEntry(t, free, false)
	assertCacheEntry(t, dependent, false)
}

func TestRepoCacheDetachesPromotedEntryWhileAnotherIsErasing(t *testing.T) {
	plan := newCacheFixture(t)
	base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "gone"))
	first, dependent := createCacheEntry(t, plan, 1), createCacheEntry(t, plan, 2)
	linkCacheEntry(t, base.path, "ref", dependent)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondFinished := make(chan removalResult, 1)
	release := sync.OnceFunc(func() { close(releaseFirst) })
	defer release()
	plan.eraseCacheEntry = func(ctx context.Context, trash *os.File, result removalResult) removalResult {
		if result.path == first {
			close(firstStarted)
			<-releaseFirst
		}
		result = finishCacheEntry(ctx, trash, result)
		if result.path == dependent {
			secondFinished <- result
		}
		return result
	}

	events := make(chan cacheEvent, 64)
	removedBases := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		runRepoCache(t.Context(), plan, true, removedBases, events)
		close(done)
	}()
	select {
	case <-firstStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("initial independent cache entry did not start erasing")
	}
	if err := os.RemoveAll(base.path); err != nil {
		t.Fatal(err)
	}
	removedBases <- base.path
	close(removedBases)
	select {
	case result := <-secondFinished:
		if result.status != removed {
			t.Fatalf("promoted entry did not finish erasing: %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("promoted cache entry waited for the unrelated physical erasure")
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("repo-cache coordinator did not finish")
	}
	assertCacheEntry(t, first, false)
	assertCacheEntry(t, dependent, false)
}

func TestRepoCacheRecoveryErasureDoesNotBlockLiveDetach(t *testing.T) {
	plan := newCacheFixture(t)
	recovered := createCacheEntry(t, plan, 1)
	contents, err := openRepoCache(plan.contents())
	if err != nil {
		t.Fatal(err)
	}
	items, err := scanRepoCache(t.Context(), contents, hostState{})
	if err != nil || len(items) != 1 {
		t.Fatalf("expected one live cache entry, got %v, %v", items, err)
	}
	trash, detached, err := plan.detachCacheEntries(t.Context(), contents, items)
	contents.Close()
	if err != nil || trash == nil || len(detached) != 1 || detached[0].trash == "" {
		t.Fatalf("expected to detach recovery fixture, got %v, %v", detached, err)
	}
	trash.Close()
	recoveredTrash := detached[0].trash
	live := createCacheEntry(t, plan, 2)

	recoveryStarted := make(chan struct{})
	releaseRecovery := make(chan struct{})
	liveFinished := make(chan removalResult, 1)
	release := sync.OnceFunc(func() { close(releaseRecovery) })
	defer release()
	plan.eraseCacheEntry = func(ctx context.Context, trash *os.File, result removalResult) removalResult {
		if result.path == recoveredTrash {
			close(recoveryStarted)
			<-releaseRecovery
		}
		result = finishCacheEntry(ctx, trash, result)
		if result.path == live {
			liveFinished <- result
		}
		return result
	}
	events := make(chan cacheEvent, 64)
	done := make(chan struct{})
	go func() {
		runRepoCache(t.Context(), plan, true, nil, events)
		close(done)
	}()
	select {
	case <-recoveryStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("recovery erasure did not start")
	}
	select {
	case result := <-liveFinished:
		if result.status != removed {
			t.Fatalf("live entry did not finish erasing: %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("recovery erasure blocked inspection or deletion of a live entry")
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("repo-cache coordinator did not finish")
	}
	assertCacheEntry(t, recovered, false)
	assertCacheEntry(t, live, false)
	if _, err := os.Stat(recoveredTrash); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery erasure left detached entry: %v", err)
	}
}

func TestRepoCacheYieldsToBazelSharedLock(t *testing.T) {
	plan := newCacheFixture(t)
	first, second := createCacheEntry(t, plan, 1), createCacheEntry(t, plan, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer holdBazelTestLock(t, ctx, "WORKSPACE_GC_TEST_LOCK_CACHE="+plan.contents())()

	result := executeRepoCache(t, ctx, plan, "--delete")
	if !strings.Contains(result, "0 removed · 2 skipped · 0 failed") ||
		!strings.Contains(result, "Bazel's repo cache was busy. Skipped 2 entries.") {
		t.Fatalf("expected a single summary for both busy skips, got %s", result)
	}
	assertCacheEntry(t, first, true)
	assertCacheEntry(t, second, true)
}

func TestRepoCacheResumesInterruptedErasure(t *testing.T) {
	plan := newCacheFixture(t)
	entry := createCacheEntry(t, plan, 1)
	replaced := createCacheEntry(t, plan, 2)
	removedByBazel := createCacheEntry(t, plan, 3)
	contents, err := openRepoCache(plan.contents())
	if err != nil {
		t.Fatal(err)
	}
	defer contents.Close()
	items, err := scanRepoCache(t.Context(), contents, hostState{})
	if err != nil || len(items) != 3 {
		t.Fatalf("expected three candidates, got %v, %v", items, err)
	}
	trash, results, err := plan.detachCacheEntries(t.Context(), contents, items)
	if err != nil || trash == nil || len(results) != 3 {
		t.Fatalf("expected three detached entries, got %v, %v", results, err)
	}
	defer trash.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pendingPaths := make(map[string]string)
	for _, result := range results {
		outcome := finishCacheEntry(ctx, trash, result)
		if outcome.status != pending || outcome.trash == "" {
			t.Fatalf("interrupted erasure should remain pending, got %+v", outcome)
		}
		if _, err := os.Stat(outcome.trash); err != nil {
			t.Fatal(err)
		}
		pendingPaths[result.path] = outcome.trash
	}
	assertCacheEntry(t, entry, false)

	// A real replacement cannot reuse the original inode while this
	// directory remains reachable under another name.
	otherTrash := filepath.Join(trash.Name(), "00000000-0000-0000-0000-000000000001")
	badPath := pendingPaths[replaced]
	if err := os.Rename(badPath, otherTrash); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(badPath, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(badPath, "payload"), []byte("replacement"))
	bazelPath := pendingPaths[removedByBazel]
	bazelDir, err := openChildDirectory(trash, filepath.Base(bazelPath))
	if err != nil {
		t.Fatal(err)
	}
	defer bazelDir.Close()
	if err := os.RemoveAll(bazelPath); err != nil {
		t.Fatal(err)
	}
	if err := eraseDirectoryContents(t.Context(), bazelDir); err != nil {
		t.Fatalf("Bazel erased directory while its descriptor was open: %v", err)
	}
	if err := reapCacheEntry(t.Context(), trash, filepath.Base(bazelPath)); err != nil {
		t.Fatalf("erasure already performed by Bazel: %v", err)
	}
	if err := reapCacheEntry(t.Context(), trash, filepath.Base(badPath)); err == nil {
		t.Fatal("eraser accepted a replaced directory")
	}

	preview := executeRepoCache(t, t.Context(), plan)
	if !strings.Contains(preview, "Repo cache 2/2 inspected · 1 eligible · 0 kept · 1 review") {
		t.Fatalf("unexpected preview: %s", preview)
	}
	goodPath := pendingPaths[entry]
	if _, err := os.Stat(goodPath); err != nil {
		t.Fatalf("preview erased detached entry: %v", err)
	}
	result := executeRepoCache(t, t.Context(), plan, "--delete")
	if !strings.Contains(result, "1 removed · 0 skipped · 0 failed") {
		t.Fatalf("unexpected cleanup result: %s", result)
	}
	if _, err := os.Stat(goodPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rerun left detached entry: %v", err)
	}
	for _, path := range []string{badPath, otherTrash} {
		if _, err := os.Stat(filepath.Join(path, "payload")); err != nil {
			t.Errorf("rerun modified unrecognized trash %q: %v", path, err)
		}
	}
}
