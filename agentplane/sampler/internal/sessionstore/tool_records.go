package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"iter"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/lib/pq"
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
	if err := persistToolCalls(ctx, tx, conversation.ID, slicesValues(conversation.pendingToolCalls)); err != nil {
		return err
	}
	if err := persistToolOutputs(ctx, tx, conversation.ID, conversation.pendingToolOutputs); err != nil {
		return err
	}
	conversation.pendingToolCalls = nil
	conversation.pendingToolOutputs = nil
	return nil
}

func slicesValues[T any](values []T) iter.Seq[T] {
	return func(yield func(T) bool) {
		for _, value := range values {
			if !yield(value) {
				return
			}
		}
	}
}

func archiveCalls(ctx context.Context, tx *sql.Tx, conversationID string, native protocol.Context) error {
	if err := native.CheckSettled(); err != nil {
		return err
	}
	return persistToolCalls(ctx, tx, conversationID, native.CallsAfter(0))
}

func persistToolCalls(ctx context.Context, tx *sql.Tx, conversationID string, calls iter.Seq[protocol.ToolInvocation]) error {
	unique := make(map[string]protocol.ToolInvocation)
	var ids pq.ByteaArray
	var encodings pq.StringArray
	var sourceRecords pq.Int64Array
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_tool_call(conversation_id,call_id,encoding,source_record)
		SELECT $1,call_id,encoding,source_record
		FROM unnest($2::bytea[],$3::text[],$4::bigint[]) AS calls(call_id,encoding,source_record)
		ON CONFLICT (conversation_id,call_id) DO NOTHING`, conversationID, ids, encodings, sourceRecords); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_archived_call(conversation_id,call_id,encoding,source_record)
		SELECT $1,call_id,encoding,source_record
		FROM unnest($2::bytea[],$3::text[],$4::bigint[]) AS calls(call_id,encoding,source_record)
		ON CONFLICT (conversation_id,call_id) DO NOTHING`, conversationID, ids, encodings, sourceRecords); err != nil {
		return err
	}

	stored, err := readToolCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	legacy, err := readLegacyArchivedCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	for id, want := range unique {
		if call, ok := stored[id]; !ok || call.Encoding != want.Encoding || call.SourceRecord != want.SourceRecord {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("tool call provenance changed at transcript record %d", want.SourceRecord)}
		}
		if call, ok := legacy[id]; !ok || call.Encoding != want.Encoding || call.SourceRecord != want.SourceRecord {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("archived tool call provenance changed at transcript record %d", want.SourceRecord)}
		}
	}
	return nil
}

func persistToolOutputs(ctx context.Context, tx *sql.Tx, conversationID string, outputs []toolOutputLink) error {
	if len(outputs) == 0 {
		return nil
	}
	ids := make(pq.ByteaArray, 0, len(outputs))
	sequences := make(pq.Int64Array, 0, len(outputs))
	kinds := make(pq.StringArray, 0, len(outputs))
	for _, output := range outputs {
		if !protocol.ValidCallID(output.CallID) || output.SourceRecord <= 0 ||
			(output.Kind != toolOutputResult && output.Kind != toolOutputNotification) {
			return protocol.ErrInvalid
		}
		ids = append(ids, []byte(output.CallID))
		sequences = append(sequences, int64(output.SourceRecord))
		kinds = append(kinds, output.Kind)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_tool_output(conversation_id,call_id,source_record,output_kind)
		SELECT $1,call_id,source_record,output_kind
		FROM unnest($2::bytea[],$3::bigint[],$4::text[]) AS outputs(call_id,source_record,output_kind)
		ON CONFLICT (conversation_id,call_id,source_record) DO NOTHING`, conversationID, ids, sequences, kinds); err != nil {
		return err
	}
	for i := range outputs {
		var kind string
		err := tx.QueryRowContext(ctx, `SELECT output_kind FROM sampler_tool_output
			WHERE conversation_id=$1 AND call_id=$2 AND source_record=$3`, conversationID, ids[i], sequences[i]).Scan(&kind)
		if err != nil {
			return err
		}
		if kind != outputs[i].Kind {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("tool output provenance changed at transcript record %d", outputs[i].SourceRecord)}
		}
	}
	return nil
}

func archivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, callIDs []string) (map[string]protocol.ToolInvocation, error) {
	ids := make(pq.ByteaArray, len(callIDs))
	for i, id := range callIDs {
		if !protocol.ValidCallID(id) {
			return nil, protocol.ErrInvalid
		}
		ids[i] = []byte(id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	current, err := readToolCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return nil, err
	}
	legacy, err := readLegacyArchivedCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return nil, err
	}
	for id, call := range legacy {
		if stored, ok := current[id]; ok {
			if stored.Encoding != call.Encoding || stored.SourceRecord != call.SourceRecord {
				return nil, &protocol.UnknownEffectError{Reason: fmt.Sprintf("archived tool call provenance changed at transcript record %d", call.SourceRecord)}
			}
			continue
		}
		current[id] = call
	}
	if len(legacy) > 0 {
		if err := persistToolCalls(ctx, tx, conversationID, slicesValues(mapValues(legacy))); err != nil {
			return nil, err
		}
	}
	return current, nil
}

func mapValues(values map[string]protocol.ToolInvocation) []protocol.ToolInvocation {
	out := make([]protocol.ToolInvocation, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

func readToolCalls(ctx context.Context, tx *sql.Tx, conversationID string, ids pq.ByteaArray) (map[string]protocol.ToolInvocation, error) {
	return readToolCallRows(ctx, tx, `sampler_tool_call`, conversationID, ids)
}

func readLegacyArchivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, ids pq.ByteaArray) (map[string]protocol.ToolInvocation, error) {
	return readToolCallRows(ctx, tx, `sampler_archived_call`, conversationID, ids)
}

func readToolCallRows(ctx context.Context, tx *sql.Tx, table, conversationID string, ids pq.ByteaArray) (map[string]protocol.ToolInvocation, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	query := `SELECT call_id,encoding,source_record FROM ` + table + `
		WHERE conversation_id=$1 AND call_id=ANY($2::bytea[])`
	rows, err := tx.QueryContext(ctx, query, conversationID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	calls := make(map[string]protocol.ToolInvocation)
	for rows.Next() {
		var id []byte
		var call protocol.ToolInvocation
		if err := rows.Scan(&id, &call.Encoding, &call.SourceRecord); err != nil {
			return nil, err
		}
		call.CallID = string(id)
		calls[call.CallID] = call
	}
	return calls, rows.Err()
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

func requireKnownToolCall(ctx context.Context, tx *sql.Tx, conversationID, callID string) (protocol.ToolInvocation, error) {
	calls, err := archivedCalls(ctx, tx, conversationID, []string{callID})
	if err != nil {
		return protocol.ToolInvocation{}, err
	}
	call, found := calls[callID]
	if !found {
		return protocol.ToolInvocation{}, protocol.ErrMissing
	}
	return call, nil
}

func persistCallForExecution(ctx context.Context, tx *sql.Tx, conversationID string, call protocol.ToolInvocation) error {
	if call.SourceRecord > 0 {
		return persistToolCalls(ctx, tx, conversationID, slicesValues([]protocol.ToolInvocation{call}))
	}
	_, err := requireKnownToolCall(ctx, tx, conversationID, call.CallID)
	return err
}

func linkToolExecution(ctx context.Context, tx *sql.Tx, owner Owner, callID, intentID string, kind IntentKind, cellID string) error {
	if callID == "" {
		return nil
	}
	if !protocol.ValidCallID(callID) ||
		(kind != IntentCell && kind != IntentTool && kind != IntentExecutor && kind != IntentInterruptProcess) {
		return protocol.ErrInvalid
	}
	if _, err := requireKnownToolCall(ctx, tx, owner.ConversationID, callID); err != nil {
		return err
	}
	if cellID != "" {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_cell
			WHERE id=$1 AND conversation_id=$2 AND generation=$3)`, cellID, owner.ConversationID, owner.Generation).Scan(&found); err != nil {
			return err
		}
		if !found {
			return protocol.ErrMissing
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sampler_tool_execution(conversation_id,call_id,intent_id,generation,effect_kind,cell_id)
		VALUES($1,$2,$3,$4,$5,$6)`, owner.ConversationID, []byte(callID), intentID, owner.Generation, kind, nullableStringValue(cellID))
	return err
}

func linkCellToToolCall(ctx context.Context, tx *sql.Tx, owner Owner, callID, cellID string) error {
	if callID == "" {
		return nil
	}
	if _, err := requireKnownToolCall(ctx, tx, owner.ConversationID, callID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE sampler_tool_execution SET cell_id=$3
		WHERE conversation_id=$1 AND call_id=$2 AND generation=$4 AND effect_kind='cell'
			AND (cell_id IS NULL OR cell_id=$3)`, owner.ConversationID, []byte(callID), cellID, owner.Generation)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_tool_execution
			WHERE conversation_id=$1 AND call_id=$2 AND generation=$3 AND effect_kind='cell')`,
			owner.ConversationID, []byte(callID), owner.Generation).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return protocol.ErrMissing
		}
		return protocol.ErrInvalid
	}
	return nil
}

type toolExecutionContextKey struct{}

type toolExecutionContext struct {
	callID string
	cellID string
}

// WithToolExecution carries the model call and cell through nested executor calls.
func WithToolExecution(ctx context.Context, callID, cellID string) context.Context {
	return context.WithValue(ctx, toolExecutionContextKey{}, toolExecutionContext{callID: callID, cellID: cellID})
}

// ToolExecutionFromContext returns the model call and cell responsible for a nested effect.
func ToolExecutionFromContext(ctx context.Context) (callID, cellID string, found bool) {
	value, found := ctx.Value(toolExecutionContextKey{}).(toolExecutionContext)
	return value.callID, value.cellID, found
}

func nullableStringValue(value string) any {
	if value == "" {
		return nil
	}
	return value
}
