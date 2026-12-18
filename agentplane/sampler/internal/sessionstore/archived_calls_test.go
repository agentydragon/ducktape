package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/lib/pq"
)

func TestArchiveCalls(t *testing.T) {
	store, session, _ := claimedSession(t)
	conversationID := session.ConversationID
	other := openSessionForStore(t, store, "").ConversationID
	var contextID string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT transcript_context_id FROM sampler_conversation WHERE id=$1`, conversationID).Scan(&contextID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_transcript_record(conversation_id,sequence,context_id)
		SELECT $1,sequence,$2 FROM generate_series(1,14) AS seq(sequence) ON CONFLICT(conversation_id,sequence) DO NOTHING`, conversationID, contextID); err != nil {
		t.Fatal(err)
	}
	longID := strings.Repeat("é", 126) + "\x00end"
	_, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_archived_call(conversation_id,call_id,encoding,source_record)
		VALUES ($1,$2,'json',1)`, conversationID, []byte(longID+"x"))
	var constraint *pq.Error
	if !errors.As(err, &constraint) || constraint.Code != "23514" {
		t.Fatalf("expected a check violation for a 257-byte ID, got %v", err)
	}
	first := responses.Item{Type: responses.ItemFunctionCall, CallID: longID, Name: "exec", Arguments: "{}"}
	second := responses.Item{Type: responses.ItemCustomToolCall, CallID: "custom", Name: "exec", Input: "text(1)"}
	appendAnswered := func(native *responses.Context, items ...responses.Item) {
		t.Helper()
		for _, item := range items {
			wire, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			if err := native.AppendRecords([]json.RawMessage{wire}); err != nil {
				t.Fatal(err)
			}
			call, err := native.FindCall(item.CallID)
			if err != nil {
				t.Fatal(err)
			}
			if err := native.AppendToolResult(call, nil, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	withTx := func(run func(context.Context, *sql.Tx) error) error {
		return store.transaction(t.Context(), "sampler.test_archive_calls", run)
	}
	archive := func(native *responses.Context) error {
		return withTx(func(ctx context.Context, tx *sql.Tx) error {
			return archiveCalls(ctx, tx, conversationID, native)
		})
	}
	suffix := &responses.Context{}
	if err := suffix.SetRecordOffset(10); err != nil {
		t.Fatal(err)
	}
	appendAnswered(suffix, first)
	if err := archive(suffix); err != nil {
		t.Fatal(err)
	}
	// An older writer can restore the whole transcript before the next compaction.
	whole := &responses.Context{}
	for range 10 {
		if err := whole.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "prefix"}}, protocol.RecordOrigin{}); err != nil {
			t.Fatal(err)
		}
	}
	appendAnswered(whole, first, second)
	if err := archive(whole); err != nil {
		t.Fatalf("rearchive with initial and new calls: %v", err)
	}
	changed := &responses.Context{}
	appendAnswered(changed, first)
	if err := archive(changed); !errors.As(err, new(*protocol.UnknownEffectError)) {
		t.Fatalf("rearchive accepted changed source records: %v", err)
	}
	wantFirst := protocol.ToolInvocation{CallID: longID, Encoding: protocol.ExecEncodingJSON, SourceRecord: 11}
	wantSecond := protocol.ToolInvocation{CallID: "custom", Encoding: protocol.ExecEncodingFreeform, SourceRecord: 13}
	if err := withTx(func(ctx context.Context, tx *sql.Tx) error {
		calls, err := archivedCalls(ctx, tx, conversationID, []string{longID, "custom", "missing", strings.TrimSuffix(longID, "end")})
		if err != nil {
			return err
		}
		if len(calls) != 2 || calls[longID] != wantFirst || calls["custom"] != wantSecond {
			t.Errorf("wrong archived projection, got %d calls with source records %d and %d", len(calls), calls[longID].SourceRecord, calls["custom"].SourceRecord)
		}
		if err := checkArchivedCalls(ctx, tx, conversationID, whole.CallsAfter(0)); !errors.As(err, new(*protocol.UnknownEffectError)) {
			t.Errorf("reused archived call ID was accepted: %v", err)
		}
		return checkArchivedCalls(ctx, tx, other, whole.CallsAfter(0))
	}); err != nil {
		t.Fatal(err)
	}
}
