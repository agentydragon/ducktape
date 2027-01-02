package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	runtimetesting "github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestJSONExecPreparesNativeCodeWithoutChangingSource(t *testing.T) {
	source := "// @exec: is just a JavaScript comment in JSON code\nconst value = `quotes: \" and ${1 + 2}`;\ntext(value);"
	input := string(wiretest.MustMarshalJSON(t, map[string]any{"code": source, "yield_time_ms": 0, "max_output_tokens": 123}))
	manager, _ := newFakeCodeModeManager(t)
	runtime := openFakeSession(t, manager, "fixture")
	prepared, err := runtime.prepareCall(context.Background(), protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "call", Input: input})
	if err != nil {
		t.Fatal(err)
	}
	operation := prepared.operation.(codemode.ExecuteOperation)
	if operation.Request.Source != source || operation.Request.ToolCallID != "call" || operation.Request.YieldTimeMS != 0 || prepared.maxTokens == nil || *prepared.maxTokens != 123 {
		t.Fatalf("JSON source or options changed: %+v", operation.Request)
	}
	prepared, err = runtime.prepareCall(context.Background(), protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{"code":"text(1)"}`})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.operation.(codemode.ExecuteOperation).Request.YieldTimeMS != 30_000 {
		t.Fatal("JSON exec lost default yield time")
	}
}

func TestJSONExecRejectsMalformedArgumentsBeforeDispatch(t *testing.T) {
	runtime := &CodeMode{}
	for _, input := range []string{
		`{}`, `{"code":"text(1)","cell_id":"cell"}`, `{"code":null}`, `{"code":123}`,
		`{"code":"text(1)","unknown":true}`, `{"code":"text(1)","terminate":false}`,
		`{"code":"text(1)","yield_time_ms":-1}`, `{"code":"text(1)","max_output_tokens":9007199254740992}`,
		`{"code":""}`, `{"cell_id":123}`, `{"cell_id":"cell","terminate":null}`,
	} {
		t.Run(input, func(t *testing.T) {
			if _, err := runtime.prepareCall(context.Background(), protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: input}); err == nil {
				t.Fatal("accepted invalid JSON exec arguments")
			}
		})
	}
}

func TestCodeModeInputErrorsReturnOutputWithoutAHostRequest(t *testing.T) {
	for _, call := range []protocol.ToolInvocation{
		{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{}`},
		{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{"code":"text(1)","cell_id":"cell"}`},
		{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{"cell_id":""}`},
		{Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{"code":"text(1)","yield_time_ms":-1}`},
		{Encoding: protocol.ExecEncodingFreeform, Name: "exec", Input: ""},
		{Encoding: protocol.ExecEncodingFreeform, Name: "exec", Input: "// @exec: {\"unknown\":true}\ntext(1)"},
		{Encoding: protocol.ExecEncodingJSON, Name: "wait", Input: `{"cell_id":42}`},
	} {
		t.Run(string(call.Encoding)+"/"+call.Name+"/"+call.Input, func(t *testing.T) {
			// A host request would dereference the absent manager/host. Invalid input
			// must instead return ordinary output for the model's matching call.
			runtime := &CodeMode{}
			output, err := runtime.Execute(t.Context(), call)
			if err != nil || len(output) != 1 || output[0].Type != "input_text" || !strings.HasPrefix(output[0].Text, "Error: ") {
				t.Fatalf("input rejection output=%+v error=%v", output, err)
			}
		})
	}
}

func TestCodeModeInvalidCellPreservesOtherLiveWork(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.RegisterModelProcess(t.Context(), owner, "existing-process", 77, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "existing-process", nil, "running", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, "fixture:live-cell", "live"); err != nil {
		t.Fatal(err)
	}
	runtime := &CodeMode{store: store, owner: owner}
	output, err := runtime.Execute(t.Context(), protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "bad-wait",
		Input: `{"cell_id":"executor-session-id","terminate":true}`,
	})
	if err != nil || len(output) != 1 || !strings.Contains(output[0].Text, "known live cell_id") {
		t.Fatalf("invalid cell output=%+v error=%v", output, err)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cells) != 1 || state.Cells[0].Status != "live" || len(state.Processes) != 1 || state.Processes[0].Status != "running" {
		t.Fatalf("invalid cell changed other live work: %+v", state)
	}
}

func TestNestedToolJSONDoesNotBlockTurn(t *testing.T) {
	for _, payload := range []string{`{"text":"a\u0000b"}`, `{"text":"a\ud800b"}`} {
		t.Run(payload, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(await tools.exec_command({cmd:'fixture'}))"}`}
			store, owner, runtime, live, code, peer := newCodeModeAdvanceFixture(t, call)
			session, err := store.GetSessionForConversation(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			startTurnForStore(t, store, session, owner, "turn-1")
			requests := serveToolContinuation(t, runtime, false)
			invocations := make(chan string, 2)
			code.invokeTool = func(_ context.Context, name string, input json.RawMessage) (any, error) {
				invocations <- name + ":" + string(input)
				return json.RawMessage(payload), nil
			}
			turnResult, err := advanceWithFakeOperation(t, runtime, live, code, peer, "session/execute", func(id int64) {
				started := json.RawMessage(`{"type":"execution/started","cellId":"cell"}`)
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: &id, Result: &codemode.WireResult{Status: "ok", Value: started}}); err != nil {
					t.Fatal(err)
				}
				request := actionDelegateFrameWithInput(42, code.ID(), json.RawMessage(payload))
				request.Request.Invocation.ToolName = codemode.ToolName{Name: "exec_command"}
				request.Request.Invocation.CellID = "cell"
				if err := peer.Send(request); err != nil {
					t.Fatal(err)
				}
				response := runtimetesting.ReceiveDelegateResponse(t, peer, 42, "ok")
				if response.Value == nil || string(response.Value.Result) != payload {
					t.Fatalf("delegate result = %+v, want %s", response, payload)
				}
				// Echo as a JSON string, as text() does for a tool object.
				output := wiretest.MustMarshalJSON(t, map[string]any{"Result": map[string]any{
					"cell_id": "cell", "content_items": []map[string]string{{"type": "input_text", "text": payload}},
				}})
				if err := peer.Send(codemode.Frame{Type: codemode.InitialResponse, ID: &id, Result: &codemode.WireResult{Status: "ok", Value: output}}); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || turnResult != sessionstore.TurnSample || requests.Load() != 1 {
				t.Fatalf("advance = %q, %v, requests=%d", turnResult, err, requests.Load())
			}
			assertToolResultSucceeded(t, store, owner, call.CallID, true)

			intents := storetest.ToolIntents(t, store, owner.ConversationID)
			if len(intents) != 1 || string(intents[0].Request.GetInput()) != payload || string(intents[0].Result.GetOutput()) != payload {
				t.Fatalf("durable tool intents = %v, want input and output %s", intents, payload)
			}
			events, err := store.Events(t.Context(), session.ID, 0, 1024)
			if err != nil {
				t.Fatal(err)
			}
			matching := 0
			for _, entry := range events {
				record := entry.GetEvent().GetBoundaryRecord()
				if record.GetCorrelationId() == intents[0].ID && record.GetDirection() == "result" {
					matching++
					recorded := &intentrecord.ToolResult{}
					if err := proto.Unmarshal(record.GetPayload(), recorded); err != nil || string(recorded.GetOutput()) != payload {
						t.Fatalf("boundary payload = %v, err = %v; want output %s", recorded, err, payload)
					}
				}
			}
			if matching != 1 {
				t.Fatalf("result boundary records = %d, want one", matching)
			}
			storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
			if err := store.FinishCommand(t.Context(), owner, session.ID, "turn-1", "done"); err != nil {
				t.Fatal(err)
			}
			startTurnForStore(t, store, session, owner, "turn-2")
			if got := len(invocations); got != 1 {
				t.Fatalf("nested tool was invoked %d times, want one", got)
			}
			if got := <-invocations; got != "exec_command:"+payload {
				t.Fatalf("dispatched %s, want exact input %s", got, payload)
			}
		})
	}
}

func TestCodeModeStoreFailureIsNotModelInputError(t *testing.T) {
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	if err := store.DB().Close(); err != nil {
		t.Fatal(err)
	}
	runtime := &CodeMode{store: store, owner: owner}
	output, err := runtime.Execute(t.Context(), protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", Input: `{"cell_id":"fixture:cell"}`,
	})
	if err == nil || output != nil || errors.As(err, new(*toolcontract.Rejection)) {
		t.Fatalf("store failure became model output: output=%+v error=%v", output, err)
	}
}

func newFakeCodeModeManager(t *testing.T, acknowledge ...string) (*CodeModeHost, func() []*runtimetesting.CodeModePeer) {
	t.Helper()
	manager, peers, _ := newFakeCodeModeManagerWithLogDirectory(t, 2*time.Second, 300*time.Second, acknowledge...)
	return manager, peers
}

func newFakeCodeModeManagerWithBudgets(t *testing.T, rpcTimeout, maxYieldTime time.Duration, acknowledge ...string) (*CodeModeHost, func() []*runtimetesting.CodeModePeer) {
	t.Helper()
	manager, peers, _ := newFakeCodeModeManagerWithLogDirectory(t, rpcTimeout, maxYieldTime, acknowledge...)
	return manager, peers
}

func TestRetainFailedCodeModeHostLog(t *testing.T) {
	outputs := t.TempDir()
	t.Setenv("TEST_UNDECLARED_OUTPUTS_DIR", outputs)
	directory := t.TempDir()
	const stderr = "fake child exited unexpectedly"
	if err := os.WriteFile(filepath.Join(directory, "code-mode-host.log"), []byte(stderr), 0o640); err != nil {
		t.Fatal(err)
	}
	runtimetesting.RetainFailedCodeModeHostLog(t, directory)
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "-" + filepath.Base(directory) + "-code-mode-host.log"
	got, err := os.ReadFile(filepath.Join(outputs, name))
	if err != nil || string(got) != stderr {
		t.Fatalf("retained log=%q err=%v", got, err)
	}
}

func TestCodeModeHostInstanceRotatesWhenHostProcessExits(t *testing.T) {
	manager, peers := newFakeCodeModeManager(t)
	before := manager.InstanceID()
	code := openFakeSession(t, manager, "host-instance-test")
	if err := code.Detach(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := peers()[0].Close(); err != nil {
		t.Fatal(err)
	}
	eventually.Within(t, 3*time.Second, func() (bool, string) {
		return manager.InstanceID() != before, "host process exit did not rotate its durable instance identity"
	})
}

func TestConnectHostDoesNotReadTranscript(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.AppendInput(t.Context(), owner, "retained input"); err != nil {
		t.Fatal(err)
	}
	manager, _ := newFakeCodeModeManager(t)
	manager.store = store
	driver := &Driver{store: store, settings: fixtureSettings(), newExecutor: executor.New, openCodeSession: manager.OpenSession}
	// Host setup runs on the resident context, without the turn's transcript checkpoint.
	if _, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_content RENAME TO unavailable_content`); err != nil {
		t.Fatal(err)
	}
	live, err := driver.connectHost(t.Context(), session.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := live.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if live.executor == nil || live.code == nil {
		t.Fatal("expected both executor and code session")
	}
}

func TestCodeModeHostStampsOpenedHostWhenItFailsBeforeStamp(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	manager, peers := newFakeCodeModeManager(t)
	atStamp := make(chan struct{})
	allowStamp := make(chan struct{})
	journal := blockingStampJournal{codeJournal: codeJournal{store: store, owner: owner, frames: true}, atStamp: atStamp, allowStamp: allowStamp}
	t.Cleanup(func() {
		select {
		case <-allowStamp:
		default:
			close(allowStamp)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = manager.Close(ctx)
	})
	openedID := manager.InstanceID()
	opened := make(chan error, 1)
	go func() {
		_, err := manager.Manager.OpenSession(t.Context(), session.ConversationID, journal, (&CodeMode{}).delegate)
		opened <- err
	}()
	channeltest.ClosedWithin(t, 3*time.Second, atStamp, "post-ready stamp")
	peer := peers()[0]
	// Hold the stamp after session/ready while the actual host exits.
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	eventually.Within(t, 3*time.Second, func() (bool, string) {
		return manager.InstanceID() != openedID, "host failure did not rotate its instance"
	})
	close(allowStamp)
	select {
	case err := <-opened:
		if !errors.Is(err, codemode.ErrHostInstanceChanged) {
			t.Fatalf("dead host returned a usable binding: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("host open did not finish")
	}
	var stamped string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT code_host_instance::text FROM sampler_conversation WHERE id=$1`, session.ConversationID).Scan(&stamped); err != nil {
		t.Fatal(err)
	}
	if stamped != openedID || stamped == manager.InstanceID() {
		t.Fatalf("stamped host %q, opened %q, successor %q", stamped, openedID, manager.InstanceID())
	}
}

func openFakeSession(t *testing.T, manager *CodeModeHost, conversation string) *CodeMode {
	t.Helper()
	code, err := manager.OpenSession(context.Background(), conversation, sessionstore.Owner{ConversationID: conversation}, &executor.Executor{})
	if err != nil {
		t.Fatalf("open logical session %q: %v", conversation, err)
	}
	return code
}

func TestRecoveryUsesNewLogicalSessionWithoutRestartingSharedHost(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	manager, peers := newFakeCodeModeManager(t)
	manager.store = store
	first, err := manager.OpenSession(t.Context(), session.ConversationID, owner, &executor.Executor{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, first.CellHandle("old-cell"), "live"); err != nil {
		t.Fatal(err)
	}
	if err := first.Detach(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("executor reply lost")); err != nil {
		t.Fatal(err)
	}
	newOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.OpenSession(t.Context(), session.ConversationID, newOwner, &executor.Executor{})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID() == first.ID() {
		t.Fatal("recovery reused the detached JavaScript session")
	}
	if len(peers()) != 1 {
		t.Fatal("recovery restarted the shared host rather than replacing one logical session")
	}
	// A late request from the retired logical session cannot reach the new binding.
	peer := peers()[0]
	if err := peer.SendDelegate(9001, first.ID()); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, peer, 9001, "error")
	if second.Err() != nil {
		t.Fatalf("retired session affected its replacement: %v", second.Err())
	}
}

func TestCodeModeSharesHostAndIsolatesLogicalSessionDetach(t *testing.T) {
	manager, peers := newFakeCodeModeManager(t)
	first := openFakeSession(t, manager, "conversation-a")
	second := openFakeSession(t, manager, "conversation-b")
	if got := len(peers()); got != 1 {
		t.Fatalf("host starts=%d, want one shared host", got)
	}
	if first.ID() == second.ID() {
		t.Fatal("logical sessions share a protocol session ID")
	}
	peer := peers()[0]

	if err := peer.SendDelegate(1001, first.ID()); err != nil {
		t.Fatal(err)
	}
	notification := runtimetesting.ReceiveDelegateResponse(t, peer, 1001, "ok")
	if notification.Value == nil || notification.Value.Result != nil {
		t.Fatalf("notification/delivered should omit result: %+v", notification.Value)
	}

	if err := first.Detach(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := peer.SendDelegate(1002, first.ID()); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, peer, 1002, "error")
	if first.Err() != nil {
		t.Fatalf("detaching session A failed its binding: %v", first.Err())
	}

	if err := peer.SendDelegate(2001, second.ID()); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, peer, 2001, "ok")
	if second.Err() != nil {
		t.Fatalf("session B was affected by detaching A: %v", second.Err())
	}
}

func TestCodeModeDelegateCancelUsesGlobalIDWithoutSessionID(t *testing.T) {
	manager, peers := newFakeCodeModeManager(t)
	started := make(chan context.Context, 1)
	finished := make(chan struct{})
	code, err := manager.Manager.OpenSession(t.Context(), "conversation", nil, func(ctx context.Context, _ *codemode.Session, _ codemode.Delegate) (codemode.DelegateResult, codemode.DelegateResult, error) {
		started <- ctx
		<-ctx.Done()
		close(finished)
		return codemode.DelegateResult{}, codemode.DelegateResult{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	peer := peers()[0]
	if err := peer.SendDelegate(3001, code.ID()); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 3*time.Second, started, "delegate start")
	if err := peer.Send(codemode.Frame{Type: codemode.DelegateCancel, ID: new(int64(3001))}); err != nil {
		t.Fatal(err)
	}
	channeltest.ClosedWithin(t, 3*time.Second, finished, "delegate cancellation by global ID")
	if err := code.Detach(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCodeModeCallerCancellationKeepsSharedHostAndDropsLateResponse(t *testing.T) {
	manager, peers := newFakeCodeModeManager(t)
	first := openFakeSession(t, manager, "conversation-a")
	second := openFakeSession(t, manager, "conversation-b")
	peer := peers()[0]

	ctx, cancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := first.Request(ctx, codemode.SessionOperation{Method: "session/wait", SessionID: first.ID()}, false)
		firstDone <- err
	}()
	firstID := receiveOperationRequest(t, peer, first.ID())
	cancel()
	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request error=%v, want context canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("caller cancellation did not complete the request")
	}
	select {
	case cancelFrame := <-peer.Frames:
		if cancelFrame.Type != "operation/cancel" || cancelFrame.ID != firstID {
			t.Fatalf("cancel frame=%+v, want operation/cancel id=%d", cancelFrame, firstID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("caller cancellation did not send operation/cancel")
	}
	if len(peers()) != 1 || first.Err() != nil || second.Err() != nil {
		t.Fatal("canceling one request damaged the shared host or a logical session")
	}

	lateValue := json.RawMessage(`{"type":"late"}`)
	late := codemode.Frame{Type: codemode.Response, ID: new(firstID), Result: &codemode.WireResult{Status: "ok", Value: lateValue}}
	if err := peer.Send(late); err != nil {
		t.Fatal(err)
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := second.Request(context.Background(), codemode.SessionOperation{Method: "session/wait", SessionID: second.ID()}, false)
		secondDone <- err
	}()
	secondID := receiveOperationRequest(t, peer, second.ID())
	if secondID <= firstID {
		t.Fatalf("request IDs did not remain globally increasing: A=%d B=%d", firstID, secondID)
	}
	value, _ := json.Marshal(codemode.HostResponse{Type: "wait/completed", SessionID: second.ID()})
	if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(secondID), Result: &codemode.WireResult{Status: "ok", Value: value}}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("session B request failed after A cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("session B response was not routed after A cancellation")
	}
}

func TestModelFacingCodeModeOutputUsesConfiguredBudgetUnlessOverridden(t *testing.T) {
	for _, test := range []struct {
		name, input    string
		wantTruncation bool
	}{
		{"configured default", `{"code":"text('fixture result')"}`, true},
		{"explicit override", `{"code":"text('fixture result')","max_output_tokens":100}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "budget-test", Input: test.input}
			store, owner, runtime, live, code, peer := newCodeModeAdvanceFixture(t, call)
			code.budgets.CodeModeDefaultOutputTokens = 5
			rawText := strings.Repeat("fixture output ", 15)
			observation := wiretest.MustMarshalJSON(t, map[string]any{"Result": map[string]any{
				"cell_id": "budget-cell", "content_items": []protocol.ContentPart{{Type: "input_text", Text: rawText}},
			}})
			result, err := advanceWithFakeOperation(t, runtime, live, code, peer, "session/execute", func(id int64) {
				started := wiretest.MustMarshalJSON(t, codemode.HostResponse{Type: "execution/started", CellID: "budget-cell"})
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: started}}); err != nil {
					t.Fatal(err)
				}
				if err := peer.Send(codemode.Frame{Type: codemode.InitialResponse, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: observation}}); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || result != "cell" {
				t.Fatalf("advance=(%q, %v), want completed tool output", result, err)
			}
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			items := testsupport.ResponsesItems(t, conversation.Transcript)
			item := items[len(items)-1]
			if item.CallID != call.CallID || len(item.Output) != 2 {
				t.Fatalf("unexpected tool output: %+v", item)
			}
			if actual := item.Output[1].Text; test.wantTruncation {
				if !strings.Contains(actual, "Warning: truncated output") || strings.Contains(actual, rawText) {
					t.Fatalf("configured default did not truncate host output: %q", actual)
				}
			} else if actual != rawText {
				t.Fatalf("per-call override changed output: %q", actual)
			}
		})
	}
}

func TestHostAdmissionRejectionPreservesLiveCodeModeSessionForNextExec(t *testing.T) {
	call := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "rejected-call", Input: `{"code":"text(1)"}`,
	}
	store, owner, runtime, live, code, peer := newCodeModeAdvanceFixture(t, call)
	originalHost := runtime.codeHost.InstanceID()
	unrelatedCell := code.CellHandle("unrelated-cell")
	if err := store.CellResult(t.Context(), owner, unrelatedCell, "live"); err != nil {
		t.Fatal(err)
	}

	result, advanceErr := advanceWithFakeOperation(t, runtime, live, code, peer, "session/execute", func(id int64) {
		if err := peer.Send(codemode.Frame{
			Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "error", Message: "host admission rejected"},
		}); err != nil {
			t.Fatal(err)
		}
	})
	if advanceErr != nil || result != "cell" {
		t.Fatalf("rejected exec advance=(%q, %v), want model-visible tool output", result, advanceErr)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if conversation.Pending != nil || len(items) < 2 {
		t.Fatalf("rejected exec left pending work or no output: pending=%+v items=%+v", conversation.Pending, items)
	}
	if output := items[len(items)-1]; !output.IsToolOutput() || output.CallID != call.CallID || len(output.Output) != 1 || output.Output[0].Text != "host admission rejected" {
		t.Fatalf("rejected exec output=%+v", output)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cells) != 1 || state.Cells[0].ID != unrelatedCell || state.Cells[0].Status != "live" {
		t.Fatalf("unrelated live cell changed after rejection: %+v", state.Cells)
	}
	if code.Err() != nil || runtime.codeHost.InstanceID() != originalHost {
		t.Fatalf("host binding changed after rejection: binding error=%v", code.Err())
	}
	assertToolResultSucceeded(t, store, owner, call.CallID, false)
	hostError := storetest.CellResult(t, store, owner.ConversationID).GetOutput().GetHostError()
	if hostError.GetMethod() != "session/execute" || hostError.GetPhase() != string(codemode.OperationResponsePhase) ||
		hostError.ExecutionStarted == nil || *hostError.ExecutionStarted {
		t.Fatalf("rejection evidence=%v", hostError)
	}

	nextCall := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "next-call", Input: `{"code":"text(load('retained'))"}`,
	}
	storetest.AppendModelToolCall(t, store, owner, nextCall)
	result, advanceErr = advanceWithFakeOperation(t, runtime, live, code, peer, "session/execute", func(id int64) {
		started, err := json.Marshal(codemode.HostResponse{Type: "execution/started", CellID: "next-cell"})
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: started}}); err != nil {
			t.Fatal(err)
		}
		observation := json.RawMessage(`{"Result":{"cell_id":"next-cell","content_items":[{"type":"input_text","text":"retained"}]}}`)
		if err := peer.Send(codemode.Frame{Type: codemode.InitialResponse, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: observation}}); err != nil {
			t.Fatal(err)
		}
	})
	if advanceErr != nil || result != "cell" {
		t.Fatalf("next exec advance=(%q, %v), want successful tool output", result, advanceErr)
	}
	conversation, err = store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items = testsupport.ResponsesItems(t, conversation.Transcript)
	if output := items[len(items)-1]; output.CallID != nextCall.CallID || len(output.Output) < 2 || output.Output[len(output.Output)-1].Text != "retained" {
		t.Fatalf("next exec did not run through the retained logical session: %+v", output)
	}
	assertToolResultSucceeded(t, store, owner, nextCall.CallID, true)
	if code.Err() != nil || live.code.ID() != code.ID() {
		t.Fatalf("next exec replaced or failed the logical Code Mode session: err=%v", code.Err())
	}
}

func TestHostWaitAndTerminateErrorsAreToolOutputsWithoutLifecycleClaims(t *testing.T) {
	for _, test := range []struct {
		name   string
		input  string
		method string
	}{
		{name: "wait", input: `{"cell_id":"cell"}`, method: "session/wait"},
		{name: "terminate", input: `{"cell_id":"cell","terminate":true}`, method: "session/terminate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "wait", CallID: "wait-call", Input: test.input}
			store, owner, runtime, live, code, peer := newCodeModeAdvanceFixture(t, call)
			cell := code.CellHandle("cell")
			if err := store.CellResult(t.Context(), owner, cell, "live"); err != nil {
				t.Fatal(err)
			}
			result, advanceErr := advanceWithFakeOperation(t, runtime, live, code, peer, test.method, func(id int64) {
				if err := peer.Send(codemode.Frame{
					Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "error", Message: "host operation returned an error"},
				}); err != nil {
					t.Fatal(err)
				}
			})
			if advanceErr != nil || result != "cell" {
				t.Fatalf("%s error advance=(%q, %v), want model-visible tool output", test.name, result, advanceErr)
			}
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			items := testsupport.ResponsesItems(t, conversation.Transcript)
			output := items[len(items)-1]
			if !output.IsToolOutput() || output.CallID != call.CallID || len(output.Output) != 1 || output.Output[0].Text != "host operation returned an error" {
				t.Fatalf("%s error output=%+v", test.name, output)
			}
			assertToolResultSucceeded(t, store, owner, call.CallID, false)
			state, err := store.ExecutionState(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			if len(state.Cells) != 1 || state.Cells[0].ID != cell || state.Cells[0].Status != "live" {
				t.Fatalf("%s error changed cell lifecycle: %+v", test.name, state.Cells)
			}
			if code.Err() != nil {
				t.Fatalf("%s error failed its JavaScript binding: %v", test.name, code.Err())
			}
			intentResult := storetest.CellResult(t, store, owner.ConversationID)
			hostError := intentResult.GetOutput().GetHostError()
			if hostError.GetMethod() != test.method || hostError.GetPhase() != string(codemode.OperationResponsePhase) {
				t.Fatalf("%s response evidence=%v", test.name, intentResult)
			}
			if hostError.ExecutionStarted != nil {
				t.Fatalf("%s error made an unverified lifecycle claim: %v", test.name, intentResult)
			}
		})
	}
}

func TestCodeModeOperationalFailuresDoNotBecomeToolOutputs(t *testing.T) {
	for _, test := range []struct {
		name    string
		respond func(*testing.T, *runtimetesting.CodeModePeer, int64, sessionstore.Owner, *sessionstore.Store)
	}{
		{
			name: "transport loss",
			respond: func(t *testing.T, peer *runtimetesting.CodeModePeer, _ int64, _ sessionstore.Owner, _ *sessionstore.Store) {
				peer.Crash()
			},
		},
		{
			name: "unknown response status",
			respond: func(t *testing.T, peer *runtimetesting.CodeModePeer, id int64, _ sessionstore.Owner, _ *sessionstore.Store) {
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "unexpected"}}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "empty host error message",
			respond: func(t *testing.T, peer *runtimetesting.CodeModePeer, id int64, _ sessionstore.Owner, _ *sessionstore.Store) {
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "error"}}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "initial response host error after execution started",
			respond: func(t *testing.T, peer *runtimetesting.CodeModePeer, id int64, _ sessionstore.Owner, _ *sessionstore.Store) {
				started, err := json.Marshal(codemode.HostResponse{Type: "execution/started", CellID: "started-cell"})
				if err != nil {
					t.Fatal(err)
				}
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: started}}); err != nil {
					t.Fatal(err)
				}
				if err := peer.Send(codemode.Frame{Type: codemode.InitialResponse, ID: new(id), Result: &codemode.WireResult{Status: "error", Message: "initial observation failed"}}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "store journal failure",
			respond: func(t *testing.T, peer *runtimetesting.CodeModePeer, id int64, owner sessionstore.Owner, store *sessionstore.Store) {
				if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_conversation SET owner=$2 WHERE id=$1`, owner.ConversationID, "00000000-0000-4000-8000-000000000001"); err != nil {
					t.Fatal(err)
				}
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "error", Message: "host admission rejected"}}); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)"}`}
			store, owner, runtime, live, _, peer := newCodeModeAdvanceFixture(t, call)
			session, err := store.GetSessionForConversation(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			advanceDone := make(chan error, 1)
			go func() {
				_, err := advanceFixture(t, runtime, owner, live, session)
				advanceDone <- err
			}()
			request := runtimetesting.ReceiveCodeOperationRequest(t, peer, live.code.ID(), "session/execute")
			test.respond(t, peer, request.ID, owner, store)
			select {
			case err := <-advanceDone:
				if err == nil {
					t.Fatal("operational host or journal failure became a tool output")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("advance did not return after the operational failure")
			}
			var pending bool
			if err := store.DB().QueryRowContext(t.Context(), `SELECT pending_intent_id IS NOT NULL FROM sampler_conversation WHERE id=$1`, owner.ConversationID).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if !pending {
				t.Fatal("operational failure cleared the cell intent")
			}
		})
	}
}

func assertToolResultSucceeded(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, callID string, want bool) {
	t.Helper()
	var sessionID string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT id FROM sampler_session WHERE conversation_id=$1`, owner.ConversationID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), sessionID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		completed := entry.GetEvent().GetItemCompleted()
		if completed == nil || completed.GetItemId() != callID {
			continue
		}
		if len(entry.GetEvent().GetSourceSequences()) == 0 {
			t.Fatalf("tool result for %q has no cell result evidence", callID)
		}
		if completed.GetTool() == nil || completed.GetTool().GetSucceeded() != want {
			t.Fatalf("tool result for %q = %+v, want succeeded=%t", callID, completed.GetOutcome(), want)
		}
		return
	}
	t.Fatalf("no completed tool result for %q", callID)
}

func newCodeModeAdvanceFixture(t *testing.T, call protocol.ToolInvocation) (*sessionstore.Store, sessionstore.Owner, *Driver, *liveHost, *CodeMode, *runtimetesting.CodeModePeer) {
	t.Helper()
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	manager, peers := newFakeCodeModeManager(t)
	manager.store = store
	code, err := manager.OpenSession(t.Context(), session.ConversationID, owner, &executor.Executor{})
	if err != nil {
		t.Fatal(err)
	}
	if call.Name == "wait" {
		var input struct {
			CellID    string `json:"cell_id"`
			Terminate bool   `json:"terminate"`
		}
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			t.Fatal(err)
		}
		input.CellID = code.CellHandle("cell")
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		call.Input = string(encoded)
	}
	storetest.AppendModelToolCall(t, store, owner, call)
	execEncoding := protocol.ExecEncodingJSON
	if call.Name == "wait" {
		execEncoding = protocol.ExecEncodingFreeform
	}
	settings := samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String("https://provider.invalid"), Auth: testsupport.BearerAuth("fixture-credential")},
		},
		Models: map[string]*samplerconfig.Model{
			"fixture-model": {
				Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()},
				ExecToolEncoding: testsupport.ExecToolEncoding(execEncoding), ReasoningEfforts: []string{""},
			},
		},
		RpcTimeout: durationpb.New(2 * time.Second),
	})}
	runtime := &Driver{store: store, settings: settings, providerClients: samplersettings.NewProviderClients(settings.Connections), codeHost: manager, slot: testSlot{}}
	return store, owner, runtime, &liveHost{code: code, executor: &executor.Executor{}}, code, peers()[0]
}

func advanceWithFakeOperation(
	t *testing.T,
	runtime *Driver,
	live *liveHost,
	code *CodeMode,
	peer *runtimetesting.CodeModePeer,
	wantMethod string,
	respond func(int64),
) (sessionstore.TurnResult, error) {
	t.Helper()
	type outcome struct {
		result sessionstore.TurnResult
		err    error
	}
	done := make(chan outcome, 1)
	session, err := runtime.store.GetSessionForConversation(t.Context(), code.owner)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		result, err := advanceFixture(t, runtime, code.owner, live, session)
		done <- outcome{result: result, err: err}
	}()
	// advance has no deadline for issuing the operation; its durable writes before the request can
	// take seconds on a loaded executor. Wait for the request or for advance itself. A wedge ends at the
	// test timeout, whose goroutine dump shows where advance is blocked.
	request, issued := runtimetesting.ReceiveCodeOperationRequestBefore(t, peer, code.ID(), wantMethod, done)
	if !issued {
		t.Fatalf("advance returned before issuing %s", wantMethod)
	}
	respond(request.ID)
	finished := <-done
	return finished.result, finished.err
}

// runtimetesting.ReceiveCodeOperationRequest returns the next request for method; an empty sessionID matches
// any logical session, which lets a test learn the ID the host manager allocated.
func receiveOperationRequest(t *testing.T, peer *runtimetesting.CodeModePeer, sessionID string) int64 {
	t.Helper()
	return runtimetesting.ReceiveCodeOperationRequest(t, peer, sessionID, "session/wait").ID
}

func TestCodeModeHostFailureFansOutThenRestartsWithoutReplay(t *testing.T) {
	manager, peers := newFakeCodeModeManager(t)
	first := openFakeSession(t, manager, "conversation-a")
	second := openFakeSession(t, manager, "conversation-b")
	oldSessionID := first.ID()
	peer := peers()[0]

	requestDone := make(chan error, 2)
	for _, runtime := range []*CodeMode{first, second} {
		go func(runtime *CodeMode) {
			_, err := runtime.Request(context.Background(), codemode.SessionOperation{Method: "session/wait", SessionID: runtime.ID()}, false)
			requestDone <- err
		}(runtime)
	}
	seenWaits := 0
	deadline := time.After(3 * time.Second)
	for seenWaits < 2 {
		select {
		case frame := <-peer.Frames:
			if frame.Operation.Method == "session/wait" {
				seenWaits++
			}
		case <-deadline:
			t.Fatal("both sessions did not issue their pending requests")
		}
	}
	peer.Crash()
	for i := 0; i < 2; i++ {
		select {
		case err := <-requestDone:
			if err == nil {
				t.Fatal("request succeeded after host failure")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("host failure did not notify a pending session request")
		}
	}
	if first.Err() == nil || second.Err() == nil {
		t.Fatalf("host failure was not broadcast to attached sessions: A=%v B=%v", first.Err(), second.Err())
	}

	third := openFakeSession(t, manager, "conversation-a")
	if third.ID() == oldSessionID {
		t.Fatalf("restarted host reused uncertain protocol session ID %q", oldSessionID)
	}
	if got := len(peers()); got != 2 {
		t.Fatalf("host starts after recovery=%d, want two total", got)
	}
	var reopened, replayedWait bool
	secondPeer := peers()[1]
	deadline = time.After(3 * time.Second)
	for !reopened {
		select {
		case frame := <-secondPeer.Frames:
			switch frame.Operation.Method {
			case "session/open":
				reopened = true
			case "session/wait":
				replayedWait = true
			}
		case <-deadline:
			t.Fatal("restarted host did not open the new logical session")
		}
	}
	if replayedWait {
		t.Fatal("runtime replayed an operation whose prior outcome was uncertain")
	}
	if err := third.Detach(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestForegroundObservationYieldsOnlyWhenTheHostAcknowledgesIt(t *testing.T) {
	for _, test := range []struct {
		name        string
		acknowledge []string
		next        string
	}{
		{name: "acknowledged", acknowledge: []string{codemode.YieldObservationCapability}, next: "operation/yield"},
		// Without the capability the input waits for the observation; the request ends uncancelled.
		{name: "not acknowledged", next: "operation/cancel"},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, peers := newFakeCodeModeManager(t, test.acknowledge...)
			code := openFakeSession(t, manager, "conversation")
			peer := peers()[0]
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				_, _ = code.Request(ctx, codemode.SessionOperation{Method: "session/wait", SessionID: code.ID()}, false)
				close(done)
			}()
			id := receiveOperationRequest(t, peer, code.ID())
			channeltest.ReceiveWithin(t, 3*time.Second, code.ForegroundStarted(), "foreground entry on wait")
			sent, err := code.YieldForeground(ctx)
			if err != nil || sent != (test.next == "operation/yield") {
				t.Fatalf("yield sent=%v err=%v", sent, err)
			}
			cancel()
			<-done
			select {
			case frame := <-peer.Frames:
				if frame.Type != test.next || frame.ID != id {
					t.Fatalf("frame after the wait request=%+v, want %s id=%d", frame, test.next, id)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no frame followed the wait request")
			}
		})
	}
}

type blockingStampJournal struct {
	codeJournal
	atStamp    chan struct{}
	allowStamp chan struct{}
}

func (j blockingStampJournal) StampHost(ctx context.Context, instanceID string) error {
	close(j.atStamp)
	<-j.allowStamp
	return j.codeJournal.StampHost(ctx, instanceID)
}

// The fake child proxies its stdio to the test peer, exercising the real process lifecycle.
func TestCodeModeObservationBudgetsBoundWedgedHostWithoutExpiringCaller(t *testing.T) {
	for _, phase := range []string{"execute_ack", "execute_observation", "wait_observation"} {
		t.Run(phase, func(t *testing.T) {
			store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
			manager, peers := newFakeCodeModeManagerWithBudgets(t, 2*time.Second, 20*time.Millisecond)
			manager.store = store
			code, err := manager.OpenSession(t.Context(), session.ConversationID, owner, &executor.Executor{})
			if err != nil {
				t.Fatal(err)
			}
			if phase == "wait_observation" {
				if err := store.CellResult(t.Context(), owner, code.CellHandle("cell-fixture"), executionstate.CellLive); err != nil {
					t.Fatal(err)
				}
			}
			peer := peers()[0]
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			execute := phase != "wait_observation"
			var request codemode.Operation = codemode.WaitOperation{
				SessionOperation: codemode.SessionOperation{Method: "session/wait", SessionID: code.ID()},
				Request:          codemode.WaitRequest{CellID: "cell-fixture", YieldTimeMS: 9007199254740991},
			}
			method := "session/wait"
			if execute {
				method = "session/execute"
				request = codemode.ExecuteOperation{
					SessionOperation: codemode.SessionOperation{Method: method, SessionID: code.ID()},
					Request:          codemode.ExecuteRequest{ToolCallID: "call-fixture", Source: "await new Promise(() => {})", YieldTimeMS: 9007199254740991},
				}
			}
			finished := make(chan error, 1)
			go func() { _, err := code.Request(ctx, request, execute); finished <- err }()
			sent := runtimetesting.ReceiveCodeOperationRequest(t, peer, code.ID(), method)
			var wire struct {
				Request struct {
					YieldTimeMS int `json:"yield_time_ms"`
				} `json:"request"`
			}
			if err := json.Unmarshal(sent.Request, &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Request.YieldTimeMS != 20 {
				t.Fatalf("forwarded yield=%d, want 20ms", wire.Request.YieldTimeMS)
			}
			if phase == "execute_observation" {
				value, err := json.Marshal(codemode.HostResponse{Type: "execution/started", CellID: "cell-fixture"})
				if err != nil {
					t.Fatal(err)
				}
				if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: &sent.ID, Result: &codemode.WireResult{Status: "ok", Value: value}}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-finished:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("request error=%v", err)
				}
				if ctx.Err() != nil {
					t.Fatalf("caller expired: %v", ctx.Err())
				}
			case <-ctx.Done():
				// The phase budgets bound this request at about 3x rpcTimeout plus journal writes; show
				// where it is still blocked.
				var stacks strings.Builder
				_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
				t.Fatalf("request did not respect phase budget; goroutines:\n%s", stacks.String())
			}
			if phase != "execute_ack" {
				state, err := store.ExecutionState(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				if len(state.Cells) != 1 || state.Cells[0].ID != code.CellHandle("cell-fixture") || state.Cells[0].Status != executionstate.CellLive {
					t.Fatalf("observation timeout changed live cell: %+v", state.Cells)
				}
			}
			select {
			case signal := <-peer.Frames:
				if signal.Type != "operation/cancel" || signal.ID != sent.ID {
					t.Fatalf("timeout signal=%+v", signal)
				}
			case <-ctx.Done():
				t.Fatal("no cancellation signal")
			}
		})
	}
}

func newFakeCodeModeManagerWithLogDirectory(t *testing.T, rpcTimeout, maxYieldTime time.Duration, acknowledge ...string) (*CodeModeHost, func() []*runtimetesting.CodeModePeer, string) {
	t.Helper()
	manager, peers, directory := runtimetesting.NewCodeModeManager(t, rpcTimeout, maxYieldTime, integrationDatabase.DumpWaitSnapshot, acknowledge...)
	return NewCodeModeHost(manager, nil, nil, true, storetest.Settings().Tools()), peers, directory
}

func TestOneAdvanceSamplesExecutesAndResamples(t *testing.T) {
	ctx := t.Context()
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	admitProviderCommand(t, store, owner, session.ID, "turn", false)
	manager, peers := newFakeCodeModeManager(t)
	manager.store = store
	code, err := manager.OpenSession(ctx, session.ConversationID, owner, &executor.Executor{})
	if err != nil {
		t.Fatal(err)
	}
	defer code.Detach(ctx)
	if err := store.StampCodeHostInstance(ctx, owner, manager.InstanceID()); err != nil {
		t.Fatal(err)
	}
	settings := fixtureSettings()
	settings.Models[session.Model] = settings.Models["test-model"]
	runtime := &Driver{store: store, settings: settings, codeHost: manager, slot: testSlot{}}
	requests := serveToolContinuation(t, runtime, true)
	peer := peers()[0]
	result, err := advanceWithFakeOperation(t, runtime, &liveHost{code: code}, code, peer, "session/execute", func(id int64) {
		completeFakeExecution(t, peer, id)
	})
	if err != nil || result != sessionstore.TurnSample || requests.Load() != 2 {
		t.Fatalf("advance=%q err=%v requests=%d", result, err, requests.Load())
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil || conversation.Pending != nil || !conversation.Transcript.TurnComplete() {
		t.Fatalf("expected complete turn after one advance: %v", err)
	}
}

func TestCodeModeFramesAreJournaledOnlyWhenEnabled(t *testing.T) {
	for _, frames := range []bool{true, false} {
		t.Run(fmt.Sprintf("frames=%t", frames), func(t *testing.T) {
			ctx := t.Context()
			store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
			admitProviderCommand(t, store, owner, session.ID, "turn", false)
			manager, peers := newFakeCodeModeManager(t)
			manager.store, manager.journalFrames = store, frames
			code, err := manager.OpenSession(ctx, session.ConversationID, owner, &executor.Executor{})
			if err != nil {
				t.Fatal(err)
			}
			defer code.Detach(ctx)
			if err := store.StampCodeHostInstance(ctx, owner, manager.InstanceID()); err != nil {
				t.Fatal(err)
			}
			settings := fixtureSettings()
			settings.Models[session.Model] = settings.Models["test-model"]
			runtime := &Driver{store: store, settings: settings, codeHost: manager, slot: testSlot{}}
			serveToolContinuation(t, runtime, true)
			peer := peers()[0]
			if _, err := advanceWithFakeOperation(t, runtime, &liveHost{code: code}, code, peer, "session/execute", func(id int64) {
				completeFakeExecution(t, peer, id)
			}); err != nil {
				t.Fatal(err)
			}
			boundaries := map[string]int{}
			for after := uint64(0); ; {
				entries, err := store.Events(ctx, session.ID, after, 256)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) == 0 {
					break
				}
				for _, entry := range entries {
					if boundary := entry.GetEvent().GetBoundaryRecord(); boundary != nil {
						boundaries[boundary.GetBoundary()]++
					}
					after = entry.GetCursor()
				}
			}
			if (boundaries["javascript"] > 0) != frames || boundaries["cell"] == 0 {
				t.Fatalf("frames=%t boundary records=%v", frames, boundaries)
			}
		})
	}
}

func completeFakeExecution(t *testing.T, peer *runtimetesting.CodeModePeer, id int64) {
	t.Helper()
	started, err := json.Marshal(codemode.HostResponse{Type: "execution/started", CellID: "first-cell"})
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.Send(codemode.Frame{Type: codemode.Response, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: started}}); err != nil {
		t.Fatal(err)
	}
	observation := json.RawMessage(`{"Result":{"cell_id":"first-cell","content_items":[{"type":"input_text","text":"output-from-execution"}]}}`)
	if err := peer.Send(codemode.Frame{Type: codemode.InitialResponse, ID: new(id), Result: &codemode.WireResult{Status: "ok", Value: observation}}); err != nil {
		t.Fatal(err)
	}
}

type settlementDrainSlot struct {
	testSlot
	lockConversation func()
	drain            chan struct{}
}

func (slot settlementDrainSlot) Drain() <-chan struct{} {
	slot.lockConversation()
	return slot.drain
}

func TestDrainWhileToolSettlementWaitsForConversation(t *testing.T) {
	for _, keepLive := range []bool{false, true} {
		t.Run(fmt.Sprintf("live=%t", keepLive), func(t *testing.T) {
			ctx := t.Context()
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)"}`}
			store, owner, runtime, live, code, peer := newCodeModeAdvanceFixture(t, call)
			session, err := store.GetSessionForConversation(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			const command = "drain-turn"
			startTurnForStore(t, store, session, owner, command)
			if keepLive {
				if err := store.CellResult(ctx, owner, code.CellHandle("background"), executionstate.CellLive); err != nil {
					t.Fatal(err)
				}
			}
			requests := serveToolContinuation(t, runtime, false)

			// Take the row lock when the driver checks the drain channel after the host
			// operation, so the host's own journal writes can finish first.
			gate, err := store.DB().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			blocker := postgres.BackendPID(t, ctx, gate)
			drain := make(chan struct{})
			runtime.slot = settlementDrainSlot{drain: drain, lockConversation: sync.OnceFunc(func() {
				if _, err := gate.ExecContext(ctx, `SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE`, owner.ConversationID); err != nil {
					t.Error(err)
				}
			})}
			result, err := advanceWithFakeOperation(t, runtime, live, code, peer, "session/execute", func(id int64) {
				completeFakeExecution(t, peer, id)
				eventually.Within(t, 10*time.Second, func() (bool, string) {
					var blocked bool
					if err := store.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='sampler.finish' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
						t.Fatal(err)
					}
					return blocked, "tool settlement did not reach the conversation lock"
				})
				close(drain)
				if err := gate.Commit(); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || result != sessionstore.TurnCell || requests.Load() != 0 {
				t.Fatalf("advance=%q err=%v requests=%d, want settled cell only", result, err, requests.Load())
			}
			assertToolResultSucceeded(t, store, owner, call.CallID, true)
			release, err := runtime.drainReleases(ctx, session.ID, owner, new(command), new(bool))
			if err != nil || release == keepLive {
				t.Fatalf("release=%t, live=%t err=%v", release, keepLive, err)
			}
		})
	}
}

// A standalone call only needs its continuation. With issueCall the same
// server also supplies the original model request to execute the tool.
func serveToolContinuation(t *testing.T, runtime *Driver, issueCall bool) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		item := `{"type":"custom_tool_call","id":"ctc_1","status":"completed","call_id":"first","name":"exec","input":"text(1)"}`
		if !issueCall || n > 1 {
			if issueCall && (n != 2 || strings.Count(string(body), "output-from-execution") != 1) {
				t.Errorf("request %d should contain one result: %s", n, body)
			}
			item = `{"type":"message","id":"msg_2","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, wiretest.SSEEventStream(
			fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, item),
			fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","output":[%s]}}`, n, item),
		))
	}))
	t.Cleanup(server.Close)

	runtime.settings.Connections["provider"].BaseUrl = proto.String(server.URL)
	runtime.providerClients = samplersettings.NewProviderClients(runtime.settings.Connections)
	return &requests
}
