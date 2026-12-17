package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"iter"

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
	for call := range native.CallsAfter(0) {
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
		ON CONFLICT (conversation_id,call_id) DO NOTHING`, conversationID, ids, encodings, sourceRecords)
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
	rows, err := tx.QueryContext(ctx, `SELECT call_id,encoding,source_record FROM sampler_archived_call
		WHERE conversation_id=$1 AND call_id=ANY($2::bytea[])`, conversationID, ids)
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
	var ids pq.ByteaArray
	for call := range calls {
		ids = append(ids, []byte(call.CallID))
	}
	if len(ids) == 0 {
		return nil
	}
	var source int
	err := tx.QueryRowContext(ctx, `SELECT source_record FROM sampler_archived_call
		WHERE conversation_id=$1 AND call_id=ANY($2::bytea[]) LIMIT 1`, conversationID, ids).Scan(&source)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return &protocol.UnknownEffectError{Reason: fmt.Sprintf("duplicate tool call from archived transcript record %d", source)}
}
