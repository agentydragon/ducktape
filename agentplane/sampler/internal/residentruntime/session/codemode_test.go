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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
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
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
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
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(await tools.exec_command({cmd:'fixture'}))","yield_time_ms":0}`}
			store, session, owner, runtime, code := newPoolAdvanceFixture(t, call)
			ctx := t.Context()
			startTurnForStore(t, store, session, owner, "turn-1")
			requests := serveToolContinuation(t, runtime, false)
			invocations := make(chan string, 2)
			code.invokeTool = func(_ context.Context, name string, input json.RawMessage) (any, error) {
				invocations <- name + ":" + string(input)
				return json.RawMessage(payload), nil
			}
			intent, callbacks := beginFixturePoolExec(t, runtime, code)
			reply := callbacks.settle(t, &codemodepb.InvokeTool{Name: "exec_command", ArgumentsJson: []byte(payload)})
			if string(reply.GetToolResultJson()) != payload {
				t.Fatalf("nested result = %v, want %s", reply, payload)
			}
			// Echo as a JSON string, as text() does for a tool object.
			callbacks.finishWithText(t, payload)
			session, err := store.GetSessionForConversation(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if resumed, err := runtime.resumePoolExec(ctx, owner, intent); err != nil || !resumed {
				t.Fatalf("resume = %v, %v", resumed, err)
			}
			turnResult, err := advanceFixture(t, runtime, owner, session)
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

func TestBindExecutorDoesNotReadTranscript(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.AppendInput(t.Context(), owner, "retained input"); err != nil {
		t.Fatal(err)
	}
	driver := &Driver{store: store, settings: fixtureSettings(), newExecutor: executor.New}
	// Executor setup runs on the resident context, without the turn's transcript checkpoint.
	if _, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_content RENAME TO unavailable_content`); err != nil {
		t.Fatal(err)
	}
	exec, closeTransport, err := driver.bindExecutor(t.Context(), owner, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := closeTransport(); err != nil {
		t.Fatal(err)
	}
	if exec == nil {
		t.Fatal("expected executor")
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
		{"configured default", `{"code":"text('fixture result')","yield_time_ms":20000}`, true},
		{"explicit override", `{"code":"text('fixture result')","yield_time_ms":20000,"max_output_tokens":100}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "budget-test", Input: test.input}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			runtime.settings.ToolBudgets.CodeModeDefaultOutputTokens = new(int32(5))
			rawText := strings.Repeat("fixture output ", 15)
			result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
				claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, rawText)
			})
			if err != nil || result != sessionstore.TurnCell {
				t.Fatalf("advance=(%q, %v), want completed tool output", result, err)
			}
			item := lastFixtureToolOutput(t, store, owner)
			if !item.IsToolOutput() || item.CallID != call.CallID || len(item.Output) != 2 {
				t.Fatalf("unexpected tool output: %+v", item)
			}
			if actual := item.Output[1].Text; test.wantTruncation {
				if !strings.Contains(actual, "Warning: truncated output") || strings.Contains(actual, rawText) {
					t.Fatalf("configured default did not truncate pool output: %q", actual)
				}
			} else if actual != rawText {
				t.Fatalf("per-call override changed output: %q", actual)
			}
		})
	}
}

func TestRejectedPoolExecPreservesLiveWorkAndNextExec(t *testing.T) {
	ctx := t.Context()
	call := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "rejected-call", Input: `{"code":""}`,
	}
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
	background := newFixturePoolTools(t, tools)
	if err := background.worker.StoreValue(ctx, background.claim, "retained", []byte(`"retained"`)); err != nil {
		t.Fatal(err)
	}
	assertRejectedPoolCall(t, runtime, owner, session, call.CallID, "Error:")
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell WHERE session_id=$1`, session.ID); count != 1 {
		t.Fatalf("rejected exec scheduled a worker: %d cells, want only the background cell", count)
	}
	assertFixtureCellStillLive(t, store, owner, background.handle)

	next := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "next-call",
		Input: `{"code":"text(load('retained'))","yield_time_ms":20000}`,
	}
	storetest.AppendModelToolCall(t, store, owner, next)
	result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		cell := claimFixtureAdvanceCell(t, runtime, tools)
		value, err := cell.worker.LoadValue(ctx, cell.claim, "retained")
		if err != nil || string(value) != `"retained"` {
			t.Fatalf("next worker read saved value %s, %v", value, err)
		}
		text, err := strconv.Unquote(string(value))
		if err != nil {
			t.Fatal(err)
		}
		cell.finishWithText(t, text)
	})
	if err != nil || result != sessionstore.TurnCell {
		t.Fatalf("next exec advance=(%q, %v), want successful tool output", result, err)
	}
	if output := lastFixtureToolOutput(t, store, owner); output.CallID != next.CallID || len(output.Output) < 2 || output.Output[len(output.Output)-1].Text != "retained" {
		t.Fatalf("next exec did not use the same Session's stored value: %+v", output)
	}
	assertToolResultSucceeded(t, store, owner, next.CallID, true)
	assertFixtureCellStillLive(t, store, owner, background.handle)
}

func TestPoolWaitAndTerminateRejectUnknownCellWithoutChangingOtherWork(t *testing.T) {
	for _, terminate := range []bool{false, true} {
		t.Run(fmt.Sprintf("terminate=%t", terminate), func(t *testing.T) {
			call := protocol.ToolInvocation{
				Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "wait-call",
				Input: fmt.Sprintf(`{"cell_id":"unknown-cell","terminate":%t}`, terminate),
			}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			background := newFixturePoolTools(t, tools)
			assertRejectedPoolCall(t, runtime, owner, session, call.CallID, "cell_id is unknown or expired")
			assertFixtureCellStillLive(t, store, owner, background.handle)
			if err := background.worker.Renew(t.Context(), background.claim, time.Minute); err != nil {
				t.Fatalf("unrelated cell lost its worker claim: %v", err)
			}
		})
	}
}

func assertRejectedPoolCall(t *testing.T, runtime *Driver, owner sessionstore.Owner, session *sessionstore.Session, callID, message string) {
	t.Helper()
	result, err := advanceFixture(t, runtime, owner, session)
	if err != nil || result != sessionstore.TurnCell {
		t.Fatalf("rejected call advance=(%q, %v), want model-visible tool output", result, err)
	}
	output := lastFixtureToolOutput(t, runtime.store, owner)
	if !output.IsToolOutput() || output.CallID != callID || len(output.Output) != 1 || !strings.Contains(output.Output[0].Text, message) {
		t.Fatalf("rejected call output=%+v, want %q", output, message)
	}
	assertToolResultSucceeded(t, runtime.store, owner, callID, false)
	var matches int
	for _, intent := range storetest.CellIntents(t, runtime.store, owner.ConversationID) {
		if intent.Request.GetCall().GetCallId() != callID {
			continue
		}
		matches++
		evidence := intent.Result.GetOutput()
		if evidence == nil || evidence.Dispatched == nil || evidence.GetDispatched() || evidence.GetHostError() != nil {
			t.Fatalf("rejected call made an unverified dispatch or host claim: %v", evidence)
		}
	}
	if matches != 1 {
		t.Fatalf("rejected call %q has %d cell intents, want 1", callID, matches)
	}
}

func lastFixtureToolOutput(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner) responses.Item {
	t.Helper()
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if conversation.Pending != nil || len(items) < 2 {
		t.Fatalf("advance left pending work or no output: pending=%+v items=%+v", conversation.Pending, items)
	}
	return items[len(items)-1]
}

func assertFixtureCellStillLive(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, handle string) {
	t.Helper()
	state, err := store.ReadCodeModeCell(t.Context(), owner, handle, 1)
	if err != nil || state.Finished || state.Expired || state.Collected || state.ReadSeq != 0 {
		t.Fatalf("unrelated cell %q changed lifecycle or cursor: %+v, %v", handle, state, err)
	}
}

func TestCodeModeOperationalFailuresDoNotBecomeToolOutputs(t *testing.T) {
	for _, name := range []string{"observation cancelled", "malformed durable event", "owner lost during observation"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			var check func(error) bool
			advanceCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			var result sessionstore.TurnResult
			var advanceErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				result, advanceErr = runtime.advanceWithoutInterrupts(advanceCtx, owner, session)
			}()
			cell := claimFixtureAdvanceCell(t, runtime, tools)
			switch name {
			case "observation cancelled":
				check = func(err error) bool { return errors.Is(err, context.Canceled) }
				cancel()
			case "malformed durable event":
				check = func(err error) bool { return err != nil && strings.Contains(err.Error(), "decode Code Mode event") }
				cell.appendText(t, "fixture output")
				tx, err := store.DB().BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.ExecContext(ctx, `UPDATE code_mode_cell_event SET event_proto=$3 WHERE session_id=$1 AND cell_id=$2`, session.ID, cell.handle, []byte{0xff}); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.ExecContext(ctx, `SELECT pg_notify('code_mode_cell_activity', $1)`, session.ID); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			case "owner lost during observation":
				check = func(err error) bool { return errors.As(err, new(*sessionstore.LostOwnershipError)) }
				if err := store.Release(ctx, owner); err != nil {
					t.Fatal(err)
				}
				cell.finishWithText(t, "still owned by the pool")
			}
			select {
			case <-done:
				if !check(advanceErr) || result != "" {
					t.Fatalf("operational failure became a tool output: advance=(%q, %v)", result, advanceErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("advance did not return after the operational failure")
			}
			if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_conversation c
				JOIN sampler_intent i ON i.id=c.pending_intent_id
				WHERE c.id=$1 AND i.effect_kind='cell' AND i.result_proto IS NULL`, owner.ConversationID); count != 1 {
				t.Fatal("operational failure cleared or settled the cell intent")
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

func TestPoolAdvanceSamplesExecutesAndResamples(t *testing.T) {
	ctx := t.Context()
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, protocol.ToolInvocation{})
	admitProviderCommand(t, store, owner, session.ID, "turn", false)
	runtime.settings.Models[session.Model].ExecToolEncoding = testsupport.ExecToolEncoding(protocol.ExecEncodingFreeform)
	requests := serveToolContinuation(t, runtime, true)
	if result, err := advanceFixture(t, runtime, owner, session); err != nil || result != sessionstore.TurnSample || requests.Load() != 1 {
		t.Fatalf("first advance=%q err=%v requests=%d", result, err, requests.Load())
	}
	session, err := store.GetSessionForConversation(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, "output-from-execution")
	}); err != nil || result != sessionstore.TurnCell || requests.Load() != 1 {
		t.Fatalf("cell advance=%q err=%v requests=%d", result, err, requests.Load())
	}
	if result, err := advanceFixture(t, runtime, owner, session); err != nil || result != sessionstore.TurnSample || requests.Load() != 2 {
		t.Fatalf("continuation advance=%q err=%v requests=%d", result, err, requests.Load())
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil || conversation.Pending != nil || !conversation.Transcript.TurnComplete() {
		t.Fatalf("expected complete turn after resampling: %v", err)
	}
	assertToolResultSucceeded(t, store, owner, "first", true)
}

func TestPoolCellJournalsResultWithoutStdioFrames(t *testing.T) {
	ctx := t.Context()
	call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "journal-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
	var handle string
	if result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		cell := claimFixtureAdvanceCell(t, runtime, tools)
		handle = cell.handle
		cell.finishWithText(t, "durable output")
	}); err != nil || result != sessionstore.TurnCell {
		t.Fatalf("advance=(%q, %v), want completed tool output", result, err)
	}
	entries, err := store.Events(ctx, session.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	cellRecords := 0
	for _, entry := range entries {
		switch entry.GetEvent().GetBoundaryRecord().GetBoundary() {
		case "javascript":
			t.Fatal("pool cell wrote a stdio frame")
		case "cell":
			cellRecords++
		}
	}
	if cellRecords == 0 {
		t.Fatal("pool cell did not write a cell boundary")
	}
	assertToolResultSucceeded(t, store, owner, call.CallID, true)
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell
		WHERE session_id=$1 AND cell_id=$2 AND read_event_seq=2`, session.ID, handle); count != 1 {
		t.Fatal("tool result did not acknowledge both durable worker events")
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
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			const command = "drain-turn"
			startTurnForStore(t, store, session, owner, command)
			session, err := store.GetSessionForConversation(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if keepLive {
				newFixturePoolTools(t, tools)
			}
			requests := serveToolContinuation(t, runtime, false)

			// Take the row lock when the driver checks the drain channel after the pool
			// observation, so the worker events can commit first.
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
			result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
				claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, "output-from-execution")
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
		item := `{"type":"custom_tool_call","id":"ctc_1","status":"completed","call_id":"first","name":"exec","input":"// @exec: {\"yield_time_ms\":20000}\ntext(1)"}`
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
