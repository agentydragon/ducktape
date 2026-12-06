package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type notifyingOutput chan string

func (output notifyingOutput) Write(contents []byte) (int, error) {
	select {
	case output <- string(contents):
	default:
	}
	return len(contents), nil
}

func awaitOutput(ctx context.Context, output <-chan string, expected string) (string, bool) {
	var observed strings.Builder
	for {
		select {
		case contents := <-output:
			observed.WriteString(contents)
			if strings.Contains(observed.String(), expected) {
				return observed.String(), true
			}
		case <-ctx.Done():
			return observed.String(), false
		}
	}
}

func TestSizeMeasurementsReportEveryCandidate(t *testing.T) {
	bin := t.TempDir()
	du := filepath.Join(bin, "du")
	if err := os.WriteFile(du, []byte("#!/bin/sh\nprintf '1024\\t%s\\n' \"$4\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	plan := newCacheFixture(t)
	first := createCacheEntry(t, plan, 1)
	second := createCacheEntry(t, plan, 2)
	got := executeRepoCache(t, t.Context(), plan, "--sizes")
	for _, path := range []string{first, second} {
		if !strings.Contains(got, `allocated in "`+path+`"`) {
			t.Fatalf("size result missing for %q:\n%s", path, got)
		}
	}
	if lines := strings.Count(got, " allocated in "); lines != 2 {
		t.Fatalf("got %d size result lines, want both candidates:\n%s", lines, got)
	}
}

func TestStalledSizeMeasurementDoesNotBlockGitLaneAndCancels(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "du-started")
	fifo := filepath.Join(t.TempDir(), "du-input")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	du := filepath.Join(bin, "du")
	if err := os.WriteFile(du, []byte("#!/bin/sh\n: > \"$WORKSPACE_GC_SIZE_MARKER\"\nread _ < \"$WORKSPACE_GC_SIZE_FIFO\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("WORKSPACE_GC_SIZE_MARKER", marker)
	t.Setenv("WORKSPACE_GC_SIZE_FIFO", fifo)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	output := make(notifyingOutput, 16)
	report := newReport(&output, &output, false, true, true)
	path := filepath.Join(t.TempDir(), "candidate-base")
	prepare := func(context.Context) baseStartup {
		location := baseLocation{path: path}
		return baseStartup{
			locations: []baseLocation{location},
			operations: baseOperations{inspect: func(location baseLocation) baseFinding {
				return baseFinding{location: location, verdict: candidate, reason: "safe to remove"}
			}},
		}
	}
	gitEvents := make(chan gitEvent, 2)
	done := make(chan error, 1)
	go func() {
		err := runCleanup(ctx, prepare, 1, false, report, gitEvents, nil, nil)
		report.finish(ctx.Err() != nil)
		done <- err
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	observed, found := awaitOutput(waitCtx, output, `candidate "`+path+`": safe to remove`)
	if !found {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("cleanup did not exit after cancellation")
		}
		t.Fatalf("candidate finding was not reported:\n%s", observed)
	}
	gitEvents <- gitInventory{kind: gitBranches, total: 1}
	gitEvents <- gitFinding{kind: gitBranches, item: "refs/heads/independent", verdict: keep, reason: "unmerged"}
	close(gitEvents)
	observed, found = awaitOutput(waitCtx, output, `Branches keep "refs/heads/independent"`)
	if !found {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("cleanup did not exit after cancellation")
		}
		t.Fatalf("stalled size measurement prevented the independent Git lane from reporting:\n%s", observed)
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("cleanup exited before the stalled size command started: %v", err)
		case <-waitCtx.Done():
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("cleanup did not exit after cancellation")
			}
			t.Fatal("size command did not start after the scan completed")
		case <-ticker.C:
		}
	}

	cancel()
	joinCtx, joinCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer joinCancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cleanup returned an error after cancellation: %v", err)
		}
	case <-joinCtx.Done():
		t.Fatal("cleanup did not join the canceled size command")
	}
}

func TestNonTerminalSummaryUsesInventoryOrderAndPreservesCleanupCounts(t *testing.T) {
	var output bytes.Buffer
	report := newReport(&output, &output, true, false, false)
	report.addInventory(bazelBases, 4, nil)
	for _, verdict := range []verdict{candidate, keep} {
		report.inspected(context.Background(), baseFinding{verdict: verdict})
	}
	for _, status := range []removalStatus{removed, skipped, pending, failed} {
		report.finished(removalResult{path: string(status), status: status})
	}

	for _, kind := range []itemKind{gitWorktrees, gitBranches, gitForeignClones} {
		report.addGitInventory(gitInventory{kind: kind, total: 2})
		report.gitInspected(gitFinding{kind: kind, item: "kept", verdict: keep})
		report.gitFinished(gitOutcome{kind: kind, item: "removed", status: removed})
	}
	report.addInventory(repoCacheEntries, 2, nil)
	report.cacheInspected(context.Background(), repoCacheFinding{path: "/repo-cache/kept", verdict: keep})
	report.cacheFinished(repoCacheOutcome{removalResult: removalResult{path: "/repo-cache/removed", status: removed}})

	report.finish(false)

	wantRows := []string{
		"Bazel bases 2/4 inspected · 1 eligible · 1 kept · 0 review · 1 removed · 1 skipped · 1 awaiting recovery · 1 failed",
		"Worktrees 1/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Branches 1/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Foreign clones 1/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Repo cache 1/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
	}
	got := output.String()
	previous := -1
	for _, want := range wantRows {
		at := strings.Index(got, want)
		if at <= previous {
			t.Fatalf("summary row missing or out of order: %q\n%s", want, got)
		}
		previous = at
	}
}

func TestCleanupDetailsSurviveUnavailableDetailLog(t *testing.T) {
	var output bytes.Buffer
	report := newReport(&output, &output, true, false, false)
	report.addGitInventory(gitInventory{kind: gitBranches, total: 5})

	stateHome := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(stateHome, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", stateHome)
	if _, err := report.openLog(t.TempDir()); err == nil {
		t.Fatal("openLog succeeded with a file in place of XDG_STATE_HOME")
	}

	for _, item := range []string{"review-a", "review-b", "review-c", "review-d", "review-e"} {
		report.gitInspected(gitFinding{
			kind: gitBranches, item: item, verdict: review, reason: "needs operator review",
		})
	}
	report.gitFinished(gitOutcome{
		kind: gitBranches, item: "refs/heads/advanced", status: failed, reason: "expected SHA changed",
	})
	report.finished(removalResult{
		path: "/bases/needs-recovery", status: pending, reason: "recovery receipt retained", trash: "/trash/needs-recovery",
	})
	report.addInventory(repoCacheEntries, 1, nil)
	report.cacheFinished(repoCacheOutcome{removalResult: removalResult{
		path: "/cache/needs-recovery", status: failed, reason: "quarantine could not be removed", trash: "/trash/cache-entry",
	}})
	report.finish(false)

	got := output.String()
	for _, want := range []string{
		`Review branches "review-a": needs operator review`,
		`Review branches "review-b": needs operator review`,
		`Review branches "review-c": needs operator review`,
		"Cannot open detail log:",
		"Cleanup details (detail log unavailable):",
		`failed "refs/heads/advanced": expected SHA changed`,
		`pending "/bases/needs-recovery": recovery receipt retained ("/trash/needs-recovery")`,
		`failed "/cache/needs-recovery": quarantine could not be removed ("/trash/cache-entry")`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `Review branches "review-d"`) || strings.Contains(got, `Review branches "review-e"`) {
		t.Fatalf("report exceeded the warning limit:\n%s", got)
	}
}

func TestCleanupDetailsStayInLogWhenAvailable(t *testing.T) {
	var output bytes.Buffer
	report := newReport(&output, &output, true, false, false)
	report.addGitInventory(gitInventory{kind: gitBranches, total: 1})
	log, err := report.openLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	report.gitFinished(gitOutcome{
		kind: gitBranches, item: "refs/heads/advanced", status: failed, reason: "expected SHA changed",
	})
	report.finish(false)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	got := output.String()
	if strings.Contains(got, "Cleanup details (detail log unavailable):") {
		t.Fatalf("cleanup detail leaked into concise output with a working log:\n%s", got)
	}
	if !strings.Contains(got, "Details in ") {
		t.Fatalf("report omitted the detail log path:\n%s", got)
	}
	contents, err := os.ReadFile(report.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "expected SHA changed") {
		t.Fatalf("detail log omitted cleanup failure: %s", contents)
	}
}
