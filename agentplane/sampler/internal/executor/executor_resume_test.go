package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	execfake "github.com/agentydragon/ducktape/agentplane/testing/executor"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestExecutorContinuesAfterSameEnvironmentResumes(t *testing.T) {
	for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleAnthropicMessages} {
		for _, retained := range []bool{false, true} {
			name := string(api) + "/first-open"
			if retained {
				name = string(api) + "/retained-session"
			}
			t.Run(name, func(t *testing.T) {
				store, owner, request := resumedExecutorStore(t, api)
				if retained {
					if err := store.SetExecutorSession(t.Context(), owner, "old-executor", nil); err != nil {
						t.Fatal(err)
					}
					if err := store.RegisterModelProcess(t.Context(), owner, "old-process", 1234, false); err != nil {
						t.Fatal(err)
					}
					if err := store.RetainProcessOutput(t.Context(), owner, "old-process", 5, []byte("previous output"), false, nil); err != nil {
						t.Fatal(err)
					}
				}
				if err := store.CellResult(t.Context(), owner, "central-js-cell", "live"); err != nil {
					t.Fatal(err)
				}
				client := &execfake.Client{}
				opens, commands := 0, 0
				client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
					opens++
					if opens == 1 {
						return nil, changedIncarnationStatus(t, "environment-uid", "replacement").Err()
					}
					if r.Scope.ExpectedIncarnationUid != "replacement" || r.ResumeSessionId != nil {
						t.Fatalf("fresh open used stale identity: %+v", r)
					}
					stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
					if err != nil {
						t.Fatal(err)
					}
					bound := &sessionconfig.Configuration{}
					if err := proto.Unmarshal(stored.Configuration, bound); err != nil {
						t.Fatal(err)
					}
					if bound.ExpectedIncarnationUid != "replacement" {
						t.Fatal("fresh open preceded durable rebind")
					}
					return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "replacement-executor", Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"}}}, nil
				}
				client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
					if r.Scope.ExpectedIncarnationUid != "replacement" || r.ExecutionSessionId != "replacement-executor" {
						t.Fatalf("command used stale identity: %+v", r)
					}
					for _, arg := range r.Argv {
						if arg == "echo resumed" {
							commands++
						}
					}
					return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
				}
				client.OnReadProcess = func(_ context.Context, r *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
					if r.ProcessId == "old-process" {
						t.Fatal("old process reached replacement executor")
					}
					return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Exited: true, Closed: true, ExitCode: new(int32(0))}, nil
				}
				executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
				executor.environment = map[string]string{}
				if _, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo resumed"}`)); err != nil {
					t.Fatal(err)
				}
				if commands != 1 || opens != 2 {
					t.Fatalf("command starts=%d opens=%d", commands, opens)
				}
				conversation, err := store.Read(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				wire, err := json.Marshal(conversation.Transcript)
				if err != nil {
					t.Fatal(err)
				}
				const notice = "The execution Environment changed incarnation from original to replacement while retaining Environment UID environment-uid"
				if strings.Count(string(wire), "execution Environment changed incarnation") != 1 || !strings.Contains(string(wire), notice) {
					t.Fatalf("expected one model notice: %s", wire)
				}
				if retained {
					process, err := store.Process(t.Context(), owner, "old-process")
					if err != nil {
						t.Fatal(err)
					}
					if process.Status != executionstate.ProcessAbandoned || string(process.BufferedOutput) != "previous output" || *process.AfterSequence != 5 {
						t.Fatalf("lost old evidence: %+v", process)
					}
					before := opens
					if _, err := executor.Invoke(t.Context(), "write_stdin", json.RawMessage(`{"session_id":1234,"chars":"x"}`)); err == nil {
						t.Fatal("old stdin handle was accepted")
					}
					if opens != before {
						t.Fatal("old handle opened another execution session")
					}
				}
				state, err := store.ExecutionState(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				if len(state.Cells) != 1 || state.Cells[0].ID != "central-js-cell" {
					t.Fatalf("incarnation change retired central JavaScript: %+v", state)
				}
				if err := executor.close(); err != nil {
					t.Fatal(err)
				}
				assertNoUnresolvedNestedIntents(t, store, owner)
			})
		}
	}
}

func TestExecutorDoesNotRebindWithoutMatchingEnvironmentEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"unstructured error", status.Error(codes.FailedPrecondition, "Environment incarnation changed")},
		{"different environment", changedIncarnationStatus(t, "other-environment", "replacement").Err()},
		{"empty incarnation", changedIncarnationStatus(t, "environment-uid", "").Err()},
		{"same incarnation", changedIncarnationStatus(t, "environment-uid", "original").Err()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, owner, request := resumedExecutorStore(t, protocol.APIStyleResponses)
			client := &execfake.Client{OnOpenSession: func(context.Context, *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
				return nil, tc.err
			}}
			executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
			if _, err := operationValue(executor.transport.EnsureSession(t.Context())); err == nil {
				t.Fatal("invalid rebind evidence accepted")
			}
			stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(request, decodeResumeRequest(t, stored.Configuration)) {
				t.Fatal("invalid evidence changed durable binding")
			}
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(conversation.Transcript)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(wire), "changed incarnation") {
				t.Fatal("invalid evidence emitted a change notice")
			}
			assertNoUnresolvedNestedIntents(t, store, owner)
		})
	}
}

func TestExecCommandExpectedIncarnationRejectsBeforeWorkspaceSetup(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	client := &execfake.Client{}
	var opened *executorpb.OpenSessionRequest
	starts := 0
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		opened = proto.CloneOf(r)
		return nil, changedIncarnationStatus(t, "environment-uid", "current-incarnation").Err()
	}
	client.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	executor.workspacePrepared.Store(false)
	_, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"touch should-not-run","expected_incarnation_uid":"stale-incarnation"}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("exec error=%v, want structured stale-incarnation tool rejection", err)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(outcome.Error()), &message); err != nil {
		t.Fatalf("decode model-facing execution fence facts: %v; message=%q", err, outcome.Error())
	}
	if message["current_incarnation_uid"] != "current-incarnation" || message["remote_outcome"] != "not_dispatched" || message["request_outcome"] != "not_dispatched" || message["method"] != "initialize" {
		t.Fatalf("unexpected stale fence message facts: %+v", message)
	}
	if opened == nil || opened.Scope.GetExpectedIncarnationUid() != "stale-incarnation" || opened.ResumeSessionId != nil {
		t.Fatalf("explicit fence was not checked on a fresh authenticated OpenSession: %+v", opened)
	}
	if starts != 0 || executor.workspacePrepared.Load() {
		t.Fatalf("stale fence caused workspace or command effects: starts=%d prepared=%v", starts, executor.workspacePrepared.Load())
	}
	stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(request, decodeResumeRequest(t, stored.Configuration)) {
		t.Fatal("stale explicit fence changed the durable scope")
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "retained-executor" {
		t.Fatalf("stale fence replaced retained native session: %+v", conversation.ExecutorSession)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationFencesWorkspaceStartAtDispatch(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	client := &execfake.Client{}
	starts, reads := 0, 0
	var workspaceProcessID string
	client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		workspaceProcessID = r.ProcessId
		return nil, changedIncarnationStatus(t, "environment-uid", "current-incarnation").Err()
	}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	executor.workspacePrepared.Store(false)
	_, err := executor.execCommand(t.Context(), json.RawMessage(`{"cmd":"touch should-not-run","expected_incarnation_uid":"original"}`))
	var fence *transport.Failure
	if !errors.As(err, &fence) || fence.Kind != transport.FailureIncarnationFence || !fence.Recorded {
		t.Fatalf("exec error=%v, want recorded stale process/start rejection", err)
	}
	if fence.CurrentIncarnationUID != "current-incarnation" || fence.RemoteOutcome != transport.NotDispatched || fence.Method != transport.MethodProcessStart {
		t.Fatalf("unexpected stale fence facts: %+v", fence)
	}
	if starts != 1 || reads != 0 || executor.workspacePrepared.Load() {
		t.Fatalf("fenced workspace start caused later effects: starts=%d reads=%d prepared=%v", starts, reads, executor.workspacePrepared.Load())
	}
	process, err := store.Process(t.Context(), owner, workspaceProcessID)
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessExited {
		t.Fatalf("unstarted workspace process was not settled locally: %+v", process)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationKeepsMatchingRetainedSession(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	client := &execfake.Client{}
	opens, starts := 0, 0
	ready := false
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		if !ready {
			return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
				Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "retained-executor",
				Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
			}}, nil
		}
		opens++
		return nil, errors.New("matching fence opened an unnecessary session")
	}
	client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		if r.Scope.GetExpectedIncarnationUid() != "original" || r.ExecutionSessionId != "retained-executor" {
			t.Fatalf("matching fence left the retained execution session: %+v", r)
		}
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
	}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Exited: true, Closed: true, ExitCode: new(int32(0))}, nil
	}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	executor.environment = map[string]string{}
	if _, err := operationValue(executor.transport.EnsureSession(t.Context())); err != nil {
		t.Fatal(err)
	}
	ready = true
	if _, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo retained","expected_incarnation_uid":"original"}`)); err != nil {
		t.Fatal(err)
	}
	if opens != 0 || starts != 1 {
		t.Fatalf("matching fence opened %d fresh sessions and started %d processes, want 0 and 1", opens, starts)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "retained-executor" {
		t.Fatalf("matching fence changed the retained binding: %+v", conversation.ExecutorSession)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationReadFenceAbandonsWithoutReplay(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	client := &execfake.Client{}
	starts, reads := 0, 0
	client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
	}
	client.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		if reads == 1 {
			return &executorpb.ReadProcessResponse{
				Status:  execfake.CompletedStatus(),
				Chunks:  []*executorpb.ExecutionOutputChunk{{Seq: 1, Stream: "stdout", Data: []byte("partial output")}},
				NextSeq: 2,
			}, nil
		}
		return nil, changedIncarnationStatus(t, "environment-uid", "current-incarnation").Err()
	}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	executor.environment = map[string]string{}
	_, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo started once","expected_incarnation_uid":"original"}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("exec error=%v, want structured process/read fence", err)
	}
	toolEvidence, ok := outcome.Evidence().(executionFailureEvidence)
	if !ok {
		t.Fatalf("process/read fence evidence has type %T, want executionFailureEvidence", outcome.Evidence())
	}
	if toolEvidence.CurrentIncarnationUID != "current-incarnation" || toolEvidence.RemoteOutcome != sessionstore.NestedUnknown ||
		toolEvidence.RequestOutcome == nil || *toolEvidence.RequestOutcome != sessionstore.NestedNotDispatched ||
		toolEvidence.ProcessID == "" || toolEvidence.ExecutionSessionID != "retained-executor" ||
		toolEvidence.AfterSeq == nil || *toolEvidence.AfterSeq != 1 || toolEvidence.BufferedOutput == nil ||
		*toolEvidence.BufferedOutput != "partial output" || toolEvidence.BufferedOutputBase64 == nil ||
		!bytes.Equal(*toolEvidence.BufferedOutputBase64, []byte("partial output")) {
		t.Fatalf("process/read fence tool evidence lost typed facts: %+v", toolEvidence)
	}
	var message map[string]any
	if err := json.Unmarshal([]byte(outcome.Error()), &message); err != nil {
		t.Fatalf("decode model-facing process/read facts: %v; message=%q", err, outcome.Error())
	}
	if starts != 1 || reads != 2 {
		t.Fatalf("fenced call started %d processes and made %d reads, want one start and two reads with no replay", starts, reads)
	}
	if message["method"] != "process/read" || message["remote_outcome"] != "unknown" || message["request_outcome"] != "not_dispatched" || message["automatic_replay"] != false || message["current_incarnation_uid"] != "current-incarnation" || message["execution_session_id"] != "retained-executor" || message["after_seq"] != float64(1) {
		t.Fatalf("unexpected process/read fence facts: %+v", message)
	}
	observedOutput, ok := message["observed_output"].(map[string]any)
	if !ok || observedOutput["text"] != "partial output" {
		t.Fatalf("fenced read did not retain observed process output: %+v", message["observed_output"])
	}
	processID, ok := message["process_id"].(string)
	if !ok || processID == "" {
		t.Fatalf("process/read fence omitted process ID: %+v", message)
	}
	process, err := store.Process(t.Context(), owner, processID)
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != executionstate.ProcessAbandoned {
		t.Fatalf("uncertain process was not abandoned: %+v", process)
	}
	if string(process.BufferedOutput) != "partial output" || process.AfterSequence == nil || *process.AfterSequence != 1 {
		t.Fatalf("fenced read lost durable output evidence: %+v", process)
	}
	var intentResultWire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT result_json FROM sampler_intent WHERE conversation_id=$1 AND result_json->>'current_incarnation_uid'='current-incarnation'`, owner.ConversationID).Scan(&intentResultWire); err != nil {
		t.Fatal(err)
	}
	var intentResult map[string]any
	if err := json.Unmarshal(intentResultWire, &intentResult); err != nil {
		t.Fatal(err)
	}
	if intentResult["request_outcome"] != "not_dispatched" || intentResult["remote_outcome"] != "unknown" || intentResult["after_seq"] != float64(1) || intentResult["buffered_output"] != "partial output" {
		t.Fatalf("nested process/read evidence lost outcome or output facts: %+v", intentResult)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationRebindsOnlyAfterAuthenticatedOpen(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	if err := store.RegisterModelProcess(t.Context(), owner, "old-process", 1234, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "old-process", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	client := &execfake.Client{}
	starts, reads := 0, 0
	client.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		if r.Scope.GetExpectedIncarnationUid() != "current-incarnation" || r.ResumeSessionId != nil {
			t.Fatalf("candidate OpenSession scope=%+v resume=%v", r.Scope, r.ResumeSessionId)
		}
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "new-executor",
			Shell: &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
		}}, nil
	}
	client.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		starts++
		if r.Scope.GetExpectedIncarnationUid() != "current-incarnation" || r.ExecutionSessionId != "new-executor" {
			t.Fatalf("workspace/command used wrong execution scope: %+v", r)
		}
		conversation, err := store.Read(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "new-executor" {
			t.Fatalf("workspace began before new session binding persisted: %+v", conversation.ExecutorSession)
		}
		oldProcess, err := store.Process(t.Context(), owner, "old-process")
		if err != nil {
			t.Fatal(err)
		}
		if oldProcess.Status != executionstate.ProcessAbandoned {
			t.Fatalf("workspace began before old handles were retired: %+v", oldProcess)
		}
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
	}
	client.OnReadProcess = func(_ context.Context, r *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		reads++
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Exited: true, Closed: true, ExitCode: new(int32(0))}, nil
	}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	executor.environment = map[string]string{}
	executor.workspacePrepared.Store(false)
	if _, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo exactly-once","expected_incarnation_uid":"current-incarnation"}`)); err != nil {
		t.Fatal(err)
	}
	if starts != 2 || reads != 2 {
		t.Fatalf("workspace+command executions=%d reads=%d, want exactly one each", starts, reads)
	}
	stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	bound := decodeResumeRequest(t, stored.Configuration)
	if bound.GetExpectedIncarnationUid() != "current-incarnation" {
		t.Fatalf("stored expected UID=%q", bound.GetExpectedIncarnationUid())
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "new-executor" {
		t.Fatalf("stored executor session=%v", conversation.ExecutorSession)
	}
	oldProcess, err := store.Process(t.Context(), owner, "old-process")
	if err != nil {
		t.Fatal(err)
	}
	if oldProcess.Status != executionstate.ProcessAbandoned {
		t.Fatalf("old execution handle survived rebind: %+v", oldProcess)
	}
	if err := executor.close(); err != nil {
		t.Fatal(err)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationCrashBeforeRebindKeepsOldBinding(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	if err := store.RegisterModelProcess(t.Context(), owner, "old-process", 1234, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "old-process", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `CREATE FUNCTION reject_candidate_executor_session() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.executor_session = 'candidate-session' THEN
				RAISE EXCEPTION 'injected binding persistence failure';
			END IF;
			RETURN NEW;
		END
	$$`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TRIGGER reject_candidate_executor_session BEFORE UPDATE OF executor_session ON sampler_conversation FOR EACH ROW EXECUTE FUNCTION reject_candidate_executor_session()`); err != nil {
		t.Fatal(err)
	}
	triggerInstalled := true
	dropBindingFailure := func(ctx context.Context) error {
		if !triggerInstalled {
			return nil
		}
		if _, err := store.DB().ExecContext(ctx, `DROP TRIGGER reject_candidate_executor_session ON sampler_conversation`); err != nil {
			return err
		}
		_, err := store.DB().ExecContext(ctx, `DROP FUNCTION reject_candidate_executor_session()`)
		if err == nil {
			triggerInstalled = false
		}
		return err
	}
	t.Cleanup(func() {
		if err := dropBindingFailure(context.Background()); err != nil {
			t.Errorf("drop injected binding failure: %v", err)
		}
	})

	firstClient := &execfake.Client{}
	firstStarts, firstOpens := 0, 0
	firstClient.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		firstOpens++
		if r.Scope.GetExpectedIncarnationUid() != "candidate" || r.ResumeSessionId != nil {
			t.Fatalf("candidate open used wrong scope: %+v", r)
		}
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "candidate-session",
		}}, nil
	}
	firstClient.OnStartProcess = func(context.Context, *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		firstStarts++
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus()}, nil
	}
	firstExecutor := newFakeExecutor(t, store, owner, firstClient, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	firstExecutor.workspacePrepared.Store(false)
	_, err := firstExecutor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo exactly once","expected_incarnation_uid":"candidate"}`))
	if err == nil || !strings.Contains(err.Error(), "record verified execution Environment incarnation change") {
		t.Fatalf("first fenced call error=%v, want failure between acknowledged empty open and durable rebind", err)
	}
	if firstOpens != 1 || firstStarts != 0 {
		t.Fatalf("pre-crash opens=%d starts=%d, want 1 empty open and no process effects", firstOpens, firstStarts)
	}
	if err := dropBindingFailure(t.Context()); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(request, decodeResumeRequest(t, stored.Configuration)) {
		t.Fatal("failed rebind changed the durable expected incarnation")
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "retained-executor" {
		t.Fatalf("failed rebind changed the durable executor session: %+v", conversation.ExecutorSession)
	}
	var requestWire, resultWire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT request_json,result_json FROM sampler_intent WHERE conversation_id=$1 AND request_json->>'incarnation_rebind_from'='original' ORDER BY id DESC LIMIT 1`, owner.ConversationID).Scan(&requestWire, &resultWire); err != nil {
		t.Fatal(err)
	}
	var initRequest struct {
		Scope struct {
			EnvironmentUID         string `json:"environment_uid"`
			ExpectedIncarnationUID string `json:"expected_incarnation_uid"`
		} `json:"execution_scope"`
		RebindFrom string `json:"incarnation_rebind_from"`
	}
	if err := json.Unmarshal(requestWire, &initRequest); err != nil {
		t.Fatal(err)
	}
	var initResult map[string]any
	if err := json.Unmarshal(resultWire, &initResult); err != nil {
		t.Fatal(err)
	}
	if initRequest.Scope.EnvironmentUID != "environment-uid" || initRequest.Scope.ExpectedIncarnationUID != "candidate" || initRequest.RebindFrom != "original" || initResult["execution_session_id"] != "candidate-session" {
		t.Fatalf("completed empty OpenSession intent lacks candidate identity/outcome: request=%+v result=%+v", initRequest, initResult)
	}

	// Reconstruct only durable state, as a sampler restart would. The completed empty session
	// from before the crash is evidence, never a binding; the fresh explicit call opens again.
	secondClient := &execfake.Client{}
	secondOpens, secondStarts, secondReads := 0, 0, 0
	secondClient.OnOpenSession = func(ctx context.Context, r *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		secondOpens++
		if r.Scope.GetExpectedIncarnationUid() != "candidate" || r.ResumeSessionId != nil {
			t.Fatalf("restart reused the orphaned session or old identity: %+v", r)
		}
		return &execfake.Stream{Ctx: ctx, Initial: &executorpb.OpenSessionResponse{
			Status: execfake.CompletedStatus(), IncarnationUid: r.GetScope().GetExpectedIncarnationUid(), ExecutionSessionId: "restarted-session",
		}}, nil
	}
	secondClient.OnStartProcess = func(_ context.Context, r *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
		secondStarts++
		if r.Scope.GetExpectedIncarnationUid() != "candidate" || r.ExecutionSessionId != "restarted-session" {
			t.Fatalf("post-restart workspace/command used wrong scope: %+v", r)
		}
		conversation, err := store.Read(t.Context(), owner)
		if err != nil {
			t.Fatal(err)
		}
		if conversation.ExecutorSession == nil || *conversation.ExecutorSession != "restarted-session" {
			t.Fatalf("post-restart command began before durable rebind: %+v", conversation.ExecutorSession)
		}
		oldProcess, err := store.Process(t.Context(), owner, "old-process")
		if err != nil {
			t.Fatal(err)
		}
		if oldProcess.Status != executionstate.ProcessAbandoned {
			t.Fatalf("old process handle survived post-restart rebind: %+v", oldProcess)
		}
		return &executorpb.StartProcessResponse{Status: execfake.CompletedStatus(), ProcessId: r.ProcessId}, nil
	}
	secondClient.OnReadProcess = func(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
		secondReads++
		return &executorpb.ReadProcessResponse{Status: execfake.CompletedStatus(), Exited: true, Closed: true, ExitCode: new(int32(0))}, nil
	}
	secondExecutor := newFakeExecutor(t, store, owner, secondClient, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	secondExecutor.environment = map[string]string{}
	secondExecutor.workspacePrepared.Store(false)
	if _, err := secondExecutor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"echo exactly once","expected_incarnation_uid":"candidate"}`)); err != nil {
		t.Fatal(err)
	}
	if secondOpens != 1 || secondStarts != 2 || secondReads != 2 {
		t.Fatalf("post-restart opens=%d starts=%d reads=%d, want one fresh open and one workspace plus one command", secondOpens, secondStarts, secondReads)
	}
	if err := secondExecutor.close(); err != nil {
		t.Fatal(err)
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func TestExecCommandExpectedIncarnationDoesNotRevealUIDOnAuthorizationFailure(t *testing.T) {
	store, owner, request := resumedStoreWithRetainedSession(t)
	client := &execfake.Client{OnOpenSession: func(context.Context, *executorpb.OpenSessionRequest) (grpc.ServerStreamingClient[executorpb.OpenSessionResponse], error) {
		return nil, status.Error(codes.PermissionDenied, "target authorization denied")
	}}
	executor := newFakeExecutor(t, store, owner, client, fakeExecutorConfig{scope: &executorpb.ExecutionScope{Destination: request.Executor, ExpectedIncarnationUid: "original", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: request.SessionId}}})
	_, err := executor.Invoke(t.Context(), "exec_command", json.RawMessage(`{"cmd":"touch should-not-run","expected_incarnation_uid":"candidate"}`))
	var outcome *ToolOutcomeError
	if !errors.As(err, &outcome) || strings.Contains(outcome.Error(), "current_incarnation_uid") || strings.Contains(outcome.Error(), "candidate") {
		t.Fatalf("authorization failure leaked or accepted incarnation UID: %v", err)
	}
	evidence, ok := outcome.Evidence().(executionFailureEvidence)
	if !ok {
		t.Fatalf("authorization failure evidence has type %T, want executionFailureEvidence", outcome.Evidence())
	}
	if evidence.CurrentIncarnationUID != "" {
		t.Fatalf("authorization failure evidence leaked current UID: %+v", evidence)
	}
	wire, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("marshal authorization failure evidence: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(wire, &fields); err != nil {
		t.Fatalf("decode authorization failure evidence: %v", err)
	}
	if _, ok := fields["current_incarnation_uid"]; ok {
		t.Fatalf("authorization failure projection leaked current UID field: %s", wire)
	}
	stored, err := store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(request, decodeResumeRequest(t, stored.Configuration)) {
		t.Fatal("authorization failure changed the durable scope")
	}
	assertNoUnresolvedNestedIntents(t, store, owner)
}

func resumedExecutorStore(t *testing.T, api protocol.APIStyle) (*sessionstore.Store, sessionstore.Owner, *sessionconfig.Configuration) {
	t.Helper()
	store := storetest.New(t, integrationDatabase)
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"}, Executor: &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: "environment-uid"}}, ExpectedIncarnationUid: "original"}
	session, err := storetest.CreateSession(t, store, request, peertls.SessionsURI, api)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return store, owner, request
}

// resumedStoreWithRetainedSession is resumedExecutorStore for the Responses API with the
// "retained-executor" session already bound.
func resumedStoreWithRetainedSession(t *testing.T) (*sessionstore.Store, sessionstore.Owner, *sessionconfig.Configuration) {
	t.Helper()
	store, owner, request := resumedExecutorStore(t, protocol.APIStyleResponses)
	if err := store.SetExecutorSession(t.Context(), owner, "retained-executor", nil); err != nil {
		t.Fatal(err)
	}
	return store, owner, request
}

func changedIncarnationStatus(t *testing.T, environmentUID, incarnationUID string) *status.Status {
	t.Helper()
	st, err := status.New(codes.FailedPrecondition, "Environment incarnation changed").WithDetails(&executorpb.EnvironmentIncarnationChanged{EnvironmentUid: environmentUID, IncarnationUid: incarnationUID})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func decodeResumeRequest(t *testing.T, wire []byte) *sessionconfig.Configuration {
	t.Helper()
	request := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(wire, request); err != nil {
		t.Fatal(err)
	}
	return request
}
