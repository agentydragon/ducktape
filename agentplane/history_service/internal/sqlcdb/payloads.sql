-- name: PayloadExtent :one
SELECT chunk_count, content_bytes FROM thread_payload_manifest WHERE thread_id = $1 AND projection_epoch = $2 AND owner_cursor = $3 AND owner_id = $4 AND field = $5
        AND generation = $6 AND revision_cursor = $7;

-- name: InsertManifest :exec
INSERT INTO thread_payload_manifest
        (thread_id, projection_epoch, owner_cursor, owner_id, field, generation, revision_cursor, chunk_count, content_bytes)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: InsertChunk :exec
INSERT INTO thread_payload_chunk
        (thread_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index, text)
        VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.arg(encoded)::json);
