package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	execfake "github.com/agentydragon/ducktape/agentplane/testing/executor"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestSessionEnvironmentUsesSelectedInheritance(t *testing.T) {
	e := Executor{inherit: "none", environment: map[string]string{"TEST_SESSION": "session-value"}}
	p := e.envPolicy()
	if p.GetInherit() != "none" || p.GetSet()["TEST_SESSION"] != "session-value" {
		t.Fatalf("unexpected Session policy: %v", p)
	}
}

func TestExecutorRejectsMalformedInputBeforeDispatch(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{OnOpenSession: func(ctx context.Context, _ *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), ExecutionSessionId: "fake-shell-session",
			Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
		}}, nil
	}}
	executor := newFakeExecutor(t, store, owner, client)
	if operation, err := executor.transport.EnsureSession(t.Context()); err != nil || operation.Outcome != executorintent.Outcome_OUTCOME_COMPLETED {
		t.Fatalf("initialize fake shell=%+v error=%v", operation, err)
	}
	starts := 0
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	for _, tc := range []struct{ name, tool, args string }{
		{"negative exec yield", "exec_command", `{"cmd":"touch /tmp/should-not-run","yield_time_ms":-1}`},
		{"missing cmd", "exec_command", `{"workdir":"/tmp"}`},
		{"non-object exec input", "exec_command", `"touch /tmp/should-not-run"`},
		{"shell the executor does not report", "exec_command", `{"cmd":"touch /tmp/should-not-run","shell":"zsh"}`},
		{"string session_id", "write_stdin", `{"session_id":"test-process"}`},
		{"fractional stdin yield", "write_stdin", `{"session_id":1000,"yield_time_ms":1.5}`},
		{"non-string chars", "write_stdin", `{"session_id":1000,"chars":true}`},
		{"missing session_id", "write_stdin", `{"chars":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executor.invoke(context.Background(), tc.tool, json.RawMessage(tc.args))
			if !errors.As(err, new(*toolcontract.Rejection)) {
				t.Fatalf("malformed input error=%v, want a tool error", err)
			}
		})
	}
	if starts != 0 {
		t.Fatalf("malformed input dispatched %d process starts", starts)
	}
}

func TestOpenSessionEnvironmentFailureIsCatchableAndNotDispatched(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{}
	opens, starts := 0, 0
	client.OnOpenSession = func(context.Context, *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		opens++
		if opens == 1 {
			return nil, executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED)
		}
		return &execfake.Stream{Ctx: t.Context(), Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), ExecutionSessionId: "fake-recovered-session",
		}}, nil
	}
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	e := newFakeExecutor(t, store, owner, client)
	e.environment = map[string]string{}

	result, err := e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo must not run"}`))
	var outcome *ToolOutcomeError
	if result != nil || !errors.As(err, &outcome) {
		t.Fatalf("exec_command result=%v error=%v, want a catchable tool outcome", result, err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(outcome.Error()), &message); err != nil {
		t.Fatalf("environment failure is not structured JSON: %v: %s", err, outcome.Error())
	}
	if message["environment_state"] != "STATE_SUSPENDED" || message["remote_outcome"] != "OUTCOME_NOT_DISPATCHED" ||
		message["request_outcome"] != "OUTCOME_NOT_DISPATCHED" || message["automatic_replay"] != false ||
		message["method"] != "process/start" {
		t.Fatalf("environment failure facts=%+v", message)
	}
	if opens != 1 || starts != 0 {
		t.Fatalf("OpenSession attempts=%d StartProcess attempts=%d, want one open and no start", opens, starts)
	}
	processes := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_process WHERE conversation_id=$1`, owner.ConversationID)
	if processes != 0 {
		t.Fatalf("environment refusal before workspace setup registered %d processes, want none", processes)
	}
	if _, err := e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo recovered","yield_time_ms":0}`)); err != nil {
		t.Fatalf("later operation after catchable environment failure: %v", err)
	}
	if opens != 2 || starts != 1 {
		t.Fatalf("later operation after known refusal opens=%d starts=%d, want a fresh open and one start", opens, starts)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestTypedStartEnvironmentFailureIsNotReplayed(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{}
	starts := 0
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		return nil, executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY)
	}
	e := newFakeExecutor(t, store, owner, client)
	e.environment = map[string]string{}

	_, err := e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"touch should-not-run"}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("exec_command error=%v, want catchable environment refusal", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(outcome.Error()), &message); err != nil {
		t.Fatalf("environment failure is not structured JSON: %v: %s", err, outcome.Error())
	}
	if message["environment_state"] != "STATE_NOT_READY" || message["remote_outcome"] != "OUTCOME_NOT_DISPATCHED" ||
		message["request_outcome"] != "OUTCOME_NOT_DISPATCHED" || message["automatic_replay"] != false || message["intent_id"] == "" {
		t.Fatalf("environment failure facts=%+v", message)
	}
	if starts != 1 {
		t.Fatalf("StartProcess attempts=%d, want exactly one", starts)
	}
	var processStatus string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_process WHERE conversation_id=$1 ORDER BY id DESC LIMIT 1`, owner.ConversationID).Scan(&processStatus); err != nil {
		t.Fatal(err)
	}
	if processStatus != string(executionstate.ProcessExited) {
		t.Fatalf("known not-dispatched process status=%q, want exited", processStatus)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestTypedReadEnvironmentFailurePreservesUnknownProcessEvidence(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	registerRunningModelProcess(t, store, owner, "suspended-process", 1400, 8, "output before suspension\n")
	client := &execfake.Client{}
	reads := 0
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		return nil, executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED)
	}
	e := newFakeExecutor(t, store, owner, client)

	_, err := e.invoke(t.Context(), "write_stdin", json.RawMessage(`{"session_id":1400}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("write_stdin error=%v, want catchable environment refusal", err)
	}
	outerEvidence := outcome.evidence
	if outerEvidence.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN || outerEvidence.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED ||
		outerEvidence.AfterSeq == nil || *outerEvidence.AfterSeq != 8 || outerEvidence.GetBuffered() == nil ||
		!bytes.Equal(outerEvidence.GetBuffered().GetRetained(), []byte("output before suspension\n")) {
		t.Fatalf("outer tool failure lost typed unknown-process evidence: %v", outerEvidence)
	}
	message := modelFailure(t, outcome.Error())
	if message.GetEnvironmentState() != executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED || message.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN ||
		message.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED || message.AutomaticReplay == nil || message.GetAutomaticReplay() ||
		message.GetMethod() != "process/read" || message.GetProcessId() != "suspended-process" ||
		message.GetExecutionSessionId() != "retained-executor" || message.AfterSeq == nil || message.GetAfterSeq() != 8 ||
		message.GetObservedOutput().GetText() != "output before suspension\n" {
		t.Fatalf("process read environment failure facts=%v", message)
	}
	if reads != 1 {
		t.Fatalf("ReadProcess calls=%d, want no automatic retry", reads)
	}
	process, err := store.Process(t.Context(), owner, "suspended-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessAbandoned || process.AfterSequence == nil || *process.AfterSequence != 8 ||
		string(process.BufferedOutput) != "output before suspension\n" {
		t.Fatalf("uncertain process state or output was lost: %+v", process)
	}
	read := storetest.OneExecutorIntent(t, store, owner.ConversationID, func(r *executorintent.Request) bool { return r.GetReadProcess() != nil })
	failure := read.Result.GetFailure()
	if read.Result.GetOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED || failure.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED ||
		failure.GetEnvironmentState() != executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED || read.Request.GetReadProcess().GetAfterSeq() != 8 ||
		string(failure.GetOutput().GetRetained()) != "output before suspension\n" {
		t.Fatalf("nested read intent did not retain pre-dispatch evidence: %v", read)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestTypedNotDispatchedStartSettlesWithZeroCursor(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "not-dispatched-start", 1402, false); err != nil {
		t.Fatal(err)
	}
	zero := uint64(0)
	output := outputbuffer.New(16)
	output.Append(nil)
	executor := newFakeExecutor(t, store, owner, &execfake.Client{})
	err := executor.outcomeToolError(t.Context(), &transport.Failure{
		Kind: transport.FailureNotDispatched, Method: transport.MethodProcessStart, ProcessID: "not-dispatched-start", ExecutionSessionID: "retained-executor",
		AfterSequence: &zero, Output: output, Cause: errors.New("executor session unavailable"),
	})
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("not-dispatched start error=%v, want a catchable tool outcome", err)
	}
	evidence := outcome.evidence
	if evidence.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED || evidence.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED ||
		evidence.AfterSeq == nil || *evidence.AfterSeq != 0 || evidence.GetBuffered() == nil || len(evidence.GetBuffered().GetRetained()) != 0 ||
		evidence.GetTransportError() != "executor session unavailable" {
		t.Fatalf("not-dispatched start lost typed zero/empty evidence: %v", evidence)
	}
	process, err := store.Process(t.Context(), owner, "not-dispatched-start")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessExited || process.AfterSequence == nil || *process.AfterSequence != 0 {
		t.Fatalf("known not-dispatched start was not settled with its zero cursor: %+v", process)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

// modelFailure decodes a structured rejection as the model receives it.
func modelFailure(t *testing.T, text string) *executorintent.ExecutionFailure {
	t.Helper()
	failure := &executorintent.ExecutionFailure{}
	if err := protojson.Unmarshal([]byte(text), failure); err != nil {
		t.Fatalf("rejection is not a structured failure: %v: %s", err, text)
	}
	return failure
}

func TestExecutionFailureEvidencePreservesCursorAndOutputPresence(t *testing.T) {
	largeCursor := uint64(1<<53 + 17)
	outputBytes := []byte{0, 'x', 0xff}
	output := outputbuffer.New(16)
	output.Append(outputBytes)
	evidence := executionFailureRecord{
		method: transport.MethodProcessRead, remoteOutcome: executorintent.Outcome_OUTCOME_UNKNOWN,
		afterSequence: &largeCursor, output: output,
	}.toolEvidence()
	if evidence.AfterSeq == nil || *evidence.AfterSeq != largeCursor || !bytes.Equal(evidence.GetBuffered().GetRetained(), outputBytes) {
		t.Fatalf("evidence changed cursor or full output: %v", evidence)
	}

	zero := uint64(0)
	empty := outputbuffer.New(16)
	empty.Append([]byte{})
	emptyEvidence := executionFailureRecord{method: transport.MethodProcessRead, afterSequence: &zero, output: empty}.toolEvidence()
	if emptyEvidence.AfterSeq == nil || *emptyEvidence.AfterSeq != 0 || emptyEvidence.Buffered == nil {
		t.Fatalf("evidence lost a zero cursor or an observed empty output: %v", emptyEvidence)
	}
	if absent := (executionFailureRecord{method: transport.MethodProcessRead, afterSequence: &zero}.toolEvidence()); absent.Buffered != nil {
		t.Fatalf("evidence fabricated output it never observed: %v", absent)
	}
}

func TestTypedWriteEnvironmentFailureDoesNotReplayInput(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "refused-write-process", 1401, true); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "refused-write-process", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	client := &execfake.Client{}
	writes := 0
	client.OnWriteProcess = func(context.Context, *executorpb.WriteProcessRequest) (*executorpb.WriteProcessResponse, error) {
		writes++
		return nil, executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	e := newFakeExecutor(t, store, owner, client)

	_, err := e.invoke(t.Context(), "write_stdin", json.RawMessage(`{"session_id":1401,"chars":"must not be sent"}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("write_stdin error=%v, want catchable environment refusal", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(outcome.Error()), &message); err != nil {
		t.Fatalf("environment failure is not structured JSON: %v: %s", err, outcome.Error())
	}
	if message["environment_state"] != "STATE_CONTROL_ROUTE_UNAVAILABLE" || message["remote_outcome"] != "OUTCOME_NOT_DISPATCHED" ||
		message["request_outcome"] != "OUTCOME_NOT_DISPATCHED" || message["automatic_replay"] != false || message["method"] != "process/write" {
		t.Fatalf("write refusal facts=%+v", message)
	}
	if writes != 1 {
		t.Fatalf("WriteProcess calls=%d, want exactly one", writes)
	}
	process, err := store.Process(t.Context(), owner, "refused-write-process")
	if err != nil || process.Status != executionstate.ProcessRunning {
		t.Fatalf("not-dispatched write changed process state: process=%+v err=%v", process, err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestApplyPatchStartRejectionIsReturnedAsNestedToolFailure(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{}
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		return &executorpb.StartProcessResponse{Status: rejectedExecutionStatus("patch rejected")}, nil
	}
	e := newFakeExecutor(t, store, owner, client)

	_, err := e.invoke(t.Context(), "apply_patch", json.RawMessage(`"*** Begin Patch\n*** End Patch"`))
	if !errors.As(err, new(*toolcontract.Rejection)) {
		t.Fatalf("apply_patch error=%v, want a rejected nested tool promise", err)
	}
	if errors.As(err, new(*ToolOutcomeError)) {
		t.Fatalf("known pre-launch rejection reported an uncertain effect: %v", err)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Processes) != 0 {
		t.Fatalf("rejected start left live process state: %+v", state.Processes)
	}
	var processStatus string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_process WHERE conversation_id=$1`, owner.ConversationID).Scan(&processStatus); err != nil {
		t.Fatal(err)
	}
	if processStatus != "exited" {
		t.Fatalf("rejected start process status=%q, want exited after durable settlement", processStatus)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestRejectedProcessReadDuringToolAbandonsOnlyThatHandle(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	registerRunningModelProcess(t, store, owner, "expired-native-process", 1200, 7, "observed output")
	registerRunningModelProcess(t, store, owner, "unrelated-live-process", 1201, 3, "other output")
	client := &execfake.Client{}
	reads := 0
	client.OnReadProcess = func(_ context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		if request.ProcessId != "expired-native-process" {
			t.Fatalf("read process ID=%q", request.ProcessId)
		}
		reads++
		if reads == 1 {
			return &executorpb.ReadProcessResponse{
				Status:  execfake.CompletedStatus(),
				Chunks:  []*executorpb.ExecutionOutputChunk{{Seq: 8, Stream: "stdout", Data: []byte("new output")}},
				NextSeq: 9,
			}, nil
		}
		return &executorpb.ReadProcessResponse{Status: rejectedExecutionStatus("process unavailable")}, nil
	}
	e := newFakeExecutor(t, store, owner, client)

	_, err := e.invoke(t.Context(), "write_stdin", json.RawMessage(`{"session_id":1200}`))
	if !errors.As(err, new(*toolcontract.Rejection)) {
		t.Fatalf("write_stdin error=%v, want a rejected nested tool promise", err)
	}
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("missing process rejection evidence: %v", err)
	}
	if evidence := outcome.evidence; evidence.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN || evidence.AutomaticReplay == nil || evidence.GetAutomaticReplay() {
		t.Fatalf("missing process rejection evidence=%v", evidence)
	}
	stale, err := store.Process(t.Context(), owner, "expired-native-process")
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != "abandoned" || stale.AfterSequence == nil || *stale.AfterSequence != 8 || string(stale.BufferedOutput) != "observed outputnew output" {
		t.Fatalf("stale process lost prior evidence or claimed a terminal result: %+v", stale)
	}
	if reads != 2 {
		t.Fatalf("process read calls=%d, want one observed page and a later rejection", reads)
	}
	live, err := store.Process(t.Context(), owner, "unrelated-live-process")
	if err != nil {
		t.Fatal(err)
	}
	if live.Status != "running" || live.AfterSequence == nil || *live.AfterSequence != 3 || string(live.BufferedOutput) != "other output" {
		t.Fatalf("unrelated process changed after rejection: %+v", live)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestReconcileRejectedProcessReadContinuesPastUnrelatedLiveProcess(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	registerRunningModelProcess(t, store, owner, "expired-native-process", 1300, 9, "observed output")
	registerRunningModelProcess(t, store, owner, "unrelated-live-process", 1301, 4, "other output")
	reads := map[string]int{}
	client := &execfake.Client{}
	client.OnReadProcess = func(_ context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads[request.ProcessId]++
		if request.ProcessId == "expired-native-process" {
			return &executorpb.ReadProcessResponse{Status: rejectedExecutionStatus("process unavailable")}, nil
		}
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Chunks: []*executorpb.ExecutionOutputChunk{}}, nil
	}
	e := newFakeExecutor(t, store, owner, client)

	progressed, err := e.ReconcileProcesses(t.Context(), time.Second)
	if err != nil || !progressed {
		t.Fatalf("progressed=%t error=%v, want handled stale handle", progressed, err)
	}
	if reads["expired-native-process"] != 1 || reads["unrelated-live-process"] != 1 {
		t.Fatalf("reconciliation reads=%v, want both handles visited", reads)
	}
	stale, err := store.Process(t.Context(), owner, "expired-native-process")
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != "abandoned" || stale.AfterSequence == nil || *stale.AfterSequence != 9 || string(stale.BufferedOutput) != "observed output" {
		t.Fatalf("reconciliation lost stale process evidence: %+v", stale)
	}
	live, err := store.Process(t.Context(), owner, "unrelated-live-process")
	if err != nil {
		t.Fatal(err)
	}
	if live.Status != "running" || live.AfterSequence == nil || *live.AfterSequence != 4 || string(live.BufferedOutput) != "other output" {
		t.Fatalf("unrelated process changed during reconciliation: %+v", live)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestRejectedExecutorOperationRemainsOperationalWhenJournalFails(t *testing.T) {
	t.Run("intent result", func(t *testing.T) {
		store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
		// A Result encodes its outcome first: field 1, OUTCOME_REJECTED (2), is bytes 08 02.
		_, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_intent ADD CONSTRAINT test_rejected_executor_intent CHECK (
			result_proto IS NULL OR substring(result_proto FROM 1 FOR 2) <> '\x0802'::bytea)`)
		if err != nil {
			t.Fatal(err)
		}
		client := &execfake.Client{}
		client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
			return &executorpb.StartProcessResponse{Status: rejectedExecutionStatus("patch rejected")}, nil
		}
		e := newFakeExecutor(t, store, owner, client)
		_, err = e.invoke(t.Context(), "apply_patch", json.RawMessage(`"*** Begin Patch\n*** End Patch"`))
		assertRejectedSettlementFailedOperationally(t, err)
		state, stateErr := store.ExecutionState(t.Context(), owner)
		if stateErr != nil {
			t.Fatal(stateErr)
		}
		if len(state.Processes) != 1 || state.Processes[0].Status != "starting" {
			t.Fatalf("failed intent journaling was converted into a settled tool rejection: %+v", state.Processes)
		}
	})

	t.Run("process settlement", func(t *testing.T) {
		store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
		_, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_process ADD CONSTRAINT test_rejected_process_settlement CHECK (
			status <> 'exited' OR model_session_id IS NULL)`)
		if err != nil {
			t.Fatal(err)
		}
		client := &execfake.Client{}
		client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
			return &executorpb.StartProcessResponse{Status: rejectedExecutionStatus("command rejected")}, nil
		}
		e := newFakeExecutor(t, store, owner, client)
		e.environment = map[string]string{}
		_, err = e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"true"}`))
		assertRejectedSettlementFailedOperationally(t, err)
		state, stateErr := store.ExecutionState(t.Context(), owner)
		if stateErr != nil {
			t.Fatal(stateErr)
		}
		if len(state.Processes) != 1 || state.Processes[0].Status != "starting" {
			t.Fatalf("failed process settlement was converted into a settled tool rejection: %+v", state.Processes)
		}
		storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
	})
}

func assertRejectedSettlementFailedOperationally(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected settlement failure")
	}
	var rejected *transport.Failure
	if errors.As(err, new(*toolcontract.Rejection)) || errors.As(err, &rejected) && rejected.Kind == transport.FailureRejected {
		t.Fatalf("failed rejection settlement was exposed as a recoverable tool rejection: %v", err)
	}
}

func rejectedExecutionStatus(message string) *executorpb.ExecutionStatus {
	return &executorpb.ExecutionStatus{
		Outcome:      executorpb.ExecutionStatus_OUTCOME_REJECTED,
		UpstreamCode: new(int32(-32602)),
		Message:      message,
	}
}

func executionEnvironmentStatusError(t *testing.T, state executorpb.ExecutionEnvironmentFailure_State) error {
	t.Helper()
	response, err := status.New(codes.Unavailable, "execution environment refused the request").WithDetails(&executorpb.ExecutionEnvironmentFailure{
		State: state, Outcome: executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED,
	})
	if err != nil {
		t.Fatal(err)
	}
	return response.Err()
}

func registerRunningModelProcess(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, id string, sessionID int, after uint64, output string) {
	t.Helper()
	if err := store.RegisterModelProcess(t.Context(), owner, id, sessionID, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, id, nil, "running", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, id, after, []byte(output), false, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAbandonedWriteStdinIsARecoverableToolError(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "unknown-remote-process", 77, false); err != nil {
		t.Fatal(err)
	}
	if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("executor disconnected")); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || recovered.Blocked {
		t.Fatalf("automatic recovery after executor disconnect: session=%+v err=%v", recovered, err)
	}
	newOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	sends := 0
	client := &execfake.Client{
		OnWriteProcess: func(context.Context, *executorpb.WriteProcessRequest) (*executorpb.WriteProcessResponse, error) {
			sends++
			return nil, errors.New("abandoned process unexpectedly attempted a write")
		},
		OnReadProcess: func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
			t.Fatal("abandoned process unexpectedly attempted a read")
			return nil, nil
		},
	}
	executor := newFakeExecutor(t, store, newOwner, client)
	result, err := executor.writeStdin(t.Context(), json.RawMessage(`{"session_id":77,"chars":"must not be sent"}`))
	if result != nil || !errors.As(err, new(*toolcontract.Rejection)) || !strings.Contains(err.Error(), "no input was sent") {
		t.Fatalf("write_stdin result=%v error=%v, want a tool error disclosing no input was sent", result, err)
	}
	if sends != 0 {
		t.Fatalf("write_stdin sent %d executor requests for an abandoned handle", sends)
	}
	process, err := store.ProcessByModelSession(t.Context(), newOwner, 77)
	if err != nil || process.Status != "abandoned" {
		t.Fatalf("abandoned process=%+v error=%v", process, err)
	}
}

func TestNotDispatchedJournalEvidenceKeepsLegacyProjection(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	executor := newFakeExecutor(t, store, owner, &execfake.Client{})
	handled := executor.outcomeToolError(t.Context(), &transport.Failure{
		Kind: transport.FailureNotDispatched, Method: transport.MethodInitialize, Cause: errors.New("connection refused"),
	})
	var outcome *ToolOutcomeError
	if !errors.As(handled, &outcome) {
		t.Fatalf("not-dispatched error=%v, want structured tool error", handled)
	}
	evidence := outcome.evidence
	if evidence.GetMethod() != string(transport.MethodInitialize) || evidence.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED ||
		evidence.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED || evidence.AutomaticReplay == nil || evidence.GetAutomaticReplay() ||
		evidence.GetTransportError() != "connection refused" || evidence.GetMessage() != "" || evidence.GetPhase() != "" || evidence.GetObservedOutput() != nil {
		t.Fatalf("not-dispatched evidence=%v", evidence)
	}
}

func TestTransportFailureExposesObservedProcessOutputAndCursor(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "observed-process", 78, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "observed-process", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	output := outputbuffer.New(outputbuffer.MaxBytes)
	output.Append([]byte("stdout before failure\n"))
	cursor := uint64(8)
	failure := &transport.Failure{
		Kind: transport.FailureTransport, Method: transport.MethodProcessRead, Phase: "grpc", IntentID: "read-intent", ProcessID: "observed-process",
		ExecutionSessionID: "retained-executor", AfterSequence: &cursor, Output: output,
		Cause: status.Error(codes.Unavailable, "read reply lost"),
	}
	executor := newFakeExecutor(t, store, owner, &execfake.Client{})
	err := executor.outcomeToolError(t.Context(), failure)
	var rejected *ToolOutcomeError
	if !errors.As(err, &rejected) {
		t.Fatalf("observed read failure=%v, want nested promise rejection", err)
	}
	message := modelFailure(t, rejected.Error())
	if message.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN || message.GetAutomaticReplay() || message.GetMethod() != string(transport.MethodProcessRead) ||
		message.GetIntentId() != "read-intent" || message.GetProcessId() != "observed-process" || message.AfterSeq == nil || *message.AfterSeq != cursor ||
		message.GetObservedOutput().GetText() != "stdout before failure\n" || message.GetObservedOutput().GetTruncated() ||
		!strings.Contains(message.GetMessage(), "read reply lost") || !strings.Contains(message.GetMessage(), "command may still be running") {
		t.Fatalf("observed read rejection=%v", message)
	}
	process, err := store.Process(t.Context(), owner, "observed-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessAbandoned || process.AfterSequence == nil || *process.AfterSequence != cursor ||
		string(process.BufferedOutput) != "stdout before failure\n" {
		t.Fatalf("observed output/cursor were not retained: %+v", process)
	}
	if buffered := rejected.evidence.GetBuffered(); !bytes.Equal(buffered.GetRetained(), output.RetainedBytes()) || buffered.GetOmittedBytes() != 0 {
		t.Fatalf("full output is missing from tool result evidence: %v", rejected.evidence)
	}
}

func TestExecutionFailureEvidencePreservesZeroCursorAndPresentEmptyOutput(t *testing.T) {
	cursor := uint64(0)
	requestOutcome := executorintent.Outcome_OUTCOME_NOT_DISPATCHED
	record := executionFailureRecord{
		message: "stale read", method: transport.MethodProcessRead, intentID: "read-intent",
		processID: "process-1", executionSessionID: "session-1", afterSequence: &cursor,
		remoteOutcome: executorintent.Outcome_OUTCOME_UNKNOWN, requestOutcome: &requestOutcome, automaticReplay: false,
		currentIncarnationUID: "current-incarnation", output: outputbuffer.New(64),
	}
	evidence := record.toolEvidence()
	if evidence.AfterSeq == nil || *evidence.AfterSeq != 0 || evidence.Buffered == nil || len(evidence.GetBuffered().GetRetained()) != 0 ||
		evidence.GetObservedOutput() != nil {
		t.Fatalf("typed evidence lost zero cursor or present empty buffer, or fabricated observed output: %v", evidence)
	}
	if journalEvidence := record.intentEvidence(); journalEvidence.GetMessage() != "" {
		t.Fatalf("journal evidence should not repeat the model error text: %v", journalEvidence)
	}

	message, err := executionFailureMessage(record)
	if err != nil {
		t.Fatal(err)
	}
	failure := modelFailure(t, message)
	if failure.AfterSeq == nil || *failure.AfterSeq != 0 || failure.GetCurrentIncarnationUid() != "current-incarnation" ||
		failure.GetRequestOutcome() != executorintent.Outcome_OUTCOME_NOT_DISPATCHED || failure.GetObservedOutput() != nil {
		t.Fatalf("JS-facing typed failure lost cursor/outcome or fabricated output: %v", failure)
	}
}

func TestStoreBindingsJournalFencesStaleOwner(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	var workspacePrepared atomic.Bool
	frame := transport.NativeFrame{
		OperationID: "fake-active-notification", ExecutionSession: "fake-execution-session",
		Direction: "notification", Payload: []byte("fake native notification"),
	}
	if err := (&storeBindings{store: store, owner: owner, workspacePrepared: &workspacePrepared}).RecordExecutorNativeFrame(t.Context(), frame); err != nil {
		t.Fatalf("active owner could not journal native notification: %v", err)
	}
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(t.Context(), session.ConversationID, time.Minute); err != nil {
		t.Fatal(err)
	}
	var lost *sessionstore.LostOwnershipError
	frame.OperationID = "fake-stale-notification"
	if err := (&storeBindings{store: store, owner: owner, workspacePrepared: &workspacePrepared}).RecordExecutorNativeFrame(t.Context(), frame); !errors.As(err, &lost) {
		t.Fatalf("stale journal error=%v, want owner fence", err)
	}
	events, err := store.Events(t.Context(), session.ID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	active, stale := 0, 0
	for _, entry := range events {
		boundary := entry.GetEvent().GetBoundaryRecord()
		if boundary == nil || boundary.GetBoundary() != "executor" {
			continue
		}
		switch boundary.GetCorrelationId() {
		case "fake-active-notification":
			active++
		case "fake-stale-notification":
			stale++
		}
	}
	if active != 1 || stale != 0 {
		t.Fatalf("native notification journal active=%d stale=%d, want one durable active frame and no stale frame", active, stale)
	}
}

func TestObservedProcessFailureMarksBothOutputTruncationLayers(t *testing.T) {
	output := outputbuffer.New(16 * 1024)
	output.Append(bytes.Repeat([]byte("a"), 32*1024))
	cursor := uint64(12)
	message, err := executionFailureMessage(executionFailureRecord{
		message: "Output interrupted. The command may still be running.",
		method:  transport.MethodProcessRead, phase: "grpc", intentID: "read-intent", processID: "observed-process",
		afterSequence: &cursor, output: output,
	})
	if err != nil {
		t.Fatal(err)
	}
	view := modelFailure(t, message).GetObservedOutput()
	if view == nil {
		t.Fatal("failure omitted observed process output")
	}
	if !view.Truncated || view.RetainedBytes != 16*1024 || view.OmittedBytes != 16*1024 ||
		view.DisplayOmittedBytes != 8*1024 || view.ShownHeadBytes != 4*1024 || view.ShownTailBytes != 4*1024 ||
		!strings.Contains(view.Text, "8192 retained bytes not shown; 16384 earlier bytes omitted") {
		t.Fatalf("truncation metadata=%v", view)
	}
	evidence := executionFailureRecord{
		method: transport.MethodProcessRead, phase: "grpc", intentID: "read-intent", processID: "observed-process",
		afterSequence: &cursor, output: output,
	}.intentEvidence()
	if buffered := evidence.GetBuffered(); !bytes.Equal(buffered.GetRetained(), output.RetainedBytes()) || buffered.GetOmittedBytes() != 16*1024 {
		t.Fatalf("truncated output cannot be retrieved exactly from evidence: %v", evidence)
	}
}

func TestExecutorDrainsOutputThatArrivesAfterExit(t *testing.T) {
	const (
		setupOperation     = "setup"
		commandOperation   = "command"
		reconcileOperation = "reconcile"
	)
	for _, operation := range []string{setupOperation, commandOperation, reconcileOperation} {
		t.Run(operation, func(t *testing.T) {
			store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
			reads := 0
			client := &execfake.Client{}
			var e *Executor
			client.OnStartProcess = func(_ context.Context, request *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
				return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: request.ProcessId}, nil
			}
			client.OnReadProcess = func(_ context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
				if reads == 0 && request.AfterSeq != nil || reads > 0 && (request.AfterSeq == nil || *request.AfterSeq != uint64(reads)) {
					t.Fatalf("read %d cursor=%v", reads, request.AfterSeq)
				}
				page := &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Chunks: []*executorpb.ExecutionOutputChunk{}, Exited: true, ExitCode: new(int32(23)), NextSeq: uint64(reads + 2)}
				switch reads {
				case 0: // Exit arrived before stdout readers published their final bytes.
					if operation != reconcileOperation {
						// A notification can arrive while the read response is in flight.
						e.signalProcessChange()
					}
				case 1:
					page.Chunks = []*executorpb.ExecutionOutputChunk{{Seq: 2, Stream: "stdout", Data: []byte("late stdout\n")}}
					page.Closed = true
				case 2:
					page.Closed = true
				default:
					t.Fatal("read after terminal empty page")
				}
				reads++
				return page, nil
			}
			e = newFakeExecutor(t, store, owner, client)
			var output string
			var code int
			var err error
			if operation == setupOperation {
				code, err = e.Setup(t.Context(), "printf 'late stdout\\n'; exit 23", func(stream string, value []byte) error {
					if stream != "stdout" {
						t.Fatalf("unexpected stream %s", stream)
					}
					output += string(value)
					return nil
				})
			} else {
				if err := store.RegisterProcess(t.Context(), owner, "late-output", false); err != nil {
					t.Fatal(err)
				}
				if err := store.ProcessResult(t.Context(), owner, "late-output", nil, "running", nil, false); err != nil {
					t.Fatal(err)
				}
				if operation == reconcileOperation {
					for range 3 {
						if _, err := e.ReconcileProcesses(t.Context(), time.Second); err != nil {
							t.Fatal(err)
						}
					}
				}
				observed, readErr := e.readProcess(t.Context(), "late-output", 1000)
				err = readErr
				if err == nil {
					output, code = string(observed.output.RetainedBytes()), *observed.exitCode
				}
			}
			if err != nil || code != 23 || output != "late stdout\n" || reads != 3 {
				t.Fatalf("exit=%d output=%q reads=%d error=%v", code, output, reads, err)
			}
		})
	}
}

func TestExitedOpenProcessYieldsAndRetainsLateOutput(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	const processID = "exited-open"
	const modelID = 4242
	if err := store.RegisterModelProcess(t.Context(), owner, processID, modelID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, processID, nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}

	var late atomic.Bool
	var reads, writes atomic.Int32
	responses := make(chan *executorpb.OpenSessionResponse, 1)
	client := &execfake.Client{OnOpenSession: func(ctx context.Context, _ *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		responses <- &executorpb.OpenSessionResponse{Status: execfake.CompletedStatus(), ExecutionSessionId: "retained-executor", Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"}}
		return &execfake.NotificationStream{Ctx: ctx, Responses: responses}, nil
	}}
	client.OnReadProcess = func(_ context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads.Add(1)
		page := &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Exited: true, ExitCode: new(int32(0)), NextSeq: 2}
		if late.Load() {
			page.Closed = true
			page.NextSeq = 4
			if request.AfterSeq != nil && *request.AfterSeq == 1 {
				page.Chunks = []*executorpb.ExecutionOutputChunk{{Seq: 2, Stream: "stdout", Data: []byte("late output")}}
			}
		}
		return page, nil
	}
	client.OnWriteProcess = func(context.Context, *executorpb.WriteProcessRequest) (*executorpb.WriteProcessResponse, error) {
		writes.Add(1)
		return &executorpb.WriteProcessResponse{Status: execfake.CompletedStatus(), WriteStatus: "accepted"}, nil
	}
	e := newFakeExecutor(t, store, owner, client)

	observed, err := e.readProcess(t.Context(), processID, 30)
	if err != nil {
		t.Fatal(err)
	}
	result := observed.unifiedExecResult(new(modelID), nil, "chunk")
	if result.ExitCode == nil || *result.ExitCode != 0 || result.SessionID == nil || *result.SessionID != modelID {
		t.Fatalf("exited but open result=%+v, want exit code and an output handle", result)
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("empty exited process read %d times before the yield, want one", got)
	}
	for range 2 {
		progressed, err := e.ReconcileProcesses(t.Context(), time.Second)
		if err != nil || progressed {
			t.Fatalf("unchanged exited process progressed=%v err=%v", progressed, err)
		}
	}
	if _, err := e.writeStdin(t.Context(), json.RawMessage(`{"session_id":4242,"chars":"must not be sent","yield_time_ms":1}`)); err != nil {
		t.Fatal(err)
	}
	if writes.Load() != 0 {
		t.Fatal("sent input after the process exited")
	}

	changed := e.ProcessChanges()
	late.Store(true)
	responses <- &executorpb.OpenSessionResponse{ExecutionSessionId: "retained-executor", NativeFrames: []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: []byte(`{"method":"process/output","params":{"processId":"exited-open","seq":2}}`)}}}
	channeltest.ClosedWithin(t, time.Second, changed, "process reconciliation wake")
	for range 2 {
		progressed, err := e.ReconcileProcesses(t.Context(), time.Second)
		if err != nil || !progressed {
			t.Fatalf("late output reconciliation progressed=%v err=%v", progressed, err)
		}
	}
	retained, err := e.writeStdin(t.Context(), json.RawMessage(`{"session_id":4242,"yield_time_ms":1}`))
	if err != nil || retained.Output != "late output" || retained.ExitCode == nil || *retained.ExitCode != 0 || retained.SessionID != nil {
		t.Fatalf("retained late output=%+v err=%v", retained, err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestCompletedReadIsJournaledAfterCallerCancellation(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	ctx, cancel := context.WithCancel(t.Context())
	client := &execfake.Client{}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		cancel()
		return &executorpb.ReadProcessResponse{
			Status:       execfake.CompletedStatus(),
			NativeFrames: []*executorpb.ExecutionNativeFrame{{Direction: "response", Payload: []byte(`{"result":{}}`)}},
		}, nil
	}
	e := newFakeExecutor(t, store, owner, client)
	operation, err := e.transport.Read(ctx, &executorpb.ReadProcessRequest{ProcessId: "known-result", MaxBytes: 65536}, transport.ReadOptions{})
	if err != nil || operation.Outcome != executorintent.Outcome_OUTCOME_COMPLETED {
		t.Fatalf("completed read lost to caller cancellation: %v", err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
	if read := storetest.OneExecutorIntent(t, store, owner.ConversationID, func(r *executorintent.Request) bool { return r.GetReadProcess() != nil }); read.Result.GetOutcome() != executorintent.Outcome_OUTCOME_COMPLETED {
		t.Fatalf("read intent=%v, want completed", read)
	}
	session, err := store.GetSessionForConversation(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(t.Context(), session.ID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var responseFrames int
	encodedFrame := base64.StdEncoding.EncodeToString([]byte(`{"result":{}}`))
	for _, entry := range events {
		boundary := entry.GetEvent().GetBoundaryRecord()
		if boundary != nil && boundary.GetBoundary() == "executor" && boundary.GetDirection() == "response" && bytes.Contains(boundary.GetPayload(), []byte(encodedFrame)) {
			responseFrames++
		}
	}
	if responseFrames != 1 {
		t.Fatalf("durable native response frames=%d, want one", responseFrames)
	}
}

func TestExecutorReplacesDefinitivelyLostSessionWithoutReplayingCurrentOperation(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterProcess(t.Context(), owner, "old-process", false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "old-process", nil, "running", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "old-process", 5, []byte("observed output"), false, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, "live-cell", "live"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterModelProcess(t.Context(), owner, "drained-process", 99, false); err != nil {
		t.Fatal(err)
	}
	exitCode := 0
	if err := store.RetainProcessOutput(t.Context(), owner, "drained-process", 8, []byte("final buffered output"), true, &exitCode); err != nil {
		t.Fatal(err)
	}

	client := &execfake.Client{}
	var resumes []*executorpb.OpenSessionRequest
	starts := 0
	var startedWithSession string
	client.OnOpenSession = func(ctx context.Context, request *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		resumes = append(resumes, proto.CloneOf(request))
		if len(resumes) == 1 {
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{Status: &executorpb.ExecutionStatus{
				Outcome: executorpb.ExecutionStatus_OUTCOME_REJECTED, UpstreamCode: new(int32(-32600)), Message: "unknown session id retained-executor",
			}}}, nil
		}
		if request.ResumeSessionId != nil {
			t.Fatalf("fresh session request resumed %q", *request.ResumeSessionId)
		}
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), ExecutionSessionId: "fresh-executor",
			Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
		}}, nil
	}
	client.OnStartProcess = func(_ context.Context, request *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		startedWithSession = request.ExecutionSessionId
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: request.ProcessId}, nil
	}
	reads := 0
	client.OnReadProcess = func(_ context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		if request.ProcessId == "old-process" || request.ProcessId == "drained-process" {
			t.Fatalf("retired process %q reached the fresh executor", request.ProcessId)
		}
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Chunks: []*executorpb.ExecutionOutputChunk{}, Exited: true, Closed: true, ExitCode: new(int32(0))}, nil
	}
	e := newFakeExecutor(t, store, owner, client)
	e.environment = map[string]string{}
	_, err := e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo must not run","yield_time_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "fresh session was opened") || !strings.Contains(err.Error(), "not dispatched") {
		t.Fatalf("first model-facing operation error=%v, want visible not-dispatched session-loss error", err)
	}
	if starts != 0 || reads != 0 || len(resumes) != 2 || resumes[0].GetResumeSessionId() != "retained-executor" || resumes[1].ResumeSessionId != nil {
		t.Fatalf("session recovery unexpectedly replayed work: starts=%d reads=%d resumes=%+v", starts, reads, resumes)
	}
	if _, err := e.invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"true","yield_time_ms":0}`)); err != nil {
		t.Fatal(err)
	}
	if starts != 1 || reads != 1 || startedWithSession != "fresh-executor" {
		t.Fatalf("subsequent operation did not use the fresh session: starts=%d reads=%d session=%q", starts, reads, startedWithSession)
	}
	buffered, err := e.writeStdin(t.Context(), json.RawMessage(`{"session_id":99,"chars":""}`))
	if err != nil || buffered.Output != "final buffered output" || buffered.ExitCode == nil || *buffered.ExitCode != 0 {
		t.Fatalf("drained output was not served locally after session loss: result=%+v error=%v", buffered, err)
	}
	process, err := store.Process(t.Context(), owner, "old-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != "abandoned" || process.AfterSequence == nil || *process.AfterSequence != 5 || string(process.BufferedOutput) != "observed output" {
		t.Fatalf("old process evidence was not retained: %+v", process)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Processes) != 0 || len(state.Cells) != 1 || state.Cells[0].ID != "live-cell" {
		t.Fatalf("executor loss did not retire only executor handles: %+v", state)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "fresh-executor" {
		t.Fatalf("stored executor session=%v, want fresh-executor", conversation.ExecutorSession)
	}
	contextJSON, err := json.Marshal(conversation.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contextJSON), "retained exec-server session was definitively lost") || !strings.Contains(string(contextJSON), "no mutation was replayed") {
		t.Fatalf("model-visible loss notice missing: %s", contextJSON)
	}
	if err := e.close(); err != nil {
		t.Fatal(err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestReconcileProcessWaitsForSameSessionAcrossGatewayOutage(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	if err := store.RegisterProcess(t.Context(), owner, "running-process", false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "running-process", nil, "running", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "running-process", 5, []byte("before "), false, nil); err != nil {
		t.Fatal(err)
	}
	client := &execfake.Client{}
	var reads []*executorpb.ReadProcessRequest
	client.OnReadProcess = func(_ context.Context, r *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads = append(reads, proto.CloneOf(r))
		if len(reads) == 1 {
			return nil, status.Error(codes.Unavailable, "Gateway went away after read dispatch")
		}
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Chunks: []*executorpb.ExecutionOutputChunk{{Seq: 6, Stream: "stdout", Data: []byte("after")}}, NextSeq: 7}, nil
	}
	gatewayUnavailable := make(chan struct{})
	controlRouteUnavailable := make(chan struct{})
	restored := make(chan struct{})
	var resumes []*executorpb.OpenSessionRequest
	var starts atomic.Int32
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts.Add(1)
		return nil, errors.New("retained-session recovery must not start a process")
	}
	routeUnavailableError := executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		resumes = append(resumes, proto.CloneOf(r))
		if len(resumes) == 1 {
			close(gatewayUnavailable)
			return nil, status.Error(codes.Unavailable, "Gateway unavailable")
		}
		if len(resumes) == 2 {
			close(controlRouteUnavailable)
			return nil, routeUnavailableError
		}
		select {
		case <-restored:
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "retained-executor"}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	reconnectTimeout := 2 * time.Second
	e := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{
		samplerSessionID: request.SessionId, environmentUID: request.GetExecutor().GetTarget().GetUid(), scope: &executorpb.ExecutionScope{ExpectedIncarnationUid: "original"},
		rpcTimeout: 30 * time.Millisecond, reconnectTimeout: reconnectTimeout,
	})
	establishFakeExecutorSession(t, e, client)
	result := make(chan error, 1)
	go func() {
		_, err := e.ReconcileProcesses(t.Context(), 30*time.Millisecond)
		result <- err
	}()
	<-gatewayUnavailable
	channeltest.ClosedWithin(t, reconnectTimeout, controlRouteUnavailable, "retry after control-route refusal")
	process, err := store.Process(t.Context(), owner, "running-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessRunning || process.AfterSequence == nil || *process.AfterSequence != 5 || string(process.BufferedOutput) != "before " {
		t.Fatalf("transient outage abandoned or advanced the process: %+v", process)
	}
	close(restored)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if len(reads) != 2 || !proto.Equal(reads[0], reads[1]) || reads[0].RequestId == "" {
		t.Fatalf("read intent or cursor changed across reconnect: %+v", reads)
	}
	if len(resumes) != 3 {
		t.Fatalf("expected generic and structured resume refusals followed by one resume: %+v", resumes)
	}
	for _, resume := range resumes {
		if resume.GetResumeSessionId() != "retained-executor" || resume.Scope.GetExpectedIncarnationUid() != "original" || resume.GetEnvironmentUid() != "environment-uid" {
			t.Fatalf("resume changed native session or identity: %+v", resume)
		}
	}
	process, err = store.Process(t.Context(), owner, "running-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessRunning || process.AfterSequence == nil || *process.AfterSequence != 6 || string(process.BufferedOutput) != "before after" {
		t.Fatalf("reconnected read lost output or handle: %+v", process)
	}
	if starts.Load() != 0 {
		t.Fatalf("Gateway recovery replayed process/start %d times", starts.Load())
	}
	if err := e.close(); err != nil {
		t.Fatal(err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestProcessReadsKeepShortPerAttemptDeadlines(t *testing.T) {
	for _, tc := range []struct {
		name           string
		attemptTimeout time.Duration
		read           func(*Executor) error
	}{
		{"foreground", 5 * time.Second, func(e *Executor) error {
			_, err := e.readProcess(t.Context(), "running-process", 0)
			return err
		}},
		{"reconciliation", 50 * time.Millisecond, func(e *Executor) error {
			_, err := e.ReconcileProcesses(t.Context(), 50*time.Millisecond)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
			if err := store.RegisterProcess(t.Context(), owner, "running-process", false); err != nil {
				t.Fatal(err)
			}
			if err := store.ProcessResult(t.Context(), owner, "running-process", nil, "running", nil, false); err != nil {
				t.Fatal(err)
			}
			reads := 0
			client := &execfake.Client{OnReadProcess: func(ctx context.Context, _ *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
				reads++
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > tc.attemptTimeout+time.Second {
					t.Fatalf("read RPC lost its short page deadline: deadline=%v, expected within %s", deadline, tc.attemptTimeout)
				}
				return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus()}, nil
			}}
			e := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{rpcTimeout: 30 * time.Second})
			if err := tc.read(e); err != nil {
				t.Fatal(err)
			}
			if reads != 1 {
				t.Fatalf("unexpected read count: %d", reads)
			}
			storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
		})
	}
}

func TestReadReportsDefinitiveSessionLossAfterGatewayReturns(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterProcess(t.Context(), owner, "old-process", false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "old-process", nil, "running", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "old-process", 5, []byte("already observed"), false, nil); err != nil {
		t.Fatal(err)
	}
	client := &execfake.Client{}
	reads, opens := 0, 0
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		return nil, status.Error(codes.Unavailable, "Gateway lost read reply")
	}
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		opens++
		switch opens {
		case 1:
			if r.GetResumeSessionId() != "retained-executor" {
				t.Fatalf("first resume changed native ID: %+v", r)
			}
			return nil, status.Error(codes.Unavailable, "Gateway unavailable")
		case 2:
			if r.GetResumeSessionId() != "retained-executor" {
				t.Fatalf("second resume changed native ID: %+v", r)
			}
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{Status: &executorpb.ExecutionStatus{
				Outcome: executorpb.ExecutionStatus_OUTCOME_REJECTED, UpstreamCode: new(int32(-32600)), Message: "unknown session id retained-executor",
			}}}, nil
		default:
			if r.ResumeSessionId != nil {
				t.Fatalf("fresh open tried the lost native ID: %+v", r)
			}
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{Status: execfake.CompletedStatus(), ExecutionSessionId: "fresh-executor"}}, nil
		}
	}
	e := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{
		rpcTimeout: 30 * time.Millisecond, reconnectTimeout: 2 * time.Second,
	})
	establishFakeExecutorSession(t, e, client)
	_, err := e.ReconcileProcesses(t.Context(), 30*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if opens != 3 || reads != 1 {
		t.Fatalf("loss recovery replayed the read or skipped fresh binding: opens=%d reads=%d", opens, reads)
	}
	process, err := store.Process(t.Context(), owner, "old-process")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessAbandoned || process.AfterSequence == nil || *process.AfterSequence != 5 || string(process.BufferedOutput) != "already observed" {
		t.Fatalf("loss recovery discarded process evidence: %+v", process)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "fresh-executor" {
		t.Fatalf("definitive loss did not bind fresh session: %+v", conversation.ExecutorSession)
	}
	transcript, err := json.Marshal(conversation.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(transcript), "retained exec-server session was definitively lost") != 1 {
		t.Fatalf("model did not receive one truthful loss notice: %s", transcript)
	}
	if err := e.close(); err != nil {
		t.Fatal(err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

func TestReconcileRetainsFinalOutputWhenStreamClosesWithoutExit(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	registerRunningModelProcess(t, store, owner, "lost", 1200, 7, "before ")
	client := &execfake.Client{}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		return &executorpb.ReadProcessResponse{
			Status:  execfake.CompletedStatus(),
			Chunks:  []*executorpb.ExecutionOutputChunk{{Seq: 8, Stream: "stdout", Data: []byte("close")}},
			NextSeq: 9,
			Closed:  true,
		}, nil
	}
	e := newFakeExecutor(t, store, owner, client)
	if progressed, err := e.ReconcileProcesses(t.Context(), time.Second); err != nil || !progressed {
		t.Fatalf("progressed=%t error=%v", progressed, err)
	}
	process, err := store.Process(t.Context(), owner, "lost")
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != "abandoned" || process.ExitCode != nil || process.AfterSequence == nil ||
		*process.AfterSequence != 8 || string(process.BufferedOutput) != "before close" {
		t.Fatalf("process lost output or claimed a confirmed exit: %+v", process)
	}
}

func TestReconcileAbandonsProcessesAfterTransportLoss(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	for _, id := range []string{"live-process-1", "live-process-2"} {
		if err := store.RegisterProcess(t.Context(), owner, id, false); err != nil {
			t.Fatal(err)
		}
		if err := store.ProcessResult(t.Context(), owner, id, nil, "running", nil, false); err != nil {
			t.Fatal(err)
		}
		if err := store.RetainProcessOutput(t.Context(), owner, id, 4, []byte("already observed"), false, nil); err != nil {
			t.Fatal(err)
		}
	}
	client := &execfake.Client{}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		return nil, status.Error(codes.Unavailable, "executor transport failed")
	}
	client.OnOpenSession = func(context.Context, *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		return nil, status.Error(codes.Unavailable, "session resume failed")
	}
	// Each resume handshake gets max(100 ms, reconnectTimeout/4) (transport/session.go). With a
	// 150 ms budget that is the 100 ms floor, which a loaded CI executor can miss even against this
	// instant fake: the handshake then ends with an unknown outcome instead of transport loss. One
	// second gives each attempt 250 ms and still exhausts the budget on refused resumes alone.
	e := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{reconnectTimeout: time.Second})
	establishFakeExecutorSession(t, e, client)
	for range 2 {
		progressed, err := e.ReconcileProcesses(t.Context(), time.Second)
		if err != nil || !progressed {
			t.Fatalf("progressed=%t error=%v", progressed, err)
		}
	}
	for _, id := range []string{"live-process-1", "live-process-2"} {
		process, err := store.Process(t.Context(), owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if process.Status != "abandoned" || process.AfterSequence == nil || *process.AfterSequence != 4 || string(process.BufferedOutput) != "already observed" {
			t.Fatalf("abandoned process lost evidence: %+v", process)
		}
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Processes) != 0 {
		t.Fatalf("abandoned process remains scheduled: %+v", state.Processes)
	}
	reads := 0
	for _, intent := range storetest.ExecutorIntents(t, store, owner.ConversationID) {
		if intent.Request.GetReadProcess() == nil {
			continue
		}
		reads++
		if intent.Result.GetOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN {
			t.Fatalf("transport-lost read intent=%v, want unknown outcome", intent)
		}
	}
	if reads == 0 {
		t.Fatal("transport-lost reads left no intent")
	}
}

func TestEffectJournalWaitsForConversationLock(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{}
	e := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{rpcTimeout: 30 * time.Second, effectJournalTimeout: 30 * time.Second})
	if _, err := e.transport.EnsureSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	tx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	blocker := postgres.BackendPID(t, t.Context(), tx)
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		if _, err := tx.ExecContext(t.Context(), "SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE", owner.ConversationID); err != nil {
			return nil, err
		}
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	type read struct {
		operation transport.Operation[*executorpb.ReadProcessResponse]
		err       error
	}
	done := make(chan read, 1)
	go func() {
		operation, err := e.transport.Read(t.Context(), &executorpb.ReadProcessRequest{ProcessId: "test-process", MaxBytes: 1024}, transport.ReadOptions{})
		done <- read{operation, err}
	}()
	// Release the lock only once the outcome's journal write waits on it.
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		var blocked bool
		if err := store.DB().QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='sampler.finish_nested' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		return blocked, "the read's journal write did not wait on the conversation lock"
	})
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.err != nil || result.operation.Outcome != executorintent.Outcome_OUTCOME_COMPLETED {
		t.Fatalf("read after lock release = %+v, %v; want completed", result.operation, result.err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
}

type fakeExecutorConfig struct {
	samplerSessionID     string
	environmentUID       string
	scope                *executorpb.ExecutionScope
	rpcTimeout           time.Duration
	effectJournalTimeout time.Duration
	initializeTimeout    time.Duration
	reconnectTimeout     time.Duration
}

func newFakeExecutor(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, client *execfake.Client, configs ...fakeExecutorConfig) *Executor {
	t.Helper()
	if client.OnOpenSession == nil {
		client.OnOpenSession = func(ctx context.Context, request *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
			sessionID := request.GetResumeSessionId()
			if sessionID == "" {
				sessionID = "retained-executor"
			}
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
				Status: execfake.CompletedStatus(), IncarnationUid: request.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: sessionID,
				Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
			}}, nil
		}
	}
	var config fakeExecutorConfig
	if len(configs) != 0 {
		config = configs[0]
	}
	if config.scope == nil {
		config.scope = &executorpb.ExecutionScope{IdentityUid: new("test-identity")}
	}
	if config.initializeTimeout == 0 {
		config.initializeTimeout = time.Minute
	}
	if config.reconnectTimeout == 0 {
		config.reconnectTimeout = 2 * time.Minute
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	needsRemote := false
	for _, process := range state.Processes {
		if process.Status != executionstate.ProcessExited && process.Status != executionstate.ProcessExitedUnread && process.Status != executionstate.ProcessAbandoned {
			needsRemote = true
			break
		}
	}
	initialSessionID := ""
	if needsRemote {
		conversation, err := store.Read(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		if conversation.ExecutorSession != nil {
			initialSessionID = *conversation.ExecutorSession
		}
	}
	processChanges := &processChangeBroadcaster{}
	executor := &Executor{
		budgets: storetest.Settings().Tools(),
		inherit: "none",
		store:   store, owner: owner, cwd: "/tmp", processLocks: map[string]*sync.Mutex{}, processChanges: processChanges,
	}
	executor.workspacePrepared.Store(true)
	bindings := &storeBindings{store: store, owner: owner, workspacePrepared: &executor.workspacePrepared}
	executor.transport = transport.New(transport.Config{
		Client: client, Journal: bindings, Bindings: bindings, ProcessChanges: processChanges,
		SamplerSessionID: config.samplerSessionID, EnvironmentUID: config.environmentUID, Scope: config.scope, Lifetime: t.Context(), InitialSessionID: initialSessionID,
		RPCTimeout: config.rpcTimeout, InitializeTimeout: config.initializeTimeout, ReconnectTimeout: config.reconnectTimeout,
		EffectJournalTimeout: config.effectJournalTimeout,
	})
	t.Cleanup(func() { _ = executor.close() })
	return executor
}

// Establish the live session before a test simulates losing its read reply.
func establishFakeExecutorSession(t *testing.T, e *Executor, client *execfake.Client) {
	t.Helper()
	recoverSession := client.OnOpenSession
	client.OnOpenSession = func(ctx context.Context, request *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), IncarnationUid: request.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: request.GetResumeSessionId(),
		}}, nil
	}
	_, err := operationValue(e.transport.EnsureSession(t.Context()))
	client.OnOpenSession = recoverSession
	if err != nil {
		t.Fatal(err)
	}
}

func TestRetainedTerminalOutputCanBeConsumedAfterTakeover(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "retained", 4242, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "retained", 7, []byte("retained-output"), true, new(0)); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	successor, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), successor, "retained", nil, "running", nil, false); !errors.As(err, new(*sessionstore.LostOwnershipError)) {
		t.Fatalf("successor changed old remote process state: %v", err)
	}
	executor := &Executor{budgets: storetest.Settings().Tools(), store: store, owner: successor, processLocks: map[string]*sync.Mutex{}, processChanges: &processChangeBroadcaster{}}
	invoked, err := executor.invoke(t.Context(), "write_stdin", json.RawMessage(`{"session_id":4242}`))
	result, _ := invoked.(*unifiedExecResult)
	if err != nil || result == nil || result.Output != "retained-output" || result.ExitCode == nil || *result.ExitCode != 0 || result.SessionID != nil {
		t.Fatalf("retained process result=%v err=%v", result, err)
	}
	process, err := store.Process(t.Context(), successor, "retained")
	if err != nil || process.Status != "exited" || len(process.BufferedOutput) != 0 {
		t.Fatalf("consumed process=%+v err=%v", process, err)
	}
}

func TestViewImageGrowthBudget(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	client := &execfake.Client{OnReadFile: func(_ context.Context, r *executorpb.ReadFileRequest) (*executorpb.ReadFileResponse, error) {
		return &executorpb.ReadFileResponse{Status: execfake.CompletedStatus(), Data: []byte("ab"), Eof: r.Offset != 0}, nil
	}}
	executor := newFakeExecutor(t, store, owner, client)
	executor.budgets.ViewImageBytes = 3
	if data, err := executor.readFile(t.Context(), "/image"); data != nil || !errors.As(err, new(*toolcontract.Rejection)) || !strings.Contains(err.Error(), "3 bytes") {
		t.Fatalf("growing image: %q, %v", data, err)
	}
	executor.budgets.ViewImageBytes = 4
	if data, err := executor.readFile(t.Context(), "/image"); string(data) != "abab" || err != nil {
		t.Fatalf("at limit: %q, %v", data, err)
	}
}

func TestConfiguredYieldHonorsCancellation(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var called atomic.Bool
	client := &execfake.Client{OnReadProcess: func(_ context.Context, r *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		called.Store(true)
		if r.WaitMs > 625 {
			t.Errorf("read wait %d exceeds configured yield", r.WaitMs)
		}
		cancel()
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus()}, nil
	}}
	executor := newFakeExecutor(t, store, owner, client)
	executor.environment = map[string]string{}
	executor.budgets.ForegroundYieldMS = 625
	_, err := executor.invoke(ctx, "exec_command", json.RawMessage(`{"cmd":"sleep 100","yield_time_ms":99999}`))
	if !called.Load() || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled yield: %v", err)
	}
}

func TestTargetedCommandsUseIndependentEnvironments(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	ctx := t.Context()
	client := &execfake.Client{}
	opens := map[string]int{}
	starts := map[string]string{}
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		uid := r.GetEnvironmentUid()
		opens[uid]++
		switch uid {
		case "test-stopped":
			return nil, executionEnvironmentStatusError(t, executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED)
		case "test-foreign":
			return nil, status.Error(codes.PermissionDenied, "not bound")
		}
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), ExecutionSessionId: "native-" + uid, IncarnationUid: "inc-" + uid,
			Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"}, WorkspaceRoot: "/workspace/" + uid,
		}}, nil
	}
	client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		uid := r.GetEnvironmentUid()
		if r.GetExecutionSessionId() != "native-"+uid || r.GetScope().GetExpectedIncarnationUid() != "inc-"+uid || starts[uid] != "" {
			t.Fatalf("unexpected start: %+v", r)
		}
		starts[uid] = r.GetCwd()
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
	}
	e := newFakeExecutor(t, store, owner, client)
	e.environment = map[string]string{}
	e.targets = &targets{byUID: make(map[string]*Executor), config: transport.Config{
		Client: client, Scope: &executorpb.ExecutionScope{}, ProcessChanges: e.processChanges, Lifetime: ctx,
		RPCTimeout: time.Minute, InitializeTimeout: time.Minute, ReconnectTimeout: time.Minute, CleanupTimeout: time.Minute,
	}}
	run := func(args string) (any, error) { return e.Invoke(ctx, "exec_command", json.RawMessage(args)) }
	if _, err := run(`{"cmd":"pwd"}`); !errors.As(err, new(*toolcontract.Rejection)) || len(opens) != 0 {
		t.Fatalf("missing UID: %v opens=%v", err, opens)
	}
	a, err := run(`{"cmd":"pwd","environment_uid":"test-a","yield_time_ms":0}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(`{"cmd":"pwd","environment_uid":"test-stopped"}`); err == nil || !strings.Contains(err.Error(), "STATE_SUSPENDED") {
		t.Fatalf("suspended: %v", err)
	}
	if _, err := run(`{"cmd":"pwd","environment_uid":"test-foreign"}`); err == nil {
		t.Fatal("foreign Environment accepted")
	}
	if _, err := run(`{"cmd":"pwd","environment_uid":"test-b","workdir":"/custom","yield_time_ms":0}`); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts["test-a"] != "file:///workspace/test-a" || starts["test-b"] != "file:///custom" || opens["test-stopped"] != 1 || opens["test-foreign"] != 1 {
		t.Fatalf("opens=%v starts=%v", opens, starts)
	}
	input, err := json.Marshal(map[string]any{"environment_uid": "test-b", "session_id": a.(*unifiedExecResult).SessionID, "chars": "wrong target"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Invoke(ctx, "write_stdin", input); !errors.As(err, new(*toolcontract.Rejection)) || !strings.Contains(err.Error(), "Unknown process") {
		t.Fatalf("wrong-target stdin: %v", err)
	}
}
