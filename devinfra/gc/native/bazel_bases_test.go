package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func canonicalTemp(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func createBase(t *testing.T, root, workspace string) baseLocation {
	t.Helper()
	path := filepath.Join(root, fmt.Sprintf("%x", md5.Sum([]byte(workspace))))
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(path, "README"), []byte("WORKSPACE: "+workspace+"\n"))
	writeFixture(t, filepath.Join(path, "lock"), nil)
	return baseLocation{path: path, hashed: true}
}

func absentHost(context.Context) (hostState, error) { return hostState{}, nil }

func TestOutputBaseEvidence(t *testing.T) {
	root := canonicalTemp(t)
	workspace := filepath.Join(root, "missing-workspace")
	item := createBase(t, root, workspace)
	tests := []struct {
		name string
		host hostState
		want verdict
	}{
		{"absent workspace", hostState{}, candidate},
		{"running Bazel process", hostState{liveBases: map[string]bool{item.path: true}}, keep},
		{"nested mount", hostState{mounts: []string{filepath.Join(item.path, "nested mount")}}, review},
		{"sibling mount", hostState{mounts: []string{item.path + "-other"}}, candidate},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if finding := inspectBase(item, test.host); finding.verdict != test.want {
				t.Fatalf("got %+v, want %s", finding, test.want)
			}
		})
	}
	writeFixture(t, filepath.Join(item.path, "DO_NOT_BUILD_HERE"), []byte(workspace+"-other"))
	if finding := inspectBase(item, hostState{}); finding.verdict != review {
		t.Fatalf("conflicting provenance should require review, got %+v", finding)
	}
}

func TestRunPrunesWhileInspectionIsBlocked(t *testing.T) {
	root := canonicalTemp(t)
	ready := createBase(t, root, filepath.Join(root, "ready"))
	slow := createBase(t, root, filepath.Join(root, "slow"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	entered := make(chan struct{})
	deleted := make(chan struct{})
	report := newReport(io.Discard, io.Discard, true, false, false, []baseLocation{ready, slow})
	operations := baseOperations{
		inspect: func(location baseLocation) baseFinding {
			if location == slow {
				close(entered)
				select {
				case <-deleted:
				case <-ctx.Done():
				}
			} else {
				select {
				case <-entered:
				case <-ctx.Done():
				}
			}
			return inspectBase(location, hostState{})
		},
		remove: func(ctx context.Context, finding baseFinding, onDetach func(string)) removalResult {
			result := removeBase(ctx, finding, absentHost, onDetach)
			if finding.location == ready && result.status == removed {
				close(deleted)
			}
			return result
		},
	}
	err := runCleanup(ctx, func(context.Context) baseStartup {
		return baseStartup{locations: []baseLocation{ready, slow}, operations: operations}
	}, 2, true, report, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || report.rows[bazelBases].removals[removed] != 2 {
		t.Fatalf("the first deletion did not unblock the slow inspection: %s, %v", report.cleanupSummary(), ctx.Err())
	}
}

func TestCancelledQuarantineIsRecovered(t *testing.T) {
	root := canonicalTemp(t)
	item := createBase(t, root, filepath.Join(root, "gone"))
	kept := filepath.Join(root, "kept")
	writeFixture(t, kept, []byte("outside"))
	if err := os.Symlink(kept, filepath.Join(item.path, "outside")); err != nil {
		t.Fatal(err)
	}
	protectedDir := filepath.Join(item.path, "readonly")
	if err := os.Mkdir(protectedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(protectedDir, "data"), []byte("payload"))
	if err := os.Chmod(protectedDir, 0o555); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	trash, err := detachBase(ctx, inspectBase(item, hostState{}), absentHost)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	err = reapTrash(ctx, trash, root)
	trash.Close()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	if _, err := os.Stat(item.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("base still occupies its old path: %v", err)
	}

	locations, err := discoverBases(root, filepath.Join(root, "missing-sessions"))
	if err != nil || len(locations) != 1 {
		t.Fatalf("quarantine discovery: %v, %v", locations, err)
	}
	finding := inspectBase(locations[0], hostState{})
	if finding.verdict != candidate {
		t.Fatalf("quarantine not eligible for recovery: %+v", finding)
	}
	result := removeBase(t.Context(), finding, absentHost, nil)
	if result.status != removed {
		t.Fatalf("recovery failed: %+v", result)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("recovery touched a symlink target: %v", err)
	}
}

func TestRemovalRechecksDirectoryIdentity(t *testing.T) {
	root := canonicalTemp(t)
	workspace := filepath.Join(root, "gone")
	location := createBase(t, root, workspace)
	finding := inspectBase(location, hostState{})
	if err := os.Rename(location.path, location.path+"-original"); err != nil {
		t.Fatal(err)
	}
	createBase(t, root, workspace)
	result := removeBase(t.Context(), finding, absentHost, nil)
	if result.status != skipped || !strings.Contains(result.reason, "changed") {
		t.Fatalf("replaced base should have been skipped: %+v", result)
	}
	if _, err := os.Stat(location.path); err != nil {
		t.Fatalf("replacement was not preserved: %v", err)
	}
}

func TestBazelLockHolder(t *testing.T) {
	var lock *os.File
	var err error
	if path := os.Getenv("WORKSPACE_GC_TEST_LOCK_BASE"); path != "" {
		dir, err := openDirectory(path)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		lock, err = lockBase(dir)
		if err != nil {
			t.Fatal(err)
		}
	} else if path := os.Getenv("WORKSPACE_GC_TEST_LOCK_CACHE"); path != "" {
		lock, err = os.OpenFile(filepath.Join(path, repoCacheLock), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		shared := unix.Flock_t{Type: unix.F_RDLCK, Whence: io.SeekStart}
		if err := unix.FcntlFlock(lock.Fd(), unix.F_SETLK, &shared); err != nil {
			t.Fatal(err)
		}
	} else {
		return
	}
	defer lock.Close()
	fmt.Println("locked")
	_, err = io.Copy(io.Discard, os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
}

func TestBusyBazelLockDoesNotBlockOtherRemoval(t *testing.T) {
	root := canonicalTemp(t)
	busy := createBase(t, root, filepath.Join(root, "busy"))
	free := createBase(t, root, filepath.Join(root, "free"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer holdBazelTestLock(t, ctx, "WORKSPACE_GC_TEST_LOCK_BASE="+busy.path)()

	var output bytes.Buffer
	command := newCommand()
	command.SetArgs([]string{"bazel-bases", "--bazel-output-user-root", root, "--delete"})
	command.SetOut(&output)
	command.SetErr(&output)
	t.Setenv("HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	if err := command.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "1 removed · 1 skipped") {
		t.Fatalf("unexpected output: %s", &output)
	}
	if _, err := os.Stat(busy.path); err != nil {
		t.Fatalf("busy base was not preserved: %v", err)
	}
	if _, err := os.Stat(free.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unrelated base was not removed: %v", err)
	}
}

func holdBazelTestLock(t *testing.T, ctx context.Context, lockEnvironment string) func() {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestBazelLockHolder$")
	cmd.Env = append(os.Environ(), lockEnvironment)
	release, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	releaseLock := func() {
		release.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "locked\n" {
		releaseLock()
		t.Fatalf("lock helper did not acquire the lock: %q, %v", line, err)
	}

	return releaseLock
}

func TestBazelPreparationDoesNotBlockGitOrRepoCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	root := createGitRepository(t)
	tree := fixtureWorktree(t, root, "landed")
	events := startGitCleanup(ctx, gitPlan{path: root, worktrees: true, prune: true})
	cache := newCacheFixture(t)
	entry := createCacheEntry(t, cache, 1)
	report := newReport(io.Discard, io.Discard, true, false, false, nil)

	startup := func(ctx context.Context) baseStartup {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			_, treeErr := os.Lstat(tree)
			_, entryErr := os.Lstat(entry)
			if errors.Is(treeErr, os.ErrNotExist) && errors.Is(entryErr, os.ErrNotExist) {
				return baseStartup{}
			}
			select {
			case <-ctx.Done():
				return baseStartup{err: ctx.Err()}
			case <-ticker.C:
			}
		}
	}
	if err := runCleanup(ctx, startup, 1, true, report, events, &cache, nil); err != nil || ctx.Err() != nil {
		t.Fatalf("Git and cache did not prune during Bazel startup: %v, %v", err, ctx.Err())
	}
	if report.rows[gitWorktrees].removals[removed] != 1 || report.rows[repoCacheEntries].removals[removed] != 1 {
		t.Fatalf("unexpected outcomes: %v", report.rows)
	}
}
