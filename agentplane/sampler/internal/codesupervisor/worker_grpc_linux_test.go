//go:build linux

package codesupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

type fixtureSQLFailure struct{}

func (fixtureSQLFailure) SQLState() string { return "57014" }
func (fixtureSQLFailure) Error() string    { return "fixture confidential statement" }

func TestWorkerRPCKeepsFirstFatalCallbackCause(t *testing.T) {
	ctx, rpc, client, _ := setupWorkerRPC(t, rpcStore{appendEvents: func(context.Context, []*codemodepb.CellEvent) ([]int64, error) {
		return nil, &postgres.NamedTransactionError{
			Operation: "fixture.append", BackendPID: 1234, Err: errors.Join(context.DeadlineExceeded, fixtureSQLFailure{}),
		}
	}})
	commands, err := client.Commands(ctx, &codemodepb.CommandsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Recv(); err != nil {
		t.Fatal(err)
	}
	_, callbackErr := client.YieldOutput(ctx, &codemodepb.YieldOutputRequest{})
	_, commandsErr := commands.Recv()
	for _, err := range []error{callbackErr, commandsErr, rpc.callbackError("fixture later error", context.Canceled)} {
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("callback status = %v", err)
		}
		for _, want := range []string{"publish_control_event", "deadline exceeded", "fixture.append", "database operation budget", "SQLSTATE 57014", "PID 1234"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("callback status %v lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "fixture confidential") || strings.Contains(err.Error(), "fixture later error") {
			t.Errorf("callback status includes sensitive text or a later failure: %v", err)
		}
	}
	result := rpc.callbackInterruption()
	if result.GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST ||
		result.GetError() != callbackErr.Error() {
		t.Fatalf("cell result = %v; want worker lost with %v", result, callbackErr)
	}
}

type rpcStore struct {
	cells
	appendEvents func(context.Context, []*codemodepb.CellEvent) ([]int64, error)
}

func (s rpcStore) LoadValue(_ context.Context, _ *codestore.Cell, key string) (json.RawMessage, error) {
	switch key {
	case "fixture-null":
		return json.RawMessage("null"), nil
	case "fixture-too-large":
		return json.RawMessage(fmt.Sprintf("%q", strings.Repeat("x", 2048))), nil
	default:
		return nil, nil
	}
}

func (s rpcStore) Append(ctx context.Context, _ *codestore.Cell, events []*codemodepb.CellEvent, _ uint64) ([]int64, error) {
	return s.appendEvents(ctx, events)
}

func setupWorkerRPC(t *testing.T, store cells) (context.Context, *workerRPC, codemodepb.WorkerServiceClient, *codemodepb.CellStart) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	cell := fixtureCell()
	cell.Start.Source = "text('fixture')"
	cell.Tools = json.RawMessage("[]")
	limits := fixtureLimits()
	limits.OutputFlushInterval = durationpb.New(time.Millisecond)
	host, endHost := newHost(ctx, store, fakeWakeups{}, cell, limits)
	t.Cleanup(endHost)
	parent, child, err := workerSocket()
	if err != nil {
		t.Fatal(err)
	}
	childConn, err := net.FileConn(child)
	_ = child.Close()
	if err != nil {
		_ = parent.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = childConn.Close() })
	rpc := serveWorker(host, parent)
	t.Cleanup(rpc.close)
	conn, err := grpc.NewClient("passthrough:///fixture-worker", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
		return childConn, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return ctx, rpc, codemodepb.NewWorkerServiceClient(conn), cell.Start
}

func TestWorkerRPCRejectsOnlyInvalidOrOversizedRequests(t *testing.T) {
	ctx, rpc, client, expected := setupWorkerRPC(t, rpcStore{})
	if _, err := client.Load(ctx, &codemodepb.LoadRequest{Key: "fixture-missing"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("load before Commands: %v", err)
	}
	commands, err := client.Commands(ctx, &codemodepb.CommandsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	command, err := commands.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if command.GetStart().GetSource() != expected.GetSource() || string(command.GetStart().GetToolsJson()) != "[]" {
		t.Fatalf("unexpected start: %v", command)
	}
	if got := command.GetStart().GetSessionId(); got != rpc.host.cell.SessionID {
		t.Fatalf("worker Session ID %q, want claimed Session %q", got, rpc.host.cell.SessionID)
	}
	if _, err := client.CallTool(ctx, &codemodepb.CallToolRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no call: %v", err)
	}
	if _, err := client.CallTool(ctx, &codemodepb.CallToolRequest{Call: &codemodepb.Call{}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("call with no request: %v", err)
	}
	if _, err := client.Store(ctx, &codemodepb.StoreRequest{Key: "fixture-empty"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("store with no value: %v", err)
	}
	if _, err := client.Load(ctx, &codemodepb.LoadRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("load with no key: %v", err)
	}
	if _, err := client.Store(ctx, &codemodepb.StoreRequest{ValueJson: []byte("null")}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("store with no key: %v", err)
	}
	if _, err := client.Complete(ctx, &codemodepb.CompleteRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("completion with no outcome: %v", err)
	}
	if _, err := client.Store(ctx, &codemodepb.StoreRequest{ValueJson: []byte(strings.Repeat("x", 2048))}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("oversized request: %v", err)
	}
	if _, err := client.Load(ctx, &codemodepb.LoadRequest{Key: "fixture-too-large"}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("oversized answer: %v", err)
	}
	for key, want := range map[string][]byte{"fixture-null": []byte("null"), "fixture-missing": nil} {
		got, err := client.Load(ctx, &codemodepb.LoadRequest{Key: key})
		if err != nil || !proto.Equal(got, &codemodepb.LoadResponse{ValueJson: want}) {
			t.Fatalf("load %s: %v, %v", key, got, err)
		}
	}
	rpc.requestStop()
	if command, err := commands.Recv(); err != nil || command.GetStop() == nil {
		t.Fatalf("stop = %v, %v", command, err)
	}
}

func TestWorkerCompletionRejectsInapplicableLimitReasons(t *testing.T) {
	ctx, rpc, client, _ := setupWorkerRPC(t, rpcStore{})
	commands, err := client.Commands(ctx, &codemodepb.CommandsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Recv(); err != nil {
		t.Fatal(err)
	}
	const failure = "fixture failure"
	for _, reason := range []codemodepb.LimitReason{
		codemodepb.LimitReason_LIMIT_REASON_RUNTIME,
		codemodepb.LimitReason_LIMIT_REASON_SAVED_VALUE,
		codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES,
	} {
		_, err := client.Complete(ctx, &codemodepb.CompleteRequest{
			Outcome: &codemodepb.CompleteRequest_Error{Error: failure}, LimitReason: reason,
		})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("completion with %v: %v", reason, err)
		}
	}
	const memory = codemodepb.LimitReason_LIMIT_REASON_MEMORY
	if _, err := client.Complete(ctx, &codemodepb.CompleteRequest{
		Outcome: &codemodepb.CompleteRequest_Succeeded{Succeeded: &codemodepb.Committed{}}, LimitReason: memory,
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("successful completion with memory limit: %v", err)
	}
	if _, err := client.Complete(ctx, &codemodepb.CompleteRequest{
		Outcome: &codemodepb.CompleteRequest_Error{Error: failure}, LimitReason: memory,
	}); err != nil {
		t.Fatal(err)
	}
	receive(t, rpc.completed)
	if got := rpc.outcome; got.GetStatus() != codemodepb.Finished_STATUS_FAILED || got.GetLimitReason() != memory {
		t.Fatalf("worker outcome = %v, want memory limit failure", got)
	}
}

func TestWorkerOutputCreditWaitsForCommit(t *testing.T) {
	firstAppend := make(chan struct{})
	commit := make(chan struct{})
	ctx, rpc, client, _ := setupWorkerRPC(t, rpcStore{appendEvents: func(ctx context.Context, events []*codemodepb.CellEvent) ([]int64, error) {
		if len(events) != 1 || events[0].GetOutput().GetText() != "fixture" {
			return nil, fmt.Errorf("unexpected output: %v", events)
		}
		close(firstAppend)
		select {
		case <-commit:
			return []int64{1}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	commands, err := client.Commands(ctx, &codemodepb.CommandsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Recv(); err != nil {
		t.Fatal(err)
	}
	acked := make(chan error, 1)
	go func() {
		_, err := client.Output(ctx, &codemodepb.OutputRequest{Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: "fixture"}}})
		acked <- err
	}()
	select {
	case <-firstAppend:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-acked:
		t.Fatalf("outstanding output unexpectedly acknowledged: %v", err)
	default:
	}
	close(commit)
	select {
	case err := <-acked:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := client.Complete(ctx, &codemodepb.CompleteRequest{Outcome: &codemodepb.CompleteRequest_Succeeded{Succeeded: &codemodepb.Committed{}}}); err != nil {
		t.Fatal(err)
	}
	if got := rpc.outcome.GetStatus(); got != codemodepb.Finished_STATUS_SUCCEEDED {
		t.Fatalf("completion status = %v", got)
	}
}

func TestCellStartMustFitWorkerRPC(t *testing.T) {
	s := &Supervisor{limits: fixtureLimits()}
	max := uint64(s.limits.GetMaxWorkerMessageBytes())
	for _, tt := range []struct {
		name   string
		change func(*codestore.Cell)
	}{
		{"catalog", func(c *codestore.Cell) { c.Tools = []byte(strings.Repeat("x", int(max))) }},
		{"store envelope", func(c *codestore.Cell) { c.Start.Limits.StoreValueBytes = max - 1 }},
		{"call result envelope", func(c *codestore.Cell) { c.Start.Limits.CallResultBytes = max - 1 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cell := fixtureCell()
			if s.rejectStart(cell) {
				t.Fatal("valid fixture rejected")
			}
			tt.change(cell)
			if !s.rejectStart(cell) {
				t.Fatal("oversized cell accepted")
			}
		})
	}
}
