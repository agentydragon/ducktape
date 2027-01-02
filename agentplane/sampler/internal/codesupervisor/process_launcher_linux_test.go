//go:build linux

package codesupervisor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codeworkerfixture"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/protobuf/types/known/durationpb"
)

func startRustWorker(t *testing.T, source string) (Worker, <-chan string, context.CancelFunc) {
	t.Helper()
	path, err := runfiles.Rlocation("_main/agentplane/code_mode/rust_worker/code_mode_worker")
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := NewProcessLauncher(path)
	if err != nil {
		t.Fatal(err)
	}
	cell := fixtureCell()
	cell.Start.Source = source
	cell.Start.Limits.HeapBytes = 16 * 1024 * 1024
	cell.Start.Limits.ExternalBytes = 1024 * 1024
	cell.Tools = []byte("[]")
	output := make(chan string, 4)
	store := rpcStore{appendEvents: func(ctx context.Context, events []*codemodepb.CellEvent) ([]int64, error) {
		seqs := make([]int64, len(events))
		for i, event := range events {
			if event.GetOutput() == nil {
				return nil, fmt.Errorf("unexpected event: %v", event)
			}
			select {
			case output <- event.GetOutput().GetText():
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			seqs[i] = int64(i + 1)
		}
		return seqs, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	limits := fixtureLimits()
	limits.OutputFlushInterval = durationpb.New(time.Millisecond)
	host, closeHost := newHost(ctx, store, fakeWakeups{}, cell, limits)
	t.Cleanup(closeHost)
	worker, err := launcher.Launch(ctx, host)
	if !codeworkerfixture.LandlockAvailable(t) {
		if err == nil {
			worker.Kill()
			t.Fatal("worker accepted a cell without Landlock ABI 6")
		}
		if err.Error() != "Code Mode worker exited before startup" {
			t.Fatalf("worker startup refusal = %v", err)
		}
		return nil, nil, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Kill)
	return worker, output, closeHost
}

func TestProcessLauncherRunsRustWorker(t *testing.T) {
	worker, output, _ := startRustWorker(t, `
		text("fixture-start");
		text(await load("fixture-null"));
	`)
	if worker == nil {
		return // Startup refusal was checked on this runner.
	}
	if got := receive(t, output); got != "fixture-start" {
		t.Fatalf("first output = %q", got)
	}
	if got := receive(t, output); got != "null" {
		t.Fatalf("second output = %q", got)
	}
	if got := receive(t, worker.Done()); got.GetStatus() != codemodepb.Finished_STATUS_SUCCEEDED {
		t.Fatalf("worker finished = %v", got)
	}
}

func TestProcessLauncherStopsRunningJavaScript(t *testing.T) {
	worker, output, closeHost := startRustWorker(t, `
	    text("fixture-running");
	    for (;;) {}
	`)
	if worker == nil {
		return // Startup refusal was checked on this runner.
	}
	if got := receive(t, output); got != "fixture-running" {
		t.Fatalf("output = %q", got)
	}
	closeHost()
	worker.Stop()
	// Done is emitted by the waiter after the child exits.
	_ = receive(t, worker.Done())
}

func TestProcessLauncherReportsHeapExhaustion(t *testing.T) {
	worker, _, _ := startRustWorker(t, `
		const retained = [];
		for (;;) retained.push(new Array(128).fill(retained.length));
	`)
	if worker == nil {
		return // Startup refusal was checked on this runner.
	}
	got := receive(t, worker.Done())
	if got.GetStatus() != codemodepb.Finished_STATUS_FAILED ||
		got.GetLimitReason() != codemodepb.LimitReason_LIMIT_REASON_MEMORY ||
		got.GetError() != "JavaScript memory limit exceeded" {
		t.Fatalf("worker finished = %v", got)
	}
}

func TestProcessLauncherDoesNotTreatExceptionTextAsALimit(t *testing.T) {
	worker, _, _ := startRustWorker(t, `throw new Error("JavaScript memory limit exceeded");`)
	if worker == nil {
		return // Startup refusal was checked on this runner.
	}
	got := receive(t, worker.Done())
	if got.GetStatus() != codemodepb.Finished_STATUS_FAILED ||
		got.GetLimitReason() != codemodepb.LimitReason_LIMIT_REASON_UNSPECIFIED {
		t.Fatalf("worker finished = %v, want an ordinary failure", got)
	}
}

func TestWorkerLogDrainsWithoutRetainingAboveTheLimit(t *testing.T) {
	capture := &workerLog{limit: 5}
	for _, write := range []string{"fixture", "more"} {
		wrote, err := capture.Write([]byte(write))
		if err != nil || wrote != len(write) {
			t.Fatalf("draining worker output wrote %d: %v", wrote, err)
		}
	}
	if capture.data.String() != "fixtu" || !capture.truncated {
		t.Fatalf("log capture = %q, truncated = %v", capture.data.String(), capture.truncated)
	}
}

func TestWorkerLockdownDeniesFileAndParentSignal(t *testing.T) {
	path, err := runfiles.Rlocation("_main/agentplane/code_mode/rust_worker/sandbox_probe")
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "fixture-private")
	if err := os.WriteFile(fixture, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, fixture)
	output, err := cmd.CombinedOutput()
	if !codeworkerfixture.LandlockAvailable(t) {
		failure, ok := err.(*exec.ExitError)
		if !ok || failure.ExitCode() != 77 {
			t.Fatalf("unsupported kernel did not refuse lockdown: %v: %s", err, output)
		}
		return
	}
	if err != nil {
		t.Fatalf("worker isolation probe: %v: %s", err, output)
	}
}

func TestWorkerProcAccounting(t *testing.T) {
	for _, tc := range []struct {
		status syscall.WaitStatus
		want   string
	}{
		{workerSeccompSetupExit << 8, "seccomp_setup"},
		{workerLandlockSetupExit << 8, "landlock_setup"},
		{syscall.WaitStatus(syscall.SIGKILL), "sigkill"},
		{syscall.WaitStatus(syscall.SIGSYS), "sigsys"},
		{1 << 8, "exit_error"},
	} {
		if got := processExitReason(tc.status); got != tc.want {
			t.Errorf("exit reason = %q, want %q", got, tc.want)
		}
	}
	fixture := "Rss: 128 kB\nPss: 18 kB\nPss_Anon: 7 kB\n"
	if got, ok := readPSS(strings.NewReader(fixture)); !ok || got != 18*1024 {
		t.Fatalf("readPSS() = %d, %t, want %d, true", got, ok, 18*1024)
	}
}
