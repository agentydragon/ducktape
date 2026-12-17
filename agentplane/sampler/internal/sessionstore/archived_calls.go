package sessionstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/lib/pq"
)

func archiveCalls(ctx context.Context, tx *sql.Tx, conversationID string, native protocol.Context) error {
	if err := native.CheckSettled(); err != nil {
		return err
	}
	var ids pq.ByteaArray
	var encodings pq.StringArray
	var sourceRecords pq.Int64Array
	for call := range native.Calls() {
		ids = append(ids, []byte(call.CallID))
		encodings = append(encodings, string(call.Encoding))
		sourceRecords = append(sourceRecords, int64(call.SourceRecord))
	}
	if len(ids) == 0 {
		return nil
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO sampler_archived_call(conversation_id,call_id,encoding,source_record)
		SELECT $1,call_id,encoding,source_record
		FROM unnest($2::bytea[],$3::text[],$4::bigint[]) AS calls(call_id,encoding,source_record)
		ON CONFLICT (conversation_id,call_id_hash) DO NOTHING`, conversationID, ids, encodings, sourceRecords)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == int64(len(ids)) {
		return err
	}
	// An older writer can drop the transcript boundary and cause these calls to be archived
	// again. Verify the exact ID and immutable position before accepting the replay.
	stored, err := readArchivedCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	for i, id := range ids {
		call := stored[string(id)]
		if string(call.Encoding) != encodings[i] || int64(call.SourceRecord) != sourceRecords[i] {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("archived tool call provenance changed at transcript record %d", sourceRecords[i])}
		}
	}
	return nil
}

func archivedCall(ctx context.Context, tx *sql.Tx, conversationID, callID string) (protocol.ToolInvocation, error) {
	calls, err := archivedCalls(ctx, tx, conversationID, []string{callID})
	if err != nil {
		return protocol.ToolInvocation{}, err
	}
	call, ok := calls[callID]
	if !ok {
		return protocol.ToolInvocation{}, protocol.ErrMissing
	}
	return call, nil
}

func archivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, ids []string) (map[string]protocol.ToolInvocation, error) {
	encoded := make(pq.ByteaArray, len(ids))
	for i, id := range ids {
		encoded[i] = []byte(id)
	}
	return readArchivedCalls(ctx, tx, conversationID, encoded)
}

func readArchivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, ids pq.ByteaArray) (map[string]protocol.ToolInvocation, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT archived.call_id,archived.encoding,archived.source_record
		FROM unnest($2::bytea[]) AS wanted(call_id)
		JOIN sampler_archived_call AS archived ON archived.conversation_id=$1
		AND archived.call_id_hash=sha256(wanted.call_id) AND archived.call_id=wanted.call_id`, conversationID, ids)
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

func checkArchivedCalls(ctx context.Context, tx *sql.Tx, conversationID string, calls []protocol.ToolInvocation) error {
	ids := make([]string, len(calls))
	for i, call := range calls {
		ids[i] = call.CallID
	}
	stored, err := archivedCalls(ctx, tx, conversationID, ids)
	if err != nil {
		return err
	}
	for _, call := range calls {
		if archived, ok := stored[call.CallID]; ok {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("duplicate tool call from archived transcript record %d", archived.SourceRecord)}
		}
	}
	return nil
}
