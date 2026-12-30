package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// payloadChunkKey is a session_view_payload_chunk primary key.
type payloadChunkKey struct {
	SessionID       uuid.UUID `json:"session_id"`
	ProjectionEpoch string    `json:"projection_epoch"`
	OwnerCursor     int64     `json:"owner_cursor"`
	OwnerID         string    `json:"owner_id"`
	Field           string    `json:"field"`
	Generation      int64     `json:"generation"`
	ChunkIndex      int64     `json:"chunk_index"`
}

func (k *payloadChunkKey) fields() []any {
	return []any{&k.SessionID, &k.ProjectionEpoch, &k.OwnerCursor, &k.OwnerID, &k.Field, &k.Generation, &k.ChunkIndex}
}

func (k payloadChunkKey) args() []any {
	return []any{k.SessionID, k.ProjectionEpoch, k.OwnerCursor, k.OwnerID, k.Field, k.Generation, k.ChunkIndex}
}

var payloadChunkColumns = []string{"session_id", "projection_epoch", "owner_cursor", "owner_id", "field", "generation", "chunk_index"}

// chunkKey is the primary key columns of alias, as a row.
func chunkKey(alias string) string {
	return "(" + alias + "." + strings.Join(payloadChunkColumns, ", "+alias+".") + ")"
}

// keyParams is a row of the seven parameters from $first.
func keyParams(first int) string {
	params := make([]string, len(payloadChunkColumns))
	for i := range params {
		params[i] = fmt.Sprintf("$%d", first+i)
	}
	return "(" + strings.Join(params, ", ") + ")"
}

// payloadChunkContent fills `content` from the JSON string in `text`, decoded as History's reader decodes it. A
// batch visits at most page keys, cut short once their stored `text` passes maxStoredBytes.
func payloadChunkContent(page int, maxStoredBytes int64) background.Batch[payloadChunkKey] {
	return func(ctx context.Context, tx *sql.Tx, after *payloadChunkKey) (background.Step[payloadChunkKey], error) {
		var step background.Step[payloadChunkKey]
		var afterClause, rangeClause string
		var args []any
		if after != nil {
			afterClause = " WHERE " + chunkKey("c") + " > " + keyParams(1)
			rangeClause = chunkKey("c") + " > " + keyParams(1) + " AND "
			args = after.args()
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf("SELECT %s, pg_column_size(c.text) FROM session_view_payload_chunk c%s ORDER BY %s LIMIT %d",
			strings.Join(payloadChunkColumns, ", "), afterClause, strings.Join(payloadChunkColumns, ", "), page), args...)
		if err != nil {
			return step, err
		}
		var last *payloadChunkKey
		var storedBytes int64
		for (last == nil || storedBytes <= maxStoredBytes) && rows.Next() {
			var key payloadChunkKey
			var size int64
			if err := rows.Scan(append(key.fields(), &size)...); err != nil {
				rows.Close()
				return step, err
			}
			last, storedBytes = &key, storedBytes+size
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		if last == nil {
			return step, nil
		}
		step.Next = last

		// The rows of (after, last] that still lack content, those of them this batch locked, and their text.
		rangeClause += chunkKey("c") + " <= " + keyParams(len(args)+1)
		rows, err = tx.QueryContext(ctx, `
			WITH pending AS MATERIALIZED (
				SELECT `+strings.Join(payloadChunkColumns, ", ")+` FROM session_view_payload_chunk c
				WHERE `+rangeClause+` AND c.content IS NULL
			), locked AS MATERIALIZED (
				SELECT c.`+strings.Join(payloadChunkColumns, ", c.")+`, c.text FROM session_view_payload_chunk c
				JOIN pending p ON `+chunkKey("c")+` = `+chunkKey("p")+`
				WHERE c.content IS NULL FOR UPDATE OF c SKIP LOCKED
			)
			SELECT (SELECT count(*) FROM pending), locked.* FROM (SELECT) AS one LEFT JOIN locked ON true`,
			append(args, last.args()...)...)
		if err != nil {
			return step, err
		}
		var sessions, epochs, owners, fields pq.StringArray
		var cursors, generations, indexes pq.Int64Array
		var contents pq.ByteaArray
		var pending int64
		for rows.Next() {
			var session uuid.NullUUID
			var epoch, owner, field sql.NullString
			var cursor, generation, index sql.NullInt64
			var encoded []byte
			if err := rows.Scan(&pending, &session, &epoch, &cursor, &owner, &field, &generation, &index, &encoded); err != nil {
				rows.Close()
				return step, err
			}
			if !session.Valid {
				continue
			}
			var text string
			if err := json.Unmarshal(encoded, &text); err != nil {
				rows.Close()
				return step, fmt.Errorf("decode chunk %d of %s %s in Session %s: %w", index.Int64, owner.String, field.String, session.UUID, err)
			}
			sessions = append(sessions, session.UUID.String())
			epochs = append(epochs, epoch.String)
			cursors = append(cursors, cursor.Int64)
			owners = append(owners, owner.String)
			fields = append(fields, field.String)
			generations = append(generations, generation.Int64)
			indexes = append(indexes, index.Int64)
			contents = append(contents, []byte(text))
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		step.Skipped = pending - int64(len(contents))
		if len(contents) == 0 {
			return step, nil
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE session_view_payload_chunk c SET content = u.content
			FROM unnest($1::uuid[], $2::text[], $3::bigint[], $4::text[], $5::text[], $6::bigint[], $7::bigint[], $8::bytea[])
				AS u(`+strings.Join(payloadChunkColumns, ", ")+`, content)
			WHERE `+chunkKey("c")+` = `+chunkKey("u"),
			sessions, epochs, cursors, owners, fields, generations, indexes, contents)
		if err != nil {
			return step, err
		}
		step.Rows, err = result.RowsAffected()
		return step, err
	}
}
