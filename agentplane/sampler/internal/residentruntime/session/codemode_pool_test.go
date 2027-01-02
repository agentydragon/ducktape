package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestPoolWaitCommitsCursorAndOutputCredit(t *testing.T) {
	ctx := t.Context()
	const handle = "fixture-opaque-pool-handle"
	const partial = "fixture durable output"
	call := protocol.ToolInvocation{
		Name: "exec", Encoding: protocol.ExecEncodingJSON, CallID: "fixture-pool-wait",
		Input: fmt.Sprintf(`{"cell_id":%q,"yield_time_ms":0}`, handle),
	}
	store, session, owner, runtime, _ := newPoolAdvanceFixture(t, call)
	originIntent := uuid.NewString()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES ($1,$2,$3,'cell','','')`, originIntent, owner.ConversationID, owner.Generation)
	if err := store.ScheduleCodeModeCell(ctx, owner, handle, originIntent, &codemodepb.CellStart{
		Source: "text('fixture')",
		Limits: &codemodepb.CellLimits{
			HeapBytes: 1024, ExternalBytes: 1024, RunTime: durationpb.New(time.Minute),
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
		},
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}
	worker := codestore.New(store.DB())
	claim, err := worker.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	if _, err := worker.Append(ctx, claim, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: partial}}}},
	}, 512); err != nil {
		t.Fatal(err)
	}
	if err := worker.Finish(ctx, claim, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, 512); err != nil {
		t.Fatal(err)
	}

	if result, err := advanceFixture(t, runtime, owner, nil, session); err != nil || result != "cell" {
		t.Fatalf("advance = %q, %v; want committed tool reply", result, err)
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	reply := items[len(items)-1]
	if reply.CallID != call.CallID || len(reply.Output) < 2 ||
		!strings.Contains(reply.Output[0].Text, "Script completed") || !strings.Contains(reply.Output[1].Text, partial) {
		t.Fatalf("pool reply = %+v", reply)
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell
		WHERE session_id=$1 AND cell_id=$2 AND unread_output_bytes=0 AND read_event_seq=2`, session.ID, handle); count != 1 {
		t.Fatal("committing the tool reply did not advance the pool cursor and free its output credit")
	}
}

func TestPoolWaitDoesNotFallBackWhenSessionIsMissing(t *testing.T) {
	ctx := t.Context()
	store := storetest.New(t, integrationDatabase)
	conversationID := uuid.NewString()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, conversationID)
	owner, err := store.Claim(ctx, conversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	runtime := Driver{store: store, poolRead: &CodeModePoolReader{
		Observer: codemodepool.NewObserver(store, nil, 1), MaxEventWindow: 1,
	}}
	call := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "fixture-missing-session",
		Input: `{"cell_id":"fixture-unknown-handle","yield_time_ms":0}`,
	}
	// No legacy host should be consulted when the Session lookup itself failed.
	if _, err := runtime.invokeCodeMode(ctx, owner, nil, "fixture-model-intent", call); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("wait for missing Session = %v, want missing", err)
	}
}

func TestPoolExecContinuesThroughOwnerChange(t *testing.T) {
	ctx := t.Context()
	original := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "fixture-pool-origin",
		Input: `{"code":"text('fixture durable exec')","yield_time_ms":0}`,
	}
	store, _, owner, runtime, tools := newPoolAdvanceFixture(t, original)
	intent, callbacks := beginFixturePoolExec(t, runtime, tools)

	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	successor, err := store.Claim(ctx, owner.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CheckRecovery(ctx, successor); err != nil {
		t.Fatalf("the durable pending origin should be recoverable: %v", err)
	}
	const partial = "fixture output from existing pool worker"
	callbacks.finishWithText(t, partial)
	if resumed, err := runtime.resumePoolExec(ctx, successor, intent); err != nil || !resumed {
		t.Fatalf("resume exec = %v, %v", resumed, err)
	}
	conversation, err := store.Read(ctx, successor)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	reply := items[len(items)-1]
	if reply.CallID != original.CallID || len(reply.Output) < 2 || !strings.Contains(reply.Output[1].Text, partial) {
		t.Fatalf("recovered reply = %+v", reply)
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell WHERE origin_intent_id=$1`, intent); count != 1 {
		t.Fatalf("recovery scheduled another worker: %d rows", count)
	}
}

func beginFixturePoolExec(t *testing.T, runtime *Driver, tools *CodeMode) (string, fixturePoolTools) {
	t.Helper()
	ctx, store, owner := t.Context(), runtime.store, tools.owner
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	calls, err := conversation.Transcript.PendingCalls()
	if err != nil || len(calls) != 1 {
		t.Fatalf("pending model calls = %+v, %v", calls, err)
	}
	intent, _, err := store.Begin(ctx, owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: &calls[0]}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := runtime.invokeCodeMode(ctx, owner, tools, intent, calls[0])
	if err != nil || len(first.Output) == 0 || !strings.Contains(first.Output[0].Text, poolCellHandle(intent)) {
		t.Fatalf("exec reply = %+v, %v", first, err)
	}
	worker := codestore.New(store.DB())
	claim, err := worker.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("worker claim = %+v, %v", claim, err)
	}

	return intent, fixturePoolTools{handle: claim.ID, runtime: runtime, tools: tools, worker: worker, claim: claim}
}

func newPoolAdvanceFixture(t *testing.T, call protocol.ToolInvocation) (*sessionstore.Store, *sessionstore.Session, sessionstore.Owner, *Driver, *CodeMode) {
	t.Helper()
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	storetest.AppendModelToolCall(t, store, owner, call)
	config := testsupport.WithCodeModePoolLimits(testsupport.Settings())
	model := testsupport.ResponsesModel()
	model.ExecToolEncoding = testsupport.ExecToolEncoding(protocol.ExecEncodingJSON)
	config.Models = map[string]*samplerconfig.Model{session.Model: model}
	config.CodeModeCellLimits = fixturePoolLimits()
	cfg := settings.Settings{Settings: config}
	runtime := &Driver{
		store: store, settings: cfg, slot: testSlot{},
		poolRead: &CodeModePoolReader{Observer: codemodepool.NewObserver(store, nil, 4), MaxEventWindow: 8},
	}
	tools, err := NewCodeModeToolBinder(store, nil, cfg.Tools()).Bind(t.Context(), owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	return store, session, owner, runtime, tools
}

func TestPoolWorkerToolReplyCommitsWithoutLegacyProtocol(t *testing.T) {
	invocations := 0
	reply := settleFixturePoolTool(t, "fixture_tool", func(_ context.Context, name string, input json.RawMessage) (any, error) {
		invocations++
		if name != "fixture_tool" || string(input) != `{"fixture":true}` {
			t.Fatalf("nested invocation = %s %s", name, input)
		}
		return "fixture nested result", nil
	})
	if invocations != 1 || len(reply.GetToolResultJson()) == 0 {
		t.Fatalf("invocations = %d, reply = %v; want one invocation and a tool result", invocations, reply)
	}
}

func TestPoolWorkerGetsUnsupportedToolRejection(t *testing.T) {
	reply := settleFixturePoolTool(t, "fixture_unsupported", (&executor.Executor{}).Invoke)
	if got := reply.GetError(); got != `unsupported nested tool "fixture_unsupported"` {
		t.Fatalf("reply = %v; want the rejection before dispatch", reply)
	}
}

func TestPoolCallbackSettlesWhileLegacyHostReconnects(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	store, dsn := storetest.NewWithDSN(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	owner, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	host, peers := newFakeCodeModeManager(t)
	host.store = store
	managerSettings := fixtureSettings()
	managerSettings.Settings.CodeModeCellLimits = fixturePoolLimits()
	managerSettings.Settings.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{
		MaxInFlight: new(int32(2)), RescanInterval: durationpb.New(time.Hour),
	}
	hub := testwakeups.NewHub(t, dsn, codemodepool.ActivityChannel)
	exec := &executor.Executor{}
	closed := false
	driver := &Driver{
		store: store, codeHost: host, settings: managerSettings,
		poolTools: NewCodeModeToolBinder(store, nil, managerSettings.Tools()),
		poolRead:  &CodeModePoolReader{Observer: codemodepool.NewObserver(store, hub, 1)},
		newExecutor: func(context.Context, *sessionstore.Store, sessionstore.Owner, *sessionstore.Session, settings.Settings) (*executor.Executor, func() error, error) {
			return exec, func() error { closed = true; return nil }, nil
		},
		openCodeSession: host.OpenSession,
	}
	poolCtx, stop, err := driver.startOwnerPool(ctx, owner, session)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !closed {
			_ = stop()
		}
	})
	live, err := driver.connectHost(poolCtx, session.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := peers()[0].Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-live.code.Done():
	case <-ctx.Done():
		t.Fatal("legacy host did not disconnect")
	}
	_ = live.Close(ctx)
	if closed {
		t.Fatal("legacy host closed the owner's executor binding")
	}
	reconnecting := make(chan struct{})
	driver.openCodeSession = func(ctx context.Context, _ string, _ sessionstore.Owner, _ *executor.Executor) (*CodeMode, error) {
		close(reconnecting)
		<-ctx.Done() // Keep the legacy host unavailable throughout callback settlement.
		return nil, ctx.Err()
	}
	reconnectCtx, cancelReconnect := context.WithCancel(poolCtx)
	defer cancelReconnect()
	reconnected := make(chan error, 1)
	reconnectDone := make(chan struct{})
	t.Cleanup(func() { <-reconnectDone })
	go func() {
		defer close(reconnectDone)
		_, err := driver.connectHost(reconnectCtx, session.ID, owner)
		reconnected <- err
	}()
	select {
	case <-reconnecting:
	case <-ctx.Done():
		t.Fatal("legacy host did not start reconnecting")
	}
	handle := "fixture-pool-callback-during-reconnect"
	origin := uuid.NewString()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES ($1,$2,$3,'cell','','')`, origin, owner.ConversationID, owner.Generation)
	if err := store.ScheduleCodeModeCell(ctx, owner, handle, origin, &codemodepb.CellStart{
		Source: "fixture", Limits: fixturePoolLimits(),
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}
	worker := codestore.New(store.DB())
	claim, err := worker.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("worker claim = %+v, %v", claim, err)
	}
	seq, err := worker.Append(ctx, claim, []*codemodepb.CellEvent{{Payload: &codemodepb.CellEvent_Call{
		Call: &codemodepb.Call{Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
			Name: "fixture_unsupported", ArgumentsJson: []byte("{}"),
		}}},
	}}}, 512)
	if err != nil {
		t.Fatal(err)
	}
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		reply, err := worker.ReadCallResult(ctx, claim, seq[0])
		return reply.GetError() == `unsupported nested tool "fixture_unsupported"`, fmt.Sprintf("reply = %v, error = %v", reply, err)
	})
	cancelReconnect()
	if err := <-reconnected; !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnect should still be waiting: %v", err)
	}
	if err := stop(); err != nil || !closed {
		t.Fatalf("owner teardown: closed = %v, error = %v", closed, err)
	}
}

func TestPoolUnconfirmedActionCanLookUpReceiptWithoutResubmitting(t *testing.T) {
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, true, false)
	service.recoveryErr = status.Error(codes.Unavailable, "fixture lookup unavailable")
	turn := service.openTurn(t, client, "fixture-pool-action")
	callbacks := turn.callbacks
	unconfirmed := callbacks.settle(t, echoAction(fixtureInput))
	key := service.recoveredSubmission(t).GetIdempotencyKey()
	for _, want := range []string{key, "outcome unknown", "Submit response lost", "fixture lookup unavailable"} {
		if !strings.Contains(unconfirmed.GetError(), want) {
			t.Fatalf("pool rejection %q lacks %q", unconfirmed.GetError(), want)
		}
	}

	// The service becomes reachable again; the admitted Action is still awaiting a decision.
	service.mu.Lock()
	service.recoveryErr = nil
	service.mu.Unlock()
	for _, input := range []string{
		fmt.Sprintf(`{"idempotency_key":%q}`, key),
		fmt.Sprintf(`{"request_id":%q}`, actionFixtureRequestID),
	} {
		reply := callbacks.settle(t, &codemodepb.InvokeTool{Name: receiptTool, ArgumentsJson: []byte(input)})
		receipt := new(pb.ActionRequest)
		if err := protojson.Unmarshal(reply.GetToolResultJson(), receipt); err != nil ||
			receipt.GetId() != actionFixtureRequestID || receipt.GetIdempotencyKey() != key ||
			receipt.GetState() != pb.ActionState_ACTION_STATE_DECISION_PENDING {
			t.Fatalf("pool lookup %s returned %v (decoded receipt %v, error %v)", input, reply, receipt, err)
		}
	}
	for _, test := range []struct {
		input string
		want  string
	}{
		{`{}`, "Supply exactly one"},
		{fmt.Sprintf(`{"idempotency_key":%q,"request_id":%q}`, key, actionFixtureRequestID), "Supply exactly one"},
		{`{"idempotency_key":"fixture-missing"}`, "Action receipt lookup failed"},
	} {
		reply := callbacks.settle(t, &codemodepb.InvokeTool{Name: receiptTool, ArgumentsJson: []byte(test.input)})
		if !strings.Contains(reply.GetError(), test.want) {
			t.Errorf("pool lookup %s returned %v; want rejection containing %q", test.input, reply, test.want)
		}
	}
	service.mu.Lock()
	count := len(service.submissions)
	service.mu.Unlock()
	if count != 1 {
		t.Fatalf("got %d submissions after receipt lookups; want one", count)
	}
	assertActionAttribution(t, service, turn.session)
	storetest.AssertNoUnresolvedNestedIntents(t, turn.store, turn.owner)
}

type fixturePoolTools struct {
	handle  string
	runtime *Driver
	tools   *CodeMode
	worker  *codestore.Store
	claim   *codestore.Cell
}

func settleFixturePoolTool(t *testing.T, name string, invoke func(context.Context, string, json.RawMessage) (any, error)) *codemodepb.CallResult {
	t.Helper()
	store, _, owner := storetest.ClaimedSession(t, integrationDatabase)
	callbacks := newFixturePoolTools(t, &CodeMode{store: store, owner: owner, invokeTool: invoke})
	return callbacks.settle(t, &codemodepb.InvokeTool{Name: name, ArgumentsJson: []byte(`{"fixture":true}`)})
}

func newFixturePoolTools(t *testing.T, tools *CodeMode) fixturePoolTools {
	t.Helper()
	ctx := t.Context()
	store, owner := tools.store, tools.owner
	handle := uuid.NewString()
	origin := uuid.NewString()
	// Notifications resolve their originating model call through this request.
	call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: uuid.NewString(), Input: `{"code":"fixture"}`}
	request, err := proto.Marshal(&intentrecord.CellRequest{Call: call.Proto()})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES ($1,$2,$3,'cell',$4,'')`, origin, owner.ConversationID, owner.Generation, request)
	if err := store.ScheduleCodeModeCell(ctx, owner, handle, origin, &codemodepb.CellStart{
		Source: "fixture", Limits: fixturePoolLimits(),
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}
	worker := codestore.New(store.DB())
	claim, err := worker.Claim(ctx, uuid.New(), 2, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("worker claim = %+v, %v", claim, err)
	}
	runtime := &Driver{store: store}
	runtime.settings.Settings = &samplerconfig.Settings{CodeModeCellLimits: fixturePoolLimits()}
	return fixturePoolTools{handle: handle, runtime: runtime, tools: tools, worker: worker, claim: claim}
}

func (f fixturePoolTools) finishWithText(t *testing.T, text string) {
	t.Helper()
	ctx := t.Context()
	if _, err := f.worker.Append(ctx, f.claim, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: text}}}},
	}, 512); err != nil {
		t.Fatal(err)
	}
	if err := f.worker.Finish(ctx, f.claim, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, 512); err != nil {
		t.Fatal(err)
	}
}

func (f fixturePoolTools) serve(t *testing.T, dsn string) {
	t.Helper()
	driver := f.runtime
	driver.settings.Settings.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{
		MaxInFlight: new(int32(2)), RescanInterval: durationpb.New(time.Hour),
	}
	hub := testwakeups.NewHub(t, dsn, codemodepool.ActivityChannel)
	driver.poolRead = &CodeModePoolReader{Observer: codemodepool.NewObserver(driver.store, hub, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- driver.servePoolCalls(ctx, f.tools, f.claim.SessionID) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("serve callbacks: %v", err)
		}
	})
}

func (f fixturePoolTools) notify(t *testing.T, text string) *codemodepb.CallResult {
	t.Helper()
	seq := f.appendCall(t, &codemodepb.Call{Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: text}}})
	return f.waitReply(t, seq)
}

func (f fixturePoolTools) appendCall(t *testing.T, invocation *codemodepb.Call) int64 {
	t.Helper()
	seq, err := f.worker.Append(t.Context(), f.claim, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Call{Call: invocation}},
	}, 512)
	if err != nil {
		t.Fatal(err)
	}
	return seq[0]
}

func (f fixturePoolTools) waitReply(t *testing.T, seq int64) *codemodepb.CallResult {
	t.Helper()
	var reply *codemodepb.CallResult
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		var err error
		reply, err = f.worker.ReadCallResult(t.Context(), f.claim, seq)
		return err == nil && reply != nil, fmt.Sprintf("reply = %v, error = %v", reply, err)
	})
	return reply
}

func (f fixturePoolTools) settle(t *testing.T, input *codemodepb.InvokeTool) *codemodepb.CallResult {
	t.Helper()
	ctx := t.Context()
	f.appendCall(t, &codemodepb.Call{Request: &codemodepb.Call_InvokeTool{InvokeTool: input}})
	pending, err := f.runtime.store.UnansweredCodeModeCalls(ctx, f.tools.owner, 1)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending calls = %+v, %v", pending, err)
	}
	if err := f.runtime.settlePoolCall(ctx, f.tools, pending[0]); err != nil {
		t.Fatal(err)
	}
	var wire []byte
	if err := f.runtime.store.DB().QueryRowContext(ctx, `SELECT a.result_proto FROM code_mode_call_result a
		JOIN code_mode_call_intent link USING (session_id, cell_id, seq)
		JOIN sampler_intent i ON i.id=link.intent_id
		WHERE a.cell_id=$1 AND a.seq=$2 AND i.result_proto IS NOT NULL`, f.handle, pending[0].Seq).Scan(&wire); err != nil {
		t.Fatalf("expected a durable answer and its paired intent evidence: %v", err)
	}
	var reply codemodepb.CallResult
	if err := proto.Unmarshal(wire, &reply); err != nil {
		t.Fatal(err)
	}
	return &reply
}

func fixturePoolLimits() *codemodepb.CellLimits {
	return &codemodepb.CellLimits{
		HeapBytes: 16 << 20, ExternalBytes: 1 << 20, RunTime: durationpb.New(time.Minute),
		UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
	}
}
