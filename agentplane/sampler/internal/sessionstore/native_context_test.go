package sessionstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestToolResultsResolveTranscriptProvenanceInCompactedContext(t *testing.T) {
	for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleAnthropicMessages, protocol.APIStyleChatCompletions} {
		t.Run(string(api), func(t *testing.T) {
			transcript, err := newNativeContext(api)
			if err != nil {
				t.Fatal(err)
			}
			if err := transcript.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "earlier turn"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
			completed := json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"earlier answer"}]}`)
			callRecord := json.RawMessage(`{"type":"function_call","call_id":"call_fixture","name":"exec","arguments":"{\"code\":\"text(1)\"}"}`)
			summary := json.RawMessage(`{"type":"compaction","encrypted_content":"opaque-fixture"}`)
			switch api {
			case protocol.APIStyleChatCompletions:
				completed = json.RawMessage(`{"role":"assistant","content":"earlier answer"}`)
				callRecord = json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"call_fixture","type":"function","function":{"name":"exec","arguments":"{}"}}]}`)
				summary = json.RawMessage(`{"role":"system","content":"earlier summary","sampler_compaction_summary":true}`)
			case protocol.APIStyleAnthropicMessages:
				completed = json.RawMessage(`{"id":"msg_fixture_earlier","role":"assistant","content":[{"type":"text","text":"earlier answer"}],"stop_reason":"end_turn"}`)
				callRecord = json.RawMessage(`{"id":"msg_fixture_call","role":"assistant","content":[{"type":"tool_use","id":"call_fixture","name":"exec","input":{"code":"text(1)"}}],"stop_reason":"tool_use"}`)
				summary = json.RawMessage(`{"id":"msg_fixture_summary","role":"assistant","content":[{"type":"compaction","content":"earlier summary","signature":"fixture-signature"}],"stop_reason":"compaction"}`)
			}
			if err := transcript.AppendRecords([]json.RawMessage{completed}); err != nil {
				t.Fatal(err)
			}
			if err := transcript.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "current turn"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
			if err := transcript.AppendRecords([]json.RawMessage{callRecord}); err != nil {
				t.Fatal(err)
			}
			active, err := newNativeContext(api)
			if err != nil {
				t.Fatal(err)
			}
			if err := active.AppendRecords([]json.RawMessage{summary}); err != nil {
				t.Fatal(err)
			}
			if err := active.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "current turn"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
			if err := active.AppendRecords([]json.RawMessage{callRecord}); err != nil {
				t.Fatal(err)
			}
			conversation := &Conversation{API: api, Transcript: transcript, ActiveContext: active}
			before, err := json.Marshal(transcript)
			if err != nil {
				t.Fatal(err)
			}
			calls, err := transcript.PendingCalls()
			if err != nil || len(calls) != 1 {
				t.Fatalf("pending calls: %v %v", calls, err)
			}
			after, err := json.Marshal(transcript)
			if err != nil || string(before) != string(after) {
				t.Fatalf("deriving execution decisions changed native records: %v", err)
			}
			call := calls[0]
			activeCall, err := active.FindCall(call.CallID)
			if err != nil || call.SourceRecord == activeCall.SourceRecord {
				t.Fatalf("fixture must exercise different source ordinals: %v %v %v", call, activeCall, err)
			}
			forged := call
			forged.SourceRecord++
			if err := conversation.appendToolResult(forged, []protocol.ContentPart{{Type: "input_text", Text: "result"}}, protocol.RecordOrigin{}); !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("incorrect source record was accepted: %v", err)
			}
			forged = call
			forged.SourceRecord = 0
			forged.Input = "changed"
			if err := conversation.appendToolResult(forged, nil, protocol.RecordOrigin{}); !errors.Is(err, protocol.ErrInvalid) {
				t.Fatalf("changed input without a source record was accepted: %v", err)
			}
			if err := conversation.appendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: "result"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
			for _, state := range []protocol.Context{transcript, active} {
				if err := state.CheckSettled(); err != nil {
					t.Fatalf("result did not settle the native call: %v", err)
				}
				records, err := state.Records()
				if err != nil {
					t.Fatal(err)
				}
				var last map[string]json.RawMessage
				if err := json.Unmarshal(records[len(records)-1], &last); err != nil {
					t.Fatal(err)
				}
				if api == protocol.APIStyleChatCompletions {
					if string(last["role"]) != `"tool"` || string(last["tool_call_id"]) != `"call_fixture"` {
						t.Fatalf("Chat Completions result did not answer the native call: %s", records[len(records)-1])
					}
				}
				if api == protocol.APIStyleAnthropicMessages {
					var role string
					if err := json.Unmarshal(last["role"], &role); err != nil || role != "user" {
						t.Fatalf("Anthropic tool result was not a native user message: %s (role %q, err %v)", records[len(records)-1], role, err)
					}
				}
				if api == protocol.APIStyleResponses {
					var itemType string
					if err := json.Unmarshal(last["type"], &itemType); err != nil || itemType != "function_call_output" {
						t.Fatalf("Responses result has wrong native type: %s (type %q, err %v)", records[len(records)-1], itemType, err)
					}
				}
			}
		})
	}
}

func TestInputCheckpointForHostCheckAndFirstAdvance(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := WithTurnCheckpoint(t.Context(), owner)
	admitInput(t, store, session.ID, "turn", "start")

	// Force the Session write to fail after recording the input in the conversation.
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_session ADD CONSTRAINT reject_turn CHECK (active_turn IS NULL)`)
	if _, err := store.NextCommand(ctx, owner, session.ID); err == nil || turnCheckpoint(ctx).snapshot.Load() != nil {
		t.Fatalf("failed input must leave the checkpoint empty, err=%v", err)
	}
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_session DROP CONSTRAINT reject_turn`)
	if cmd, err := store.NextCommand(ctx, owner, session.ID); err != nil || cmd == nil || cmd.ID != "turn" {
		t.Fatalf("retry input: command=%v err=%v", cmd, err)
	}

	// A reload now fails. Both reads must use independent copies of the committed input.
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=(
		SELECT c.content_id FROM sampler_context c JOIN sampler_conversation v ON v.transcript_context_id=c.id
		WHERE v.id=$1)`, owner.ConversationID, []byte("unreadable"))
	if _, err := store.Read(WithTurnCheckpoint(t.Context(), owner), owner); err == nil {
		t.Fatal("a fresh turn reused the previous turn's transcript")
	}
	host, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := host.appendUserCommand("local", "uncommitted"); err != nil {
		t.Fatal(err)
	}
	step, err := store.ReadAdvance(ctx, owner, session.ID, false)
	if err != nil || step.Conversation == nil {
		t.Fatalf("first advance after input: %v", err)
	}
	transcript := step.Conversation.Transcript
	last := transcript.OriginAt(transcript.RecordCount() - 1)
	if last.Kind != protocol.RecordOriginUserInput || last.SourceID != "turn" {
		t.Fatalf("first advance has wrong input origin: %+v", last)
	}
	expireLease(t, store, session)
	if _, err := store.Read(ctx, owner); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("checkpoint bypassed the lease fence: %v", err)
	}
}

func TestInputCheckpointRespectsDisabledSourceWrites(t *testing.T) {
	store, session, owner := claimedSession(t)
	store.contextSourceWrites = false
	ctx := WithTurnCheckpoint(t.Context(), owner)
	admitInput(t, store, session.ID, "turn", "start")
	if cmd, err := store.NextCommand(ctx, owner, session.ID); err != nil || cmd == nil || cmd.ID != "turn" {
		t.Fatalf("input: command=%v err=%v", cmd, err)
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	transcript := conversation.Transcript
	if transcript.RecordCount() == 0 || transcript.OriginAt(transcript.RecordCount()-1).Kind != protocol.RecordOriginUnknown {
		t.Fatal("checkpoint retained an input origin that was not persisted")
	}
}

func TestTurnCheckpointAfterSettlement(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn", "start")
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	ctx := WithTurnCheckpoint(t.Context(), owner)
	checkSource := func(want string) {
		t.Helper()
		if snapshot := turnCheckpoint(ctx).snapshot.Load(); snapshot == nil || snapshot.source != want {
			t.Fatalf("expected a %s checkpoint, got %+v", want, snapshot)
		}
	}
	sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	record := json.RawMessage(`{"type":"function_call","call_id":"checkpoint-call","name":"exec","arguments":"{}"}`)
	if err := store.Finish(ctx, owner, sampling, map[string]any{}, []json.RawMessage{record}, nil); err != nil {
		t.Fatal(err)
	}
	checkSource("settlement")
	var id string
	var original []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT b.id,b.payload FROM sampler_content b
        JOIN sampler_context c ON c.content_id=b.id JOIN sampler_conversation v ON v.transcript_context_id=c.id
        WHERE v.id=$1`, owner.ConversationID).Scan(&id, &original); err != nil {
		t.Fatal(err)
	}
	setPayload := func(payload []byte) {
		t.Helper()
		if _, err := store.DB().ExecContext(ctx, `UPDATE sampler_content SET payload=$2 WHERE id=$1`, id, payload); err != nil {
			t.Fatal(err)
		}
	}
	setPayload([]byte("unreadable"))
	if _, err := store.Read(WithTurnCheckpoint(t.Context(), owner), owner); err == nil {
		t.Fatal("a new turn should reload the damaged record")
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	call, err := conversation.Transcript.FindCall("checkpoint-call")
	if err != nil {
		t.Fatal(err)
	}
	cell, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toolResult := ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "result"}}}
	if err := store.FinishTool(ctx, owner, cell, call, toolResult); err != nil {
		t.Fatal(err)
	}
	after, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if after.Transcript.RecordCount() != conversation.Transcript.RecordCount()+1 {
		t.Fatal("cell settlement must extend the transcript without mutating earlier reads")
	}
	// Neither drain should force the next step to decode the retained history.
	admitInput(t, store, session.ID, "steer", "continue")
	if drained, err := store.DrainSteeringInput(ctx, owner, session.ID); err != nil || !drained {
		t.Fatalf("steering drain=%v err=%v", drained, err)
	}
	checkSource("steering")
	step, err := store.ReadAdvance(ctx, owner, session.ID, true)
	if err != nil || step.Conversation == nil || step.Conversation.Transcript.RecordCount() != after.Transcript.RecordCount()+1 {
		t.Fatalf("advance after steering: %v", err)
	}
	if err := store.QueueNotification(ctx, owner, call.CallID, "cell", "done"); err != nil {
		t.Fatal(err)
	}
	if drained, err := store.DrainNotifications(ctx, owner); err != nil || !drained {
		t.Fatalf("notification drain=%v err=%v", drained, err)
	}
	checkSource("notification")
	after, err = store.Read(ctx, owner)
	if err != nil || after.Transcript.RecordCount() != step.Conversation.Transcript.RecordCount()+1 {
		t.Fatalf("read after notification: %v", err)
	}
	// Reject a later notification in the same drain after appending a valid
	// one to the working copy. A rollback must leave the old checkpoint usable.
	for _, callID := range []string{call.CallID, "missing-call"} {
		if err := store.QueueNotification(ctx, owner, callID, "cell", "uncommitted"); err != nil {
			t.Fatal(err)
		}
	}
	if drained, err := store.DrainNotifications(ctx, owner); drained || !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("failed notification drain=%v err=%v", drained, err)
	}
	rolledBack, err := store.Read(ctx, owner)
	if err != nil || rolledBack.Transcript.RecordCount() != after.Transcript.RecordCount() {
		t.Fatalf("read after rollback: %v", err)
	}
	setPayload(original)
	if err := store.AppendInput(t.Context(), owner, "intervening input"); err != nil {
		t.Fatal(err)
	}
	fresh, err := store.Read(ctx, owner)
	if err != nil || fresh.Transcript.RecordCount() != after.Transcript.RecordCount()+1 {
		t.Fatalf("changed context head must invalidate the checkpoint: %v", err)
	}
}

func TestNativeContextCloneBranches(t *testing.T) {
	for api, modelCall := range map[protocol.APIStyle]json.RawMessage{
		protocol.APIStyleResponses:         json.RawMessage(`{"type":"function_call","call_id":"async-call","name":"exec","arguments":"{\"code\":\"text(1)\"}"}`),
		protocol.APIStyleAnthropicMessages: json.RawMessage(`{"id":"msg_async","role":"assistant","content":[{"type":"tool_use","id":"async-call","name":"exec","input":{"code":"text(1)"}}],"stop_reason":"tool_use"}`),
		protocol.APIStyleChatCompletions:   json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"async-call","type":"function","function":{"name":"exec","arguments":"{\"code\":\"text(1)\"}"}}]}`),
	} {
		t.Run(string(api), func(t *testing.T) {
			base, err := newNativeContext(api)
			if err != nil {
				t.Fatal(err)
			}
			for i := range 32 {
				if err := base.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "user"}}, protocol.RecordOrigin{}); err != nil {
					t.Fatal(i, err)
				}
			}
			if err := base.AppendRecords([]json.RawMessage{modelCall}); err != nil {
				t.Fatal(err)
			}
			call, err := base.FindCall("async-call")
			if err != nil || call.SourceRecord != 33 {
				t.Fatalf("call=%+v err=%v", call, err)
			}
			left, right := base.Clone(), base.Clone()
			finish := func(branch protocol.Context, text string) {
				t.Helper()
				if err := branch.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: text}}, protocol.RecordOrigin{Kind: protocol.RecordOriginToolResult, SourceID: text}); err != nil {
					t.Fatal(err)
				}
				if err := branch.CheckSettled(); err != nil {
					t.Fatal(err)
				}
			}
			finish(left, "first")
			finish(right, "second")
			finish(base, "third")
			for i, branch := range []protocol.Context{left, right, base} {
				text := []string{"first", "second", "third"}[i]
				records, err := branch.RecordsFrom(33)
				if err != nil || len(records) != 1 || !bytes.Contains(records[0], []byte(text)) || branch.OriginAt(33).SourceID != text {
					t.Fatalf("branch %s records=%s err=%v", text, records, err)
				}
				second := bytes.ReplaceAll(modelCall, []byte("async-call"), []byte("other-call"))
				if err := branch.AppendRecords([]json.RawMessage{second, json.RawMessage("invalid")}); err == nil {
					t.Fatal("accepted invalid batch")
				}
				if _, err := branch.FindCall("other-call"); !errors.Is(err, protocol.ErrMissing) {
					t.Fatalf("failed append left a call behind: %v", err)
				}
				if err := branch.AppendRecords([]json.RawMessage{second}); err != nil {
					t.Fatal(err)
				}
				if pending, err := branch.PendingCalls(); err != nil || len(pending) != 1 || pending[0].SourceRecord != 35 {
					t.Fatalf("pending=%+v err=%v", pending, err)
				}
			}
		})
	}
}

// Read the immutable archive explicitly, independent of the execution window.
func fullTranscript(t *testing.T, store *Store, conversation *Conversation) protocol.Context {
	t.Helper()
	native, err := store.ReadTranscript(t.Context(), conversation)
	if err != nil {
		t.Fatal(err)
	}
	return native
}

func modelCallsForTest() map[protocol.APIStyle]json.RawMessage {
	return map[protocol.APIStyle]json.RawMessage{
		protocol.APIStyleResponses:         json.RawMessage(`{"type":"function_call","call_id":"async-call","name":"exec","arguments":"{\"code\":\"text(1)\"}"}`),
		protocol.APIStyleAnthropicMessages: json.RawMessage(`{"id":"msg_async","role":"assistant","content":[{"type":"tool_use","id":"async-call","name":"exec","input":{"code":"text(1)"}}],"stop_reason":"tool_use"}`),
		protocol.APIStyleChatCompletions:   json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"async-call","type":"function","function":{"name":"exec","arguments":"{\"code\":\"text(1)\"}"}}]}`),
	}
}

func TestToolCallIDByteLimit(t *testing.T) {
	for api, modelCall := range modelCallsForTest() {
		t.Run(string(api), func(t *testing.T) {
			native, err := newNativeContext(api)
			if err != nil {
				t.Fatal(err)
			}
			appendCall := func(id []byte) error {
				record := bytes.ReplaceAll(modelCall, []byte("async-call"), id)
				return native.AppendContextRecords([]protocol.ContextRecord{{Native: record}})
			}
			id := bytes.Repeat([]byte("é"), 128)
			if err := appendCall(append(id, 'x')); err == nil || native.RecordCount() != 0 {
				t.Fatal("accepted a 257-byte call ID or modified the context")
			}
			if err := appendCall(id); err != nil {
				t.Fatalf("rejected a 256-byte call ID: %v", err)
			}
		})
	}
}

func TestCompactionNotificationsRetainAnsweredCallProvenanceAfterReload(t *testing.T) {
	for api, modelCall := range modelCallsForTest() {
		t.Run(string(api), func(t *testing.T) {
			ctx := t.Context()
			store, dsn := newTestStoreWithDSN(t)
			request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Model: "fixture-model", Cwd: "/fixture"}}
			session, err := openStoreSession(t, store, request, "fixture-account", api)
			if err != nil {
				t.Fatal(err)
			}
			owner := claim(t, store, session)
			admitInput(t, store, session.ID, "turn", "run the cell")
			if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
				t.Fatal(err)
			}
			sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Finish(ctx, owner, sampling, map[string]any{}, []json.RawMessage{modelCall}, nil); err != nil {
				t.Fatal(err)
			}
			if err := store.QueueNotification(ctx, owner, "async-call", "live-cell", "before summary started"); err != nil {
				t.Fatal(err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); err == nil || drained {
				t.Fatalf("drain with unanswered tool: drained=%v err=%v", drained, err)
			}
			conversation, err := store.Read(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			call, err := conversation.Transcript.FindCall("async-call")
			if err != nil {
				t.Fatal(err)
			}
			cell, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			toolResult := ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "yielded live-cell"}}}
			if err := store.FinishTool(ctx, owner, cell, call, toolResult); err != nil {
				t.Fatal(err)
			}
			conversation, err = store.Read(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			origins := conversation.Transcript
			if origins.OriginAt(call.SourceRecord-1) != (protocol.RecordOrigin{Kind: protocol.RecordOriginProviderResult, SourceID: sampling}) ||
				origins.OriginAt(conversation.Transcript.RecordCount()-1) != (protocol.RecordOrigin{Kind: protocol.RecordOriginToolResult, SourceID: cell}) {
				t.Fatal("the accepted call and tool result did not retain their own intent IDs")
			}
			compaction, _, err := store.BeginCompaction(ctx, owner, IntentPayload{Kind: PendingIntentCompaction}, conversation.Context(), nil, providerAttemptTestPolicy())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.QueueNotification(ctx, owner, "async-call", "live-cell", "while summary ran"); err != nil {
				t.Fatal(err)
			}
			store = New(postgres.Open(t, dsn), store.operationTimeout, nil)
			replacement, err := newNativeContext(api)
			if err != nil {
				t.Fatal(err)
			}
			if err := replacement.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "compacted summary"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishCompaction(ctx, owner, compaction, map[string]any{}, conversation.Context(), replacement, nil); err != nil {
				t.Fatal(err)
			}
			if replacement.RecordCount() != 1 {
				t.Fatal("persistence mutated the replacement that a retry would reuse")
			}
			if err := store.QueueNotification(ctx, owner, "async-call", "live-cell", "after replacement committed"); err != nil {
				t.Fatal(err)
			}
			if err := store.QueueNotification(ctx, owner, "async-call", "live-cell", "second late output"); err != nil {
				t.Fatal(err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); err != nil || !drained {
				t.Fatalf("drain after compaction: drained=%v err=%v", drained, err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); err != nil || drained {
				t.Fatalf("second drain: drained=%v err=%v", drained, err)
			}
			conversation, err = store.Read(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if conversation.boundary.Count == 0 || conversation.Transcript.RecordCount() != 2 {
				t.Fatalf("expected only the late outputs in the working tail, got %d records", conversation.Transcript.RecordCount())
			}
			var results, notices int
			if err := store.DB().QueryRowContext(ctx, `SELECT
				count(*) FILTER (WHERE output_kind='result' AND source_record=$3),
				count(*) FILTER (WHERE output_kind='notification' AND source_record BETWEEN $3+1 AND $3+4)
				FROM sampler_tool_output WHERE conversation_id=$1 AND call_id=$2`,
				owner.ConversationID, []byte(call.CallID), call.SourceRecord+1).Scan(&results, &notices); err != nil {
				t.Fatal(err)
			}
			if results != 1 || notices != 4 {
				t.Fatalf("linked %d results and %d notifications, want 1 and 4", results, notices)
			}
			history := fullTranscript(t, store, conversation)
			if got, err := history.FindCall("async-call"); err != nil || got != call {
				t.Fatalf("originating transcript call changed: call=%+v err=%v", got, err)
			}
			if _, err := conversation.Context().FindCall("async-call"); !errors.Is(err, protocol.ErrMissing) {
				t.Fatalf("compacted context should have a notice without a tool call: %v", err)
			}
			for _, native := range []protocol.Context{history, conversation.Context()} {
				if err := native.CheckSettled(); err != nil {
					t.Fatal(err)
				}
				wire, err := json.Marshal(native)
				if err != nil {
					t.Fatal(err)
				}
				for _, marker := range []string{"before summary started", "while summary ran", "after replacement committed", "second late output"} {
					if count := bytes.Count(wire, []byte(marker)); count != 1 {
						t.Fatalf("%q occurred %d times in context %s", marker, count, wire)
					}
				}
			}
			// The call is no longer in either working context. Reusing its ID
			// must still fail before an executor can be dispatched.
			retry, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Finish(ctx, owner, retry, map[string]any{}, []json.RawMessage{modelCall}, nil); !errors.As(err, new(*protocol.UnknownEffectError)) {
				t.Fatalf("reused archived call ID: %v", err)
			}
			nextCall := bytes.ReplaceAll(modelCall, []byte("async-call"), []byte("next-call"))
			if err := store.Finish(ctx, owner, retry, map[string]any{}, []json.RawMessage{nextCall}, nil); err != nil {
				t.Fatal(err)
			}
			reloaded := snapshotFixtureRead(t, store, owner)
			next, err := reloaded.Transcript.FindCall("next-call")
			if err != nil || next.SourceRecord != history.RecordCount()+1 {
				t.Fatalf("new call position %+v, want %d: %v", next, history.RecordCount()+1, err)
			}
			cell, _, err = store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &next}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.FinishTool(ctx, owner, cell, next, toolResult); err != nil {
				t.Fatal(err)
			}
			if err := store.QueueNotification(ctx, owner, "unknown-call", "live-cell", "untrusted origin"); err != nil {
				t.Fatal(err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); drained || !errors.Is(err, protocol.ErrMissing) {
				t.Fatalf("notification with unknown transcript origin: drained=%v err=%v", drained, err)
			}
		})
	}
}

func TestReopeningSessionCannotChangeItsNativeAPI(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	request := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(session.Configuration, request); err != nil {
		t.Fatal(err)
	}
	if _, err := openStoreSession(t, store, request, session.OwnerKey, protocol.APIStyleAnthropicMessages); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("reopening a Responses conversation as Anthropic: %v", err)
	}
	if _, err := openStoreSession(t, store, request, session.OwnerKey, protocol.APIStyleResponses); err != nil {
		t.Fatalf("reopening the original protocol: %v", err)
	}
}

func TestCompactionBoundsColdReadsAndKeepsTurnState(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.AppendInput(ctx, owner, "archive only"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareSamplingContext(ctx, owner); err != nil {
		t.Fatal(err)
	}
	// A completed turn must stay completed even when the summary ends with
	// a different role. No active record refers to the original answer.
	id, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, owner, id, map[string]any{}, []json.RawMessage{json.RawMessage(snapshotFixtureReply)}, nil); err != nil {
		t.Fatal(err)
	}
	before := snapshotFixtureRead(t, store, owner)
	if !before.TurnComplete() {
		t.Fatal("fixture must end in a completed turn")
	}
	installSnapshotFixtureCompaction(t, store, owner)
	// Poison an archived payload. A recursive walk through the original
	// transcript would now fail even if the result were discarded later.
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=(
		SELECT content_id FROM sampler_context WHERE id=$1)`, before.transcriptContextID, []byte("unreadable"))
	cold := snapshotFixtureRead(t, store, owner)
	if cold.boundary.Count != before.Transcript.RecordCount() || cold.Transcript.RecordCount() != 0 || !cold.TurnComplete() {
		t.Fatalf("cold read after compaction: boundary=%+v tail=%d complete=%v", cold.boundary, cold.Transcript.RecordCount(), cold.TurnComplete())
	}
	if err := store.AppendInput(ctx, owner, "next turn"); err != nil {
		t.Fatal(err)
	}
	next := snapshotFixtureRead(t, store, owner)
	if next.TurnComplete() || next.Transcript.RecordCount() != 1 {
		t.Fatal("new input did not start a fresh working tail")
	}
	installSnapshotFixtureCompaction(t, store, owner)
	second := snapshotFixtureRead(t, store, owner)
	if second.boundary.Count != cold.boundary.Count+1 || second.Transcript.RecordCount() != 0 || second.TurnComplete() {
		t.Fatalf("second compaction lost the original ordinal or turn state: %+v", second.boundary)
	}
}

func TestCompactedLegacyCheckpointGainsBoundaryOnSettledWrite(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.AppendInput(ctx, owner, "before upgrade"); err != nil {
		t.Fatal(err)
	}
	installSnapshotFixtureCompaction(t, store, owner)
	postgres.Exec(t, store.DB(), `UPDATE sampler_conversation SET transcript_control='{}',current_adoption_id=NULL WHERE id=$1`, owner.ConversationID)
	legacy := snapshotFixtureRead(t, store, owner)
	if legacy.boundary.Head != "" || legacy.Transcript.RecordCount() == 0 {
		t.Fatal("unmarked checkpoint did not restore its retained history")
	}
	if err := store.AppendInput(ctx, owner, "after upgrade"); err != nil {
		t.Fatal(err)
	}
	next := snapshotFixtureRead(t, store, owner)
	if next.boundary.Count != legacy.Transcript.RecordCount()+1 || next.Transcript.RecordCount() != 0 {
		t.Fatal("settled write did not establish the boundary")
	}
	if postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_conversation WHERE current_adoption_id IS NOT NULL") != 0 {
		t.Fatal("checkpoint bootstrap claimed a producing attempt")
	}
}

func TestCompactionAdoptionHistoryAndSnapshot(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.AppendInput(ctx, owner, "same"); err != nil {
		t.Fatal(err)
	}
	first := snapshotFixtureRead(t, store, owner)
	installSnapshotFixtureCompaction(t, store, owner)
	adopted := snapshotFixtureRead(t, store, owner)
	if err := store.AppendInput(ctx, owner, "same"); err != nil {
		t.Fatal(err)
	}
	source := snapshotFixtureRead(t, store, owner)
	installSnapshotFixtureCompaction(t, store, owner)
	second := snapshotFixtureRead(t, store, owner)
	if !sameCompactionSource(fullTranscript(t, store, first), first.Transcript) {
		t.Fatal("historical read passed its captured head or lost a source")
	}
	if postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_compaction_adoption a
		JOIN sampler_conversation c ON c.id=a.conversation_id WHERE c.id=$1 AND
		((a.intent_id<>c.current_adoption_id AND a.source_context_id=$2 AND a.replacement_context_id=$3 AND a.transcript_sequence=$4)
		OR (a.intent_id=c.current_adoption_id AND a.source_context_id=$5 AND a.replacement_context_id=$6 AND a.transcript_sequence=$7))`,
		session.ConversationID, first.nativeContextID(), adopted.nativeContextID(), adopted.boundary.Count,
		source.nativeContextID(), second.nativeContextID(), second.boundary.Count) != 2 {
		t.Fatal("second adoption lost the preceding snapshot or used the transcript as its active source")
	}
	id, _, err := store.BeginCompaction(ctx, owner, IntentPayload{Kind: PendingIntentCompaction}, second.Context(), nil, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	next := claim(t, store, session)
	for _, stale := range []Owner{owner, next} {
		err := store.FinishCompaction(ctx, stale, id, map[string]any{}, second.Context(), second.Context(), nil)
		if !errors.As(err, new(*LostOwnershipError)) {
			t.Fatalf("adopting a previous generation's result: %v", err)
		}
	}
	if postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_compaction_adoption") != 2 {
		t.Fatal("stale attempt changed adoption history")
	}
}

func TestCompactionRejectsStaleBoundary(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.AppendInput(ctx, owner, "first"); err != nil {
		t.Fatal(err)
	}
	installSnapshotFixtureCompaction(t, store, owner)
	first := snapshotFixtureRead(t, store, owner)
	if err := store.AppendInput(ctx, owner, "second"); err != nil {
		t.Fatal(err)
	}
	installSnapshotFixtureCompaction(t, store, owner)
	postgres.Exec(t, store.DB(), `UPDATE sampler_conversation SET transcript_control=$2 WHERE id=$1`,
		owner.ConversationID, []byte(first.transcriptControl))
	if _, err := store.Read(ctx, owner); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("accepted a valid prefix belonging to the previous adoption: %v", err)
	}
}

func TestOlderCompactionWriterClearsOnlySupersededProvenance(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.AppendInput(ctx, owner, "before roll"); err != nil {
		t.Fatal(err)
	}
	installSnapshotFixtureCompaction(t, store, owner)
	first := snapshotFixtureRead(t, store, owner)
	// Exercise the pre-0055 publication statement, including the case where
	// another successful attempt produces the same replacement bytes.
	for _, status := range []string{"rejected", ""} {
		id, _, err := store.BeginCompaction(ctx, owner, IntentPayload{Kind: PendingIntentCompaction}, first.Context(), nil, providerAttemptTestPolicy())
		if err != nil {
			t.Fatal(err)
		}
		tx, err := store.DB().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := fenceOwner(ctx, tx, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `WITH settled AS (UPDATE sampler_intent SET result_json='{}' WHERE id=$1 RETURNING id)
			UPDATE sampler_provider_attempt SET result_status=NULLIF($2,''),has_result_status=($2<>'')
			FROM settled WHERE intent_id=settled.id`, id, status); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET active_context_id=$2,
			pending_intent_kind=NULL,pending_intent_id=NULL WHERE id=$1`, owner.ConversationID, first.activeContextID); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		current := snapshotFixtureRead(t, store, owner)
		if status == "rejected" && current.currentAdoptionID != first.currentAdoptionID ||
			status == "" && current.currentAdoptionID != "" {
			t.Fatalf("incorrect current adoption after old writer settlement %q", status)
		}
	}
	if postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_compaction_adoption") != 1 {
		t.Fatal("legacy writer changed recorded history")
	}
}
