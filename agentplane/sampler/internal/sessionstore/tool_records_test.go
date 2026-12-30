package sessionstore

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

func seedPendingToolCall(t *testing.T, store *Store, api protocol.APIStyle, modelCall json.RawMessage) (Owner, string) {
	t.Helper()
	ctx := t.Context()
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Model: "fixture-model", Cwd: "/fixture"}}
	session, err := openStoreSession(t, store, request, peertls.SessionsURI, api)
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
	if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), []json.RawMessage{modelCall}, nil); err != nil {
		t.Fatal(err)
	}
	return owner, sampling
}

func compactedSummary(t *testing.T, api protocol.APIStyle) protocol.Context {
	t.Helper()
	replacement, err := newNativeContext(api)
	if err != nil {
		t.Fatal(err)
	}
	if err := replacement.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "compacted summary"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	return replacement
}

func TestToolRecordsKeepAbsoluteOrdinalsAcrossRepeatedCompaction(t *testing.T) {
	for api, modelCall := range modelCallsForTest() {
		t.Run(string(api), func(t *testing.T) {
			ctx := t.Context()
			store, _ := newTestStoreWithDSN(t)
			owner, _ := seedPendingToolCall(t, store, api, modelCall)
			conversation := snapshotFixtureRead(t, store, owner)
			call, err := conversation.Transcript.FindCall("async-call")
			if err != nil || call.SourceRecord <= 0 {
				t.Fatalf("call=%+v err=%v", call, err)
			}
			var storedEncoding string
			var storedSource int64
			if err := store.DB().QueryRowContext(ctx, `SELECT encoding,source_record FROM sampler_tool_call
				WHERE conversation_id=$1 AND call_id=$2`, owner.ConversationID, []byte(call.CallID)).Scan(&storedEncoding, &storedSource); err != nil {
				t.Fatal(err)
			}
			if storedEncoding != string(call.Encoding) || storedSource != int64(call.SourceRecord) {
				t.Fatalf("stored call=(%s,%d), want (%s,%d)", storedEncoding, storedSource, call.Encoding, call.SourceRecord)
			}

			cellIntent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			cellID := "fixture-live-cell"
			// The delegate can run before the host acknowledges the start.
			nested, err := store.RecordToolIntent(WithNestedCell(ctx, cellID), owner, &intentrecord.ToolRequest{ToolName: "fixture-tool"})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.CellResult(WithCellCall(ctx, call.CallID, true), owner, cellID, executionstate.CellLive); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishToolIntent(ctx, owner, nested, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: []byte(`"recorded"`)}}); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishTool(ctx, owner, cellIntent, call, ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "yielded"}}}); err != nil {
				t.Fatal(err)
			}
			var executionLinks, cellLinks int
			if err := store.DB().QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE effect_kind='cell' AND cell_id=$3)
				FROM sampler_tool_execution WHERE conversation_id=$1 AND call_id=$2`, owner.ConversationID, []byte(call.CallID), cellID).Scan(&executionLinks, &cellLinks); err != nil {
				t.Fatal(err)
			}
			if executionLinks != 2 || cellLinks != 1 {
				t.Fatalf("execution links=%d, linked cell executions=%d; want 2 and 1", executionLinks, cellLinks)
			}
			if _, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil); !errors.Is(err, protocol.ErrPrecondition) {
				t.Fatalf("answered call was dispatchable again: %v", err)
			}

			compact := func() *Conversation {
				t.Helper()
				source := snapshotFixtureRead(t, store, owner)
				replacement := compactedSummary(t, api)
				intent, _, err := store.BeginCompaction(ctx, owner, IntentPayload{Kind: PendingIntentCompaction}, source.Context(), nil, providerAttemptTestPolicy())
				if err != nil {
					t.Fatal(err)
				}
				if err := store.FinishCompaction(ctx, owner, intent, testsupport.ResponsesResult(), source.Context(), replacement, nil); err != nil {
					t.Fatal(err)
				}
				return snapshotFixtureRead(t, store, owner)
			}

			first := compact()
			firstBoundary := first.boundary.Count
			if err := store.QueueNotification(ctx, owner, call.CallID, cellID, "first late output"); err != nil {
				t.Fatal(err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); err != nil || !drained {
				t.Fatalf("first late output drain=%v err=%v", drained, err)
			}
			second := compact()
			secondBoundary := second.boundary.Count
			if secondBoundary != firstBoundary+1 {
				t.Fatalf("second boundary=%d, first=%d; want one late transcript record between them", secondBoundary, firstBoundary)
			}
			if err := store.QueueNotification(ctx, owner, call.CallID, cellID, "second late output"); err != nil {
				t.Fatal(err)
			}
			if drained, err := store.DrainNotifications(ctx, owner); err != nil || !drained {
				t.Fatalf("second late output drain=%v err=%v", drained, err)
			}

			rows, err := store.DB().QueryContext(ctx, `SELECT source_record,output_kind FROM sampler_tool_output
				WHERE conversation_id=$1 AND call_id=$2 ORDER BY source_record`, owner.ConversationID, []byte(call.CallID))
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var outputs []struct {
				source int64
				kind   string
			}
			for rows.Next() {
				var output struct {
					source int64
					kind   string
				}
				if err := rows.Scan(&output.source, &output.kind); err != nil {
					t.Fatal(err)
				}
				outputs = append(outputs, output)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if len(outputs) != 3 || outputs[0].source != int64(call.SourceRecord+1) || outputs[0].kind != toolOutputResult ||
				outputs[1].source != int64(firstBoundary+1) || outputs[1].kind != toolOutputNotification ||
				outputs[2].source != int64(secondBoundary+1) || outputs[2].kind != toolOutputNotification {
				t.Fatalf("tool outputs=%+v, want result then absolute late output ordinals %d and %d", outputs, firstBoundary+1, secondBoundary+1)
			}
			var duplicateExecutions int
			if err := store.DB().QueryRowContext(ctx, `SELECT count(*) FROM sampler_tool_execution
				WHERE conversation_id=$1 AND call_id=$2 AND effect_kind='cell'`, owner.ConversationID, []byte(call.CallID)).Scan(&duplicateExecutions); err != nil {
				t.Fatal(err)
			}
			if duplicateExecutions != 1 {
				t.Fatalf("cell executions=%d, want exactly one after repeated outputs", duplicateExecutions)
			}
		})
	}
}

func TestParallelToolCallsKeepIndependentDispatchAndOutput(t *testing.T) {
	for api, records := range map[protocol.APIStyle][]json.RawMessage{
		protocol.APIStyleResponses: {
			json.RawMessage(`{"type":"function_call","call_id":"first","name":"exec","arguments":"{}"}`),
			json.RawMessage(`{"type":"function_call","call_id":"second","name":"exec","arguments":"{}"}`),
		},
		protocol.APIStyleChatCompletions: {
			json.RawMessage(`{"role":"assistant","tool_calls":[
				{"id":"first","type":"function","function":{"name":"exec","arguments":"{}"}},
				{"id":"second","type":"function","function":{"name":"exec","arguments":"{}"}}]}`),
		},
		protocol.APIStyleAnthropicMessages: {
			json.RawMessage(`{"id":"msg_calls","role":"assistant","content":[
				{"type":"tool_use","id":"first","name":"exec","input":{}},
				{"type":"tool_use","id":"second","name":"exec","input":{}}],"stop_reason":"tool_use"}`),
		},
	} {
		t.Run(string(api), func(t *testing.T) {
			ctx := t.Context()
			store := newTestStore(t)
			request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Model: "fixture-model", Cwd: "/fixture"}}
			session, err := openStoreSession(t, store, request, peertls.SessionsURI, api)
			if err != nil {
				t.Fatal(err)
			}
			owner := claim(t, store, session)
			if err := store.AppendInput(ctx, owner, "run both"); err != nil {
				t.Fatal(err)
			}
			sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), records, nil); err != nil {
				t.Fatal(err)
			}

			for index, id := range []string{"first", "second"} {
				conversation := snapshotFixtureRead(t, store, owner)
				call, err := conversation.Transcript.FindCall(id)
				if err != nil {
					t.Fatal(err)
				}
				forged := call
				forged.CallID = "unknown"
				if _, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &forged}, nil, nil); !errors.Is(err, protocol.ErrPrecondition) {
					t.Fatalf("admitted unknown call at a valid ordinal: %v", err)
				}
				intent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.FinishTool(ctx, owner, intent, call, ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: id}}}); err != nil {
					t.Fatal(err)
				}
				var source, output int
				if err := store.DB().QueryRowContext(ctx, `SELECT c.source_record,o.source_record
					FROM sampler_tool_call c JOIN sampler_tool_dispatch d USING (conversation_id,call_id)
					JOIN sampler_tool_output o USING (conversation_id,call_id)
					WHERE c.conversation_id=$1 AND c.call_id=$2 AND d.intent_id=$3`, owner.ConversationID, []byte(id), intent).Scan(&source, &output); err != nil {
					t.Fatal(err)
				}
				if source != 2+min(index, len(records)-1) || output != 2+len(records)+index {
					t.Fatalf("%s has source %d, output %d for %d provider records", id, source, output, len(records))
				}
			}
		})
	}
}
