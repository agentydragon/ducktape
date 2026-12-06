package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNonTerminalSummaryUsesInventoryOrderAndPreservesCleanupCounts(t *testing.T) {
	var output bytes.Buffer
	report := newReport(&output, &output, true, false, false, nil)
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
	report := newReport(&output, &output, true, false, false, nil)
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
	report := newReport(&output, &output, true, false, false, nil)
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
