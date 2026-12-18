package sessionstore

import (
	"encoding/json"
	"errors"
	"testing"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

func TestToolRecordsKeepAbsoluteOrdinalsAcrossRepeatedCompaction(t *testing.T) {
	for api, modelCall := range modelCallsForTest() {
		t.Run(string(api), func(t *testing.T) {
			ctx := t.Context()
			store, _ := newTestStoreWithDSN(t)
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
			conversation, err := store.Read(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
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
			nested, err := store.RecordNested(WithNestedCell(ctx, cellID), owner, IntentTool, map[string]any{"tool_name": "fixture-tool"})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.CellResult(WithCellCall(ctx, call.CallID, true), owner, cellID, executionstate.CellLive); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishNested(ctx, owner, nested, map[string]any{"result": "recorded"}); err != nil {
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
				source, err := store.Read(ctx, owner)
				if err != nil {
					t.Fatal(err)
				}
				replacement, err := newNativeContext(api)
				if err != nil {
					t.Fatal(err)
				}
				if err := replacement.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "compacted summary"}}, protocol.RecordOrigin{}); err != nil {
					t.Fatal(err)
				}
				intent, _, err := store.BeginCompaction(ctx, owner, IntentPayload{Kind: PendingIntentCompaction}, source.Context(), nil, providerAttemptTestPolicy())
				if err != nil {
					t.Fatal(err)
				}
				if err := store.FinishCompaction(ctx, owner, intent, map[string]any{}, source.Context(), replacement, nil); err != nil {
					t.Fatal(err)
				}
				result, err := store.Read(ctx, owner)
				if err != nil {
					t.Fatal(err)
				}
				return result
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
