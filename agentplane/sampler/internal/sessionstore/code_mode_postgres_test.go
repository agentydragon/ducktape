package sessionstore

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func codeModeFixtureStart() *codemodepb.CellStart {
	return &codemodepb.CellStart{
		Source: `text("fixture")`,
		Limits: &codemodepb.CellLimits{
			HeapBytes: 1024, ExternalBytes: 1024, UnreadOutputBytes: 1024, RunTime: durationpb.New(time.Minute),
			StoreValueBytes: 16, StoreSessionKeys: 4, StoreSessionBytes: 64, CallResultBytes: 512,
		},
	}
}

// Most store tests start at the cell-layer boundary without a model turn.
func fixtureCodeModeOrigin(t *testing.T, store *Store, owner Owner) string {
	t.Helper()
	var id string
	if err := store.DB().QueryRowContext(t.Context(), `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES (gen_random_uuid(), $1, $2, 'cell', '', '') RETURNING id`,
		owner.ConversationID, owner.Generation).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCodeModeCursorCommitsWithTheToolAnswer(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	admitInput(t, store, session.ID, "fixture-turn", "fixture input")
	if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	record := json.RawMessage(`{"type":"function_call","call_id":"fixture-observe","name":"exec","arguments":"{}"}`)
	if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), []json.RawMessage{record}, nil); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	call, err := conversation.Transcript.FindCall("fixture-observe")
	if err != nil {
		t.Fatal(err)
	}
	intent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const id = "fixture-observed-cell"
	if err := store.ScheduleCodeModeCell(ctx, owner, id, intent, codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	media := &codemodepb.Image{DataUrl: "data:image/png;base64,AQID", Detail: codemodepb.Image_DETAIL_LOW}
	output := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		Content: &codemodepb.Output_Image{Image: media},
	}}}
	payload, err := proto.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'output',$3)`, session.ID, id, payload)
	postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET unread_output_bytes=$3,last_event_seq=1
		WHERE session_id=$1 AND cell_id=$2`, session.ID, id, proto.Size(media))
	result := ToolResult{
		Output:         []protocol.ContentPart{{Type: "input_text", Text: "hi"}},
		CodeModeCursor: &CodeModeCursor{CellID: id, ThroughSeq: 2, MaxEvents: 2},
	}
	if err := store.FinishTool(ctx, owner, intent, call, result); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("missing cursor event accepted: %v", err)
	}
	unread, err := store.ReadCodeModeCell(ctx, owner, id, 2)
	if err != nil || unread.ReadSeq != 0 || len(unread.Events) != 1 {
		t.Fatalf("rejected settlement consumed unread output: %+v, %v", unread, err)
	}
	result.CodeModeCursor.ThroughSeq = 1
	if err := store.FinishTool(ctx, owner, intent, call, result); err != nil {
		t.Fatalf("failed settlement should leave the pending intent intact: %v", err)
	}
	delivered, err := store.ReadCodeModeCell(ctx, owner, id, 2)
	if err != nil || delivered.ReadSeq != 1 || len(delivered.Events) != 0 {
		t.Fatalf("successful settlement did not consume output: %+v, %v", delivered, err)
	}
	if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell
		WHERE session_id=$1 AND cell_id=$2 AND unread_output_bytes=0`, session.ID, id); n != 1 {
		t.Fatal("committed output did not free its byte budget")
	}
}

func TestCodeModeScheduleSharesCatalogAndPreservesFirstStart(t *testing.T) {
	store := newTestStore(t)
	first, second := openSessionForStore(t, store, ""), openSessionForStore(t, store, "")
	firstOwner, err := store.Claim(t.Context(), first.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	secondOwner, err := store.Claim(t.Context(), second.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const id = "fixture-cell"
	catalog := []byte(`[{"name":"fixture_tool"}]`)
	start := codeModeFixtureStart()
	firstOrigin := fixtureCodeModeOrigin(t, store, firstOwner)
	secondOrigin := fixtureCodeModeOrigin(t, store, secondOwner)
	if err := store.ScheduleCodeModeCell(t.Context(), firstOwner, id, secondOrigin, start, catalog); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("cross-Session origin was accepted: %v", err)
	}
	for _, fixture := range []struct {
		owner  Owner
		origin string
	}{{firstOwner, firstOrigin}, {firstOwner, firstOrigin}, {secondOwner, secondOrigin}} {
		if err := store.ScheduleCodeModeCell(t.Context(), fixture.owner, id, fixture.origin, start, catalog); err != nil {
			t.Fatal(err)
		}
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_catalog`); got != 1 {
		t.Fatalf("started two Sessions with %d catalog rows; want one", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell`); got != 2 {
		t.Fatalf("repeated start inserted another cell: %d", got)
	}
	start.Source = "changed"
	if err := store.ScheduleCodeModeCell(t.Context(), firstOwner, id, firstOrigin, start, catalog); !errors.Is(err, errCodeModeCellConflict) {
		t.Fatalf("different start reused the handle: %v", err)
	}
	if err := store.CancelCodeModeCell(t.Context(), firstOwner, id); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell WHERE cancel_requested AND session_id=$1`, first.ID); got != 1 {
		t.Fatal("owner's cell was not cancelled")
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell WHERE cancel_requested AND session_id=$1`, second.ID); got != 0 {
		t.Fatal("other Session's matching cell handle was cancelled")
	}
	if _, err := store.ReadCodeModeCell(t.Context(), secondOwner, "fixture-unknown", 4); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("unknown handle = %v", err)
	}
}

func TestCodeModeRecoveryPreservesEventsAndFencesTheOldOwner(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	oldOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const id = "fixture-lost-cell"
	if err := store.ScheduleCodeModeCell(t.Context(), oldOwner, id, fixtureCodeModeOrigin(t, store, oldOwner), codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture-notice"}},
	}}}
	payload, err := proto.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'call',$3)`, session.ID, id, payload)
	postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
		supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
		lease_until=clock_timestamp()-interval '1 second', last_event_seq=1 WHERE session_id=$1 AND cell_id=$2`, session.ID, id)
	committed := &codemodepb.CallResult{Result: &codemodepb.CallResult_Committed{Committed: &codemodepb.Committed{}}}
	if pending, err := store.UnansweredCodeModeCalls(t.Context(), oldOwner, 4); err != nil ||
		len(pending) != 1 || pending[0].CellID != id || pending[0].Seq != 1 || !proto.Equal(pending[0].Call, call.GetCall()) {
		t.Fatalf("pending call = %+v, %v", pending, err)
	}
	if err := store.AnswerCodeModeCall(t.Context(), oldOwner, id, 1, committed, 1024); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), oldOwner); err != nil {
		t.Fatal(err)
	}
	newOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var lost *LostOwnershipError
	if err := store.AnswerCodeModeCall(t.Context(), oldOwner, id, 1, committed, 1024); !errors.As(err, &lost) {
		t.Fatalf("stale owner answered the cell: %v", err)
	}
	if err := store.AnswerCodeModeCall(t.Context(), newOwner, id, 1, committed, 1024); err != nil {
		t.Fatalf("new owner could not recognize the prior answer: %v", err)
	}
	if pending, err := store.UnansweredCodeModeCalls(t.Context(), newOwner, 4); err != nil || len(pending) != 0 {
		t.Fatalf("already answered call becomes pending after handoff: %+v, %v", pending, err)
	}
	different := &codemodepb.CallResult{Result: &codemodepb.CallResult_Error{Error: "fixture error"}}
	if err := store.AnswerCodeModeCall(t.Context(), newOwner, id, 1, different, 1024); !errors.Is(err, errCodeModeAnswerConflict) {
		t.Fatalf("different answer overwrote first commit: %v", err)
	}
	if n, err := store.RecoverLostCodeModeCells(t.Context(), newOwner, 4); err != nil || n != 1 {
		t.Fatalf("lost cell recovery = %d, %v", n, err)
	}
	if n, err := store.RecoverLostCodeModeCells(t.Context(), newOwner, 4); err != nil || n != 0 {
		t.Fatalf("repeated recovery = %d, %v", n, err)
	}
	got, err := store.ReadCodeModeCell(t.Context(), newOwner, id, 4)
	if err != nil || !got.Finished || len(got.Events) != 2 {
		t.Fatalf("read after recovery = %+v, %v", got, err)
	}
	if !proto.Equal(got.Events[0].Event, call) ||
		got.Events[1].Event.GetFinished().GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST {
		t.Fatalf("recovery changed prior events or lost interruption: %+v", got.Events)
	}
}

func TestCodeModeToolIntentAllowsOneDispatchAcrossOwnerHandoff(t *testing.T) {
	store, session, owner := claimedSession(t)
	const cellID = "fixture-intent-cell"
	const namespace = "fixture-tools"
	ctx := t.Context()
	if err := store.ScheduleCodeModeCell(ctx, owner, cellID, fixtureCodeModeOrigin(t, store, owner), codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
			Name: "fixture_dispatch", Namespace: proto.String(namespace), ArgumentsJson: []byte(`{"value":"fixture"}`),
		}},
	}}}
	payload, err := proto.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
		supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
		lease_until=clock_timestamp()+interval '1 minute', last_event_seq=2 WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
	postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'call',$3),($1,$2,2,'call',$3)`, session.ID, cellID, payload)

	type outcome struct {
		dispatch CodeModeToolDispatch
		err      error
	}
	outcomes := make(chan outcome, 2)
	for range cap(outcomes) {
		go func() {
			dispatch, err := store.PrepareCodeModeToolCall(ctx, owner, cellID, 1)
			outcomes <- outcome{dispatch, err}
		}()
	}
	first, second := <-outcomes, <-outcomes
	if first.err != nil || second.err != nil || first.dispatch.IntentID == "" ||
		first.dispatch.IntentID != second.dispatch.IntentID || first.dispatch.Dispatch == second.dispatch.Dispatch {
		t.Fatalf("competing dispatches = %+v and %+v, want one new intent", first, second)
	}
	req := first.dispatch.Request
	if req.GetCellId() != cellID || req.GetToolName() != "fixture_dispatch" ||
		req.GetToolNamespace() != namespace || req.GetRuntimeToolCallId() != "1" ||
		string(req.GetInput()) != `{"value":"fixture"}` {
		t.Fatalf("request derived from call = %v", req)
	}

	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	nextOwner, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var lost *LostOwnershipError
	if _, err := store.PrepareCodeModeToolCall(ctx, owner, cellID, 2); !errors.As(err, &lost) {
		t.Fatalf("stale owner preparing another call = %v", err)
	}
	if err := store.CancelCodeModeCell(ctx, nextOwner, cellID); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.PrepareCodeModeToolCall(ctx, nextOwner, cellID, 1)
	if err != nil || resumed.Dispatch || resumed.IntentID != first.dispatch.IntentID {
		t.Fatalf("retry after handoff and cancellation = %+v, %v", resumed, err)
	}
	if _, err := store.PrepareCodeModeToolCall(ctx, nextOwner, cellID, 2); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("prepared a new intent after cancellation: %v", err)
	}
	other := openSessionForStore(t, store, "")
	otherOwner, err := store.Claim(ctx, other.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareCodeModeToolCall(ctx, otherOwner, cellID, 1); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("other Session could read the call: %v", err)
	}
	if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent WHERE conversation_id=$1 AND effect_kind='tool'`, session.ConversationID); n != 1 {
		t.Fatalf("durable tool intents = %d; want 1", n)
	}

	settled := CodeModeToolSettlement{
		CellID: cellID, Seq: 1, IntentID: resumed.IntentID,
		Evidence: &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: "fixture did not resolve"}},
		Reply:    &codemodepb.CallResult{Result: &codemodepb.CallResult_OutcomeUnknown{OutcomeUnknown: "fixture uncertain"}},
	}
	if err := store.FinishCodeModeToolCall(ctx, owner, settled, 1024); !errors.As(err, &lost) {
		t.Fatalf("stale owner settling a linked call = %v", err)
	}
	if err := store.AnswerCodeModeCall(ctx, nextOwner, cellID, 1, settled.Reply, 1024); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("linked call accepted a reply without evidence: %v", err)
	}
	if err := store.FinishCodeModeToolCall(ctx, nextOwner, settled, 1); err == nil {
		t.Fatal("settlement accepted an oversized reply")
	}
	if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent
		WHERE id=$1 AND result_proto IS NOT NULL`, resumed.IntentID); n != 0 {
		t.Fatal("rejected reply settled the intent")
	}
	for range 2 {
		if err := store.FinishCodeModeToolCall(ctx, nextOwner, settled, 1024); err != nil {
			t.Fatalf("successor settling a linked call: %v", err)
		}
	}
	var evidence, answer []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT i.result_proto, a.result_proto
		FROM code_mode_call_intent l JOIN sampler_intent i ON i.id=l.intent_id
		JOIN code_mode_call_result a USING (session_id,cell_id,seq)
		WHERE l.intent_id=$1`, resumed.IntentID).Scan(&evidence, &answer); err != nil {
		t.Fatalf("read the committed outcome and reply: %v", err)
	}
	var decodedEvidence intentrecord.ToolResult
	var decodedReply codemodepb.CallResult
	if err := proto.Unmarshal(evidence, &decodedEvidence); err != nil || !proto.Equal(&decodedEvidence, settled.Evidence) {
		t.Fatalf("stored evidence = %v, %v", &decodedEvidence, err)
	}
	if err := proto.Unmarshal(answer, &decodedReply); err != nil || !proto.Equal(&decodedReply, settled.Reply) {
		t.Fatalf("stored reply = %v, %v", &decodedReply, err)
	}
	settled.Evidence = &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: "fixture different"}}
	if err := store.FinishCodeModeToolCall(ctx, nextOwner, settled, 1024); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("settlement replaced the recorded evidence: %v", err)
	}
}

func TestCodeModeRecoveryAbandonsDispatchedCallsInFinishedCells(t *testing.T) {
	for _, scenario := range []string{"worker lost", "supervisor drain"} {
		t.Run(scenario, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			ctx := t.Context()
			const cellID = "fixture-interrupted-tool"
			if err := store.ScheduleCodeModeCell(ctx, owner, cellID, fixtureCodeModeOrigin(t, store, owner), codeModeFixtureStart(), []byte("[]")); err != nil {
				t.Fatal(err)
			}
			call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
				Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
					Name: "fixture_unanswered_tool", ArgumentsJson: []byte(`{}`),
				}},
			}}}
			wire, err := proto.Marshal(call)
			if err != nil {
				t.Fatal(err)
			}
			postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
				supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
				lease_until=clock_timestamp()+interval '1 minute', last_event_seq=1 WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
			postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
				VALUES ($1,$2,1,'call',$3)`, session.ID, cellID, wire)
			dispatch, err := store.PrepareCodeModeToolCall(ctx, owner, cellID, 1)
			if err != nil || !dispatch.Dispatch {
				t.Fatalf("prepare = %+v, %v", dispatch, err)
			}
			if n, err := store.RecoverLostCodeModeCells(ctx, owner, 4); err != nil || n != 0 {
				t.Fatalf("recovery of a live cell = %d, %v", n, err)
			}
			if pending, err := store.UnansweredCodeModeCalls(ctx, owner, 4); err != nil || len(pending) != 1 {
				t.Fatalf("live dispatched call was not left pending: %+v, %v", pending, err)
			}
			if err := store.Release(ctx, owner); err != nil {
				t.Fatal(err)
			}
			successor := claim(t, store, session)
			wantRecovered := 1
			if scenario == "worker lost" {
				postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET lease_until=clock_timestamp()-interval '1 second'
					WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
			} else {
				terminal, err := proto.Marshal(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{
					Status: codemodepb.Finished_STATUS_INTERRUPTED, InterruptionReason: codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE,
				}}})
				if err != nil {
					t.Fatal(err)
				}
				postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
					VALUES ($1,$2,2,'finished',$3)`, session.ID, cellID, terminal)
				postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET lease_holder=NULL, finished_at=clock_timestamp(), last_event_seq=2
					WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
				wantRecovered = 0
			}
			if n, err := store.RecoverLostCodeModeCells(ctx, successor, 4); err != nil || n != wantRecovered {
				t.Fatalf("terminal cell recovery = %d, %v; want %d", n, err, wantRecovered)
			}
			if n, err := store.RecoverLostCodeModeCells(ctx, successor, 4); err != nil || n != 0 {
				t.Fatalf("repeated recovery = %d, %v", n, err)
			}
			if pending, err := store.UnansweredCodeModeCalls(ctx, successor, 4); err != nil || len(pending) != 0 {
				t.Fatalf("terminal call still pending: %+v, %v", pending, err)
			}
			var evidenceWire, replyWire []byte
			if err := store.DB().QueryRowContext(ctx, `SELECT i.result_proto, r.result_proto
				FROM code_mode_call_intent l JOIN sampler_intent i ON i.id=l.intent_id
				JOIN code_mode_call_result r USING (session_id,cell_id,seq)
				WHERE l.intent_id=$1`, dispatch.IntentID).Scan(&evidenceWire, &replyWire); err != nil {
				t.Fatal(err)
			}
			var evidence intentrecord.ToolResult
			if err := proto.Unmarshal(evidenceWire, &evidence); err != nil || evidence.GetAbandoned() == nil {
				t.Fatalf("terminal call evidence = %v, %v; want abandoned", &evidence, err)
			}
			var reply codemodepb.CallResult
			if err := proto.Unmarshal(replyWire, &reply); err != nil || reply.GetOutcomeUnknown() == "" {
				t.Fatalf("terminal call reply = %v, %v; want unknown outcome", &reply, err)
			}
		})
	}
}

func TestCodeModeToolResultSurvivesCellCancellationByCurrentOwner(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	const cellID = "fixture-cancelled-tool"
	if err := store.ScheduleCodeModeCell(ctx, owner, cellID, fixtureCodeModeOrigin(t, store, owner), codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	call, err := proto.Marshal(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
			Name: "fixture_slow_tool", ArgumentsJson: []byte(`{}`),
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
		supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
		lease_until=clock_timestamp()+interval '1 minute', last_event_seq=1 WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
	postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'call',$3)`, session.ID, cellID, call)
	dispatch, err := store.PrepareCodeModeToolCall(ctx, owner, cellID, 1)
	if err != nil || !dispatch.Dispatch {
		t.Fatalf("prepare = %+v, %v", dispatch, err)
	}
	if err := store.CancelCodeModeCell(ctx, owner, cellID); err != nil {
		t.Fatal(err)
	}
	terminal, err := proto.Marshal(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{
		Status: codemodepb.Finished_STATUS_CANCELLED,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	// Commit the supervisor's terminal state before the tool returns.
	postgres.Exec(t, store.DB(), `WITH terminal AS (
		UPDATE code_mode_cell SET lease_holder=NULL, finished_at=clock_timestamp(), last_event_seq=2
		WHERE session_id=$1 AND cell_id=$2 AND cancel_requested RETURNING session_id,cell_id
	) INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
	SELECT session_id,cell_id,2,'finished',$3 FROM terminal`, session.ID, cellID, terminal)
	if observation, err := store.ReadCodeModeCell(ctx, owner, cellID, 4); err != nil || !observation.Finished {
		t.Fatalf("cancelled cell did not finish: %+v, %v", observation, err)
	}
	if _, err := store.RecoverLostCodeModeCells(ctx, owner, 4); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent WHERE id=$1 AND result_proto IS NULL`, dispatch.IntentID); n != 1 {
		t.Fatal("recovery abandoned the current owner's in-flight tool call")
	}

	known := &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: []byte(`"fixture known result"`)}}
	settled := CodeModeToolSettlement{CellID: cellID, Seq: 1, IntentID: dispatch.IntentID, Evidence: known}
	for range 2 {
		// There is no worker left to answer, so evidence must commit even without a reply.
		if err := store.FinishCodeModeToolCall(ctx, owner, settled, 0); err != nil {
			t.Fatalf("settle completed tool after cancellation: %v", err)
		}
	}
	var evidence []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT result_proto FROM sampler_intent WHERE id=$1`, dispatch.IntentID).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	var result intentrecord.ToolResult
	if err := proto.Unmarshal(evidence, &result); err != nil || !proto.Equal(&result, known) {
		t.Fatalf("settlement lost known evidence: %v, %v", &result, err)
	}
	if pending, err := store.UnansweredCodeModeCalls(ctx, owner, 4); err != nil || len(pending) != 0 {
		t.Fatalf("settlement left a terminal inbox entry pending: %+v, %v", pending, err)
	}
}

func TestCodeModeNotificationQueueAndReplyCommitOnceAcrossHandoff(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	const commandID, callID, notification = "fixture-notify-turn", "fixture-notify-origin", "fixture background notice"
	admitInput(t, store, session.ID, commandID, "fixture input")
	if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	record := json.RawMessage(`{"type":"function_call","call_id":"fixture-notify-origin","name":"exec","arguments":"{}"}`)
	if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), []json.RawMessage{record}, nil); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	call, err := conversation.Transcript.FindCall(callID)
	if err != nil {
		t.Fatal(err)
	}
	intentID, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const cellID = "fixture-cell-handle-without-origin-encoding"
	if err := store.ScheduleCodeModeCell(ctx, owner, cellID, intentID, codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}

	event, err := proto.Marshal(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: notification}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
		supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
		lease_until=clock_timestamp()+interval '1 minute', last_event_seq=1 WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
	postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'call',$3)`, session.ID, cellID, event)
	if err := store.CommitCodeModeNotification(ctx, owner, cellID, 1, 1); err == nil {
		t.Fatal("committed an acknowledgement larger than the result budget")
	}
	if count := postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_notification"); count != 0 {
		t.Fatal("failed acknowledgement left a queued notification")
	}
	okCount := func() int64 {
		measured := metrics.Collect(t, integrationMetrics)["code_mode_callbacks_total"]
		if sum, ok := measured.Data.(metricdata.Sum[int64]); ok {
			for _, point := range sum.DataPoints {
				operation, _ := point.Attributes.Value("operation")
				outcome, _ := point.Attributes.Value("outcome")
				if operation.AsString() == "notify" && outcome.AsString() == "ok" {
					return point.Value
				}
			}
		}
		return 0
	}
	before := okCount()
	if err := store.CommitCodeModeNotification(ctx, owner, cellID, 1, 512); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	next, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitCodeModeNotification(ctx, next, cellID, 1, 512); err != nil {
		t.Fatalf("the new owner did not recognize the committed call: %v", err)
	}
	if got := okCount() - before; got != 2 {
		t.Fatalf("new successful notify observations = %d, want 2 (commit and replay)", got)
	}
	var fenced *LostOwnershipError
	if err := store.CommitCodeModeNotification(ctx, owner, cellID, 1, 512); !errors.As(err, &fenced) {
		t.Fatalf("the old owner could still answer: %v", err)
	}
	var total, matching int
	if err := store.DB().QueryRowContext(ctx, `SELECT count(*),
		count(*) FILTER (WHERE call_id=$1 AND cell_id=$2 AND text=$3)
		FROM sampler_notification`, callID, cellID, notification).Scan(&total, &matching); err != nil || total != 1 || matching != 1 {
		t.Fatalf("notifications = %d total, %d matching, %v; want one with the original model call", total, matching, err)
	}
	var wire []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT result_proto FROM code_mode_call_result
		WHERE session_id=$1 AND cell_id=$2 AND seq=1`, session.ID, cellID).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	var result codemodepb.CallResult
	if err := proto.Unmarshal(wire, &result); err != nil || result.GetCommitted() == nil {
		t.Fatalf("worker acknowledgement = %v, %v; want committed", &result, err)
	}
}

// Sampler transactions lock the Session row, then a cell. Supervisor writes hold their cell while
// foreign-key checks take KEY SHARE on the same Session row, so the Session lock must not block them.
func TestCodeModeSupervisorWritesDoNotWaitOnTheSessionLock(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	const id = "fixture-lock-order-cell"
	if err := store.ScheduleCodeModeCell(ctx, owner, id, fixtureCodeModeOrigin(t, store, owner), codeModeFixtureStart(), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	supervisor := codestore.New(store.DB())
	var cell *codestore.Cell
	for _, write := range []struct {
		name string
		run  func() error
	}{
		// Claiming updates the cell twice; the second update re-checks its foreign keys.
		{"claim", func() error {
			var err error
			if cell, err = supervisor.Claim(ctx, uuid.New(), 1, 1, time.Minute); err == nil && cell == nil {
				err = errors.New("no cell was claimed")
			}
			return err
		}},
		{"store a new key", func() error {
			return supervisor.StoreValue(ctx, cell, "fixture-key", json.RawMessage(`1`))
		}},
		// Finishing also updates the cell twice: it releases the lease, then marks the cell finished.
		{"finish", func() error {
			return supervisor.Finish(ctx, cell, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, 1024)
		}},
	} {
		holder, err := store.DB().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Rollback()
		if _, err := sessionForConversation(ctx, holder, owner.ConversationID); err != nil {
			t.Fatal(err)
		}
		holderPID := postgres.BackendPID(t, ctx, holder)
		done := make(chan error, 1)
		go func() { done <- write.run() }()
		ticker := time.NewTicker(10 * time.Millisecond)
		for waiting := true; waiting; {
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("%s: %v", write.name, err)
				}
				waiting = false
			case <-ticker.C:
				var blocked bool
				if err := store.DB().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
					WHERE $1 = ANY(pg_blocking_pids(pid)))`, holderPID).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					t.Fatalf("%s waited on the Sampler's Session lock", write.name)
				}
			}
		}
		ticker.Stop()
		// The Sampler then locks the cell, as commitCodeModeCursor does.
		if _, err := sqlcdb.New(holder).LockCodeModeCursor(ctx, session.ID, id); err != nil {
			t.Fatal(err)
		}
		if err := holder.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}
