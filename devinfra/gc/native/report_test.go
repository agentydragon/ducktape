package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCleanupSkipsUnavailableGitRepository(t *testing.T) {
	for name, hasCheckout := range map[string]bool{"outside a checkout": false, "missing origin HEAD": true} {
		t.Run(name, func(t *testing.T) {
			plan := newCacheFixture(t)
			base := createBase(t, plan.outputRoot, filepath.Join(plan.outputRoot, "gone"))
			entry := createCacheEntry(t, plan, 1)
			repo := canonicalTemp(t)
			var worktree string
			if hasCheckout {
				repo = createGitRepository(t)
				worktree = fixtureWorktree(t, repo, "landed")
				fixtureGit(t, repo, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
			}

			got := runWorkspaceGC(t, t.Context(), plan.outputRoot,
				"--prune", "--delete-foreign-clones", "--no-prs", "--repo", repo,
				"--bazel-output-user-root", plan.outputRoot)
			if !strings.Contains(got, "Skipped scans (1)") || !strings.Contains(got, repo) {
				t.Fatalf("summary did not identify the skipped Git scan:\n%s", got)
			}
			for _, path := range []string{base.path, entry} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("eligible Bazel state %q was not removed: %v", path, err)
				}
			}
			if hasCheckout {
				fixtureGit(t, worktree, "rev-parse", "--verify", "HEAD")
				fixtureGit(t, repo, "rev-parse", "--verify", "refs/heads/landed")
			}

			command := newCommand()
			command.SetOut(&bytes.Buffer{})
			command.SetArgs([]string{"worktrees", "--no-prs", "--repo", repo})
			if err := command.ExecuteContext(t.Context()); err == nil {
				t.Fatal("Git-only command succeeded without an inspectable repository")
			}
		})
	}
}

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
	if strings.Contains(got, "Measuring sizes") {
		t.Fatalf("measurement status leaked to non-terminal output:\n%s", got)
	}
}

func openProgressPTY(t *testing.T) (master, terminal *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { terminal.Close() })
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100}); err != nil {
		t.Fatal(err)
	}
	return master, terminal
}

func readProgressUntil(t *testing.T, terminal *os.File, expected string) string {
	t.Helper()
	if err := terminal.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var observed strings.Builder
	var buffer [4096]byte
	for !strings.Contains(observed.String(), expected) {
		n, err := terminal.Read(buffer[:])
		observed.Write(buffer[:n])
		if err != nil {
			t.Fatalf("terminal did not show %q: %v\n%q", expected, err, observed.String())
		}
	}
	return observed.String()
}

func progressFixtureFIFO(t *testing.T, env string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gate")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Hold both ends open so the test can signal without blocking on a child.
	pipe, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Close() })
	t.Setenv(env, path)
	return pipe
}

func TestSizesShowsScanAndMeasurementProgressOnTerminal(t *testing.T) {
	master, terminal := openProgressPTY(t)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	repo := createGitRepository(t)
	plan := newCacheFixture(t)
	entry := createCacheEntry(t, plan, 1)
	allowScan := progressFixtureFIFO(t, "GC_ALLOW_SCAN")
	allowSize := progressFixtureFIFO(t, "GC_ALLOW_SIZE")
	sizeStarted := progressFixtureFIFO(t, "GC_SIZE_STARTED")
	bin := t.TempDir()
	installGitWrapper(t, bin, `if [ "$3" = symbolic-ref ]; then read -r _ < "$GC_ALLOW_SCAN"; fi`)
	if err := os.WriteFile(filepath.Join(bin, "du"), []byte(`#!/bin/sh
printf x > "$GC_SIZE_STARTED"
read -r _ < "$GC_ALLOW_SIZE"
printf '1024\t%s\n' "$4"
`), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	var stdout bytes.Buffer
	command := newCommand()
	command.SetOut(&stdout)
	command.SetErr(terminal)
	command.SetArgs([]string{"--sizes", "--no-prs", "--repo", repo, "--bazel-output-user-root", plan.outputRoot})
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = command.ExecuteContext(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	// Cache scanning can finish while the Git lane is still blocked.
	scan := readProgressUntil(t, master, "━")
	if !strings.Contains(scan, "Workspace cleanup") || !strings.Contains(scan, "Repo cache") {
		t.Fatalf("missing live scan panel:\n%q", scan)
	}
	if _, err := allowScan.WriteString("continue\n"); err != nil {
		t.Fatal(err)
	}

	readProgressUntil(t, master, "Measuring sizes (1 eligible)…")
	// Observe the status and the first du starting before we let it finish.
	readProgressUntil(t, sizeStarted, "x")
	if _, err := allowSize.WriteString("continue\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-ctx.Done():
		t.Fatal("workspace-gc did not finish after the first measurement")
	}
	got := stdout.String()
	if !strings.Contains(got, `1.0 KiB allocated in "`+entry+`"`) || !strings.Contains(got, "Repo cache 1/1 inspected") {
		t.Fatalf("stdout lost its size or summary lines:\n%s", got)
	}
	if strings.Contains(got, "Measuring sizes") || strings.Contains(got, "\x1b[") {
		t.Fatalf("terminal progress leaked to stdout:\n%q", got)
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
	report.addInventory(bazelBases, 5)
	for _, verdict := range []verdict{candidate, candidate, candidate, candidate, keep} {
		report.inspected(context.Background(), baseFinding{verdict: verdict})
	}
	for _, status := range []removalStatus{removed, skipped, pending, failed} {
		report.finished(removalResult{path: string(status), status: status})
	}

	for _, kind := range []itemKind{gitWorktrees, gitBranches, gitForeignClones} {
		report.addInventory(kind, 2)
		report.gitInspected(gitFinding{kind: kind, item: "eligible", verdict: candidate})
		report.gitInspected(gitFinding{kind: kind, item: "kept", verdict: keep})
		report.gitFinished(gitOutcome{kind: kind, item: "removed", status: removed})
	}
	report.addInventory(repoCacheEntries, 2)
	report.cacheInspected(context.Background(), repoCacheFinding{path: "/repo-cache/eligible", verdict: candidate})
	report.cacheInspected(context.Background(), repoCacheFinding{path: "/repo-cache/kept", verdict: keep})
	report.cacheFinished(repoCacheOutcome{removalResult: removalResult{path: "/repo-cache/removed", status: removed}})

	report.finish(false)

	wantRows := []string{
		"Bazel bases 5/5 inspected · 3 eligible · 1 kept · 0 review · 1 removed · 1 skipped · 1 awaiting recovery · 1 failed",
		"Worktrees 2/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Branches 2/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Foreign clones 2/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
		"Repo cache 2/2 inspected · 0 eligible · 1 kept · 0 review · 1 removed · 0 skipped · 0 failed",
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
	report.addInventory(gitBranches, 5)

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
	report.addInventory(repoCacheEntries, 1)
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
	report.addInventory(gitBranches, 1)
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
