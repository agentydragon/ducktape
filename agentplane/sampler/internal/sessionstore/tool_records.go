package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const (
	toolOutputResult       = "result"
	toolOutputNotification = "notification"
)

type toolOutputLink struct {
	CallID       string
	SourceRecord int
	Kind         string
}

func persistPendingToolRecords(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	if err := persistToolCalls(ctx, tx, conversation.ID, slices.Values(conversation.pendingToolCalls)); err != nil {
		return err
	}
	if err := persistToolOutputs(ctx, tx, conversation.ID, conversation.pendingToolOutputs); err != nil {
		return err
	}
	conversation.pendingToolCalls = nil
	conversation.pendingToolOutputs = nil
	return nil
}

func archiveCalls(ctx context.Context, tx *sql.Tx, conversationID string, native protocol.Context) error {
	if err := native.CheckSettled(); err != nil {
		return err
	}
	return persistToolCalls(ctx, tx, conversationID, native.CallsAfter(0))
}

func persistToolCalls(ctx context.Context, tx *sql.Tx, conversationID string, calls iter.Seq[protocol.ToolInvocation]) error {
	unique := make(map[string]protocol.ToolInvocation)
	var ids [][]byte
	var encodings []string
	var sourceRecords []int64
	for call := range calls {
		if !call.HasValidArchivedReference() {
			return protocol.ErrInvalid
		}
		if previous, exists := unique[call.CallID]; exists {
			if previous.Encoding != call.Encoding || previous.SourceRecord != call.SourceRecord {
				return &protocol.UnknownEffectError{Reason: fmt.Sprintf("tool call %q has conflicting transcript provenance", call.CallID)}
			}
			continue
		}
		unique[call.CallID] = call
		ids = append(ids, []byte(call.CallID))
		encodings = append(encodings, string(call.Encoding))
		sourceRecords = append(sourceRecords, int64(call.SourceRecord))
	}
	if len(ids) == 0 {
		return nil
	}
	inserted, err := sqlcdb.New(tx).InsertToolCalls(ctx, sqlcdb.InsertToolCallsParams{
		ConversationID: conversationID, CallIds: ids, Encodings: encodings, SourceRecords: sourceRecords,
	})
	if err != nil || inserted == int64(len(unique)) {
		return err
	}
	stored, err := readToolCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	for id, want := range unique {
		if call, ok := stored[id]; !ok || call.Encoding != want.Encoding || call.SourceRecord != want.SourceRecord {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("tool call provenance changed at transcript record %d", want.SourceRecord)}
		}
	}
	return nil
}

func persistToolOutputs(ctx context.Context, tx *sql.Tx, conversationID string, outputs []toolOutputLink) error {
	if len(outputs) == 0 {
		return nil
	}
	ids := make([][]byte, 0, len(outputs))
	sequences := make([]int64, 0, len(outputs))
	kinds := make([]string, 0, len(outputs))
	for _, output := range outputs {
		if !protocol.ValidCallID(output.CallID) || output.SourceRecord <= 0 ||
			(output.Kind != toolOutputResult && output.Kind != toolOutputNotification) {
			return protocol.ErrInvalid
		}
		ids = append(ids, []byte(output.CallID))
		sequences = append(sequences, int64(output.SourceRecord))
		kinds = append(kinds, output.Kind)
	}
	return sqlcdb.New(tx).InsertToolOutputs(ctx, sqlcdb.InsertToolOutputsParams{
		ConversationID: conversationID, CallIds: ids, SourceRecords: sequences, OutputKinds: kinds,
	})
}

func archivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, callIDs []string) (map[string]protocol.ToolInvocation, error) {
	ids := make([][]byte, len(callIDs))
	for i, id := range callIDs {
		if !protocol.ValidCallID(id) {
			return nil, protocol.ErrInvalid
		}
		ids[i] = []byte(id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return readToolCalls(ctx, tx, conversationID, ids)
}

func readToolCalls(ctx context.Context, tx *sql.Tx, conversationID string, ids [][]byte) (map[string]protocol.ToolInvocation, error) {
	rows, err := sqlcdb.New(tx).ToolCalls(ctx, conversationID, ids)
	if err != nil {
		return nil, err
	}
	calls := make(map[string]protocol.ToolInvocation, len(rows))
	for _, row := range rows {
		calls[string(row.CallID)] = protocol.ToolInvocation{
			CallID: string(row.CallID), Encoding: protocol.ExecEncoding(row.Encoding), SourceRecord: int(row.SourceRecord),
		}
	}
	return calls, nil
}

func checkArchivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, calls iter.Seq[protocol.ToolInvocation]) error {
	var ids []string
	for call := range calls {
		ids = append(ids, call.CallID)
	}
	stored, err := archivedCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if call, ok := stored[id]; ok {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("duplicate tool call from archived transcript record %d", call.SourceRecord)}
		}
	}
	return nil
}

// Validate against the owner-fenced native transcript. An indexed call may
// already have been answered by an older writer without an output link.
func persistCallForExecution(ctx context.Context, tx *sql.Tx, conversation *Conversation, call protocol.ToolInvocation) error {
	if conversation.Transcript != nil {
		// The direct handoff can only dispatch a call just accepted in this transaction.
		if !slices.ContainsFunc(conversation.pendingToolCalls, call.MatchesRecord) {
			return protocol.ErrPrecondition
		}
		return persistPendingToolRecords(ctx, tx, conversation)
	}
	// Do not publish a partial checkpoint after reading only the transcript.
	snapshot := *conversation
	if err := loadConversationContexts(ctx, tx, &snapshot, false); err != nil {
		return err
	}
	pending, err := snapshot.Transcript.PendingCalls()
	if err != nil {
		return err
	}
	for _, original := range pending {
		if call.MatchesRecord(original) {
			// A pre-upgrade owner may have accepted this call before yielding.
			return persistToolCalls(ctx, tx, conversation.ID, slices.Values([]protocol.ToolInvocation{original}))
		}
	}
	return protocol.ErrPrecondition
}

// A wait observes an existing cell. Only the original execute owns its delegates.
type cellCall struct {
	callID     string
	startsCell bool
}

type (
	cellCallKey   struct{}
	nestedCellKey struct{}
)

func WithCellCall(ctx context.Context, callID string, startsCell bool) context.Context {
	return context.WithValue(ctx, cellCallKey{}, cellCall{callID: callID, startsCell: startsCell})
}

// WithNestedCell carries the host handle through the tool and its executor calls.
func WithNestedCell(ctx context.Context, cellID string) context.Context {
	return context.WithValue(ctx, nestedCellKey{}, cellID)
}

func linkCellToToolCall(ctx context.Context, tx *sql.Tx, owner Owner, cellID string) error {
	call, ok := ctx.Value(cellCallKey{}).(cellCall)
	if !ok {
		return nil
	}
	updated, err := sqlcdb.New(tx).LinkCellToToolCall(ctx, sqlcdb.LinkCellToToolCallParams{
		CellID: cellID, StartsCell: call.startsCell, ConversationID: owner.ConversationID, CallID: []byte(call.callID),
		Generation: int32(owner.Generation),
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return protocol.ErrPrecondition
	}
	return nil
}
