//go:build linux

package codesupervisor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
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
			case output <- string(event.GetOutput().GetData()):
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
	got := receive(t, worker.Done())
	if got.GetStatus() != codemodepb.Finished_STATUS_FAILED || got.GetError() != "JavaScript memory limit exceeded" {
		t.Fatalf("worker finished = %v", got)
	}
}
