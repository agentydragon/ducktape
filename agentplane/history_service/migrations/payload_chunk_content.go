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

// payloadChunkKeys are primary keys as parallel arrays, the arguments of unnestKeys.
type payloadChunkKeys struct {
	sessions, epochs, owners, fields pq.StringArray
	cursors, generations, indexes    pq.Int64Array
}

func (k *payloadChunkKeys) add(key payloadChunkKey) {
	k.sessions = append(k.sessions, key.SessionID.String())
	k.epochs = append(k.epochs, key.ProjectionEpoch)
	k.cursors = append(k.cursors, key.OwnerCursor)
	k.owners = append(k.owners, key.OwnerID)
	k.fields = append(k.fields, key.Field)
	k.generations = append(k.generations, key.Generation)
	k.indexes = append(k.indexes, key.ChunkIndex)
}

func (k payloadChunkKeys) args() []any {
	return []any{k.sessions, k.epochs, k.cursors, k.owners, k.fields, k.generations, k.indexes}
}

// unnestKeys turns $1 to $7, a payloadChunkKeys, into rows.
const unnestKeys = "unnest($1::uuid[], $2::text[], $3::bigint[], $4::text[], $5::text[], $6::bigint[], $7::bigint[])"

// payloadChunkContent fills `content` from the JSON string in `text`, decoded as History's reader decodes it. A
// batch visits at most page keys, cut short once the stored `text` of those lacking content passes maxStoredBytes.
//
// Later statements take the page's keys as arrays, not as a key range: PostgreSQL estimates a range between two
// composite keys from the first column alone, so on staging it planned a scan of the whole table for each batch.
func payloadChunkContent(page int, maxStoredBytes int64) background.Batch[payloadChunkKey] {
	return func(ctx context.Context, tx *sql.Tx, after *payloadChunkKey) (background.Step[payloadChunkKey], error) {
		var step background.Step[payloadChunkKey]
		var afterClause string
		var args []any
		if after != nil {
			afterClause = " WHERE " + chunkKey("c") + " > " + keyParams(1)
			args = after.args()
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(
			"SELECT %s, c.content IS NULL, pg_column_size(c.text) FROM session_view_payload_chunk c%s ORDER BY %s LIMIT %d",
			strings.Join(payloadChunkColumns, ", "), afterClause, strings.Join(payloadChunkColumns, ", "), page), args...)
		if err != nil {
			return step, err
		}
		var pending payloadChunkKeys
		var storedBytes int64
		for storedBytes <= maxStoredBytes && rows.Next() {
			var key payloadChunkKey
			var missing bool
			var size int64
			if err := rows.Scan(append(key.fields(), &missing, &size)...); err != nil {
				rows.Close()
				return step, err
			}
			step.Next = &key
			if missing {
				pending.add(key)
				storedBytes += size
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		if len(pending.sessions) == 0 {
			return step, nil
		}

		rows, err = tx.QueryContext(ctx, `
			SELECT c.`+strings.Join(payloadChunkColumns, ", c.")+`, c.text FROM session_view_payload_chunk c
			JOIN `+unnestKeys+` AS k(`+strings.Join(payloadChunkColumns, ", ")+`) ON `+chunkKey("c")+` = `+chunkKey("k")+`
			WHERE c.content IS NULL FOR UPDATE OF c SKIP LOCKED`, pending.args()...)
		if err != nil {
			return step, err
		}
		var filled payloadChunkKeys
		var contents pq.ByteaArray
		for rows.Next() {
			var key payloadChunkKey
			var encoded []byte
			if err := rows.Scan(append(key.fields(), &encoded)...); err != nil {
				rows.Close()
				return step, err
			}
			var text string
			if err := json.Unmarshal(encoded, &text); err != nil {
				rows.Close()
				return step, fmt.Errorf("decode chunk %d of %s %s in Session %s: %w", key.ChunkIndex, key.OwnerID, key.Field, key.SessionID, err)
			}
			filled.add(key)
			contents = append(contents, []byte(text))
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		step.Skipped = int64(len(pending.sessions) - len(filled.sessions))
		if len(contents) == 0 {
			return step, nil
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE session_view_payload_chunk c SET content = u.content
			FROM unnest($1::uuid[], $2::text[], $3::bigint[], $4::text[], $5::text[], $6::bigint[], $7::bigint[], $8::bytea[])
				AS u(`+strings.Join(payloadChunkColumns, ", ")+`, content)
			WHERE `+chunkKey("c")+` = `+chunkKey("u"),
			append(filled.args(), contents)...)
		if err != nil {
			return step, err
		}
		step.Rows, err = result.RowsAffected()
		return step, err
	}
}
