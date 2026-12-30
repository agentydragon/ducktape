-- name: PayloadExtent :one
SELECT chunk_count, content_bytes FROM session_view_payload_manifest WHERE session_id = $1 AND projection_epoch = $2 AND owner_cursor = $3 AND owner_id = $4 AND field = $5
        AND generation = $6 AND revision_cursor = $7;

-- name: InsertManifest :exec
INSERT INTO session_view_payload_manifest
        (session_id, projection_epoch, owner_cursor, owner_id, field, generation, revision_cursor, chunk_count, content_bytes)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: InsertChunk :exec
INSERT INTO session_view_payload_chunk
        (session_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index, text, content)
        VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.arg(encoded)::json, sqlc.arg(content));
