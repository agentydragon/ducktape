-- name: LockCheckpoint :one
SELECT source_id, projection_epoch, through_cursor FROM session_view_checkpoint WHERE session_id = $1 FOR UPDATE;

-- name: InsertEntity :one
INSERT INTO session_view_entity (session_id, projection_epoch, entity_kind, entity_id,
            cursor, revision_cursor, pending, state, entity_index)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
        ON CONFLICT (session_id, projection_epoch, entity_kind, entity_id) DO UPDATE SET
            cursor = EXCLUDED.cursor, revision_cursor = EXCLUDED.revision_cursor, pending = EXCLUDED.pending, state = EXCLUDED.state
        RETURNING entity_index;

-- name: HasCheckpoint :one
SELECT EXISTS (SELECT 1 FROM session_view_checkpoint WHERE session_id = $1);

-- name: InsertCheckpoint :exec
INSERT INTO session_view_checkpoint (session_id, source_id, projection_epoch, through_cursor)
        VALUES ($1, NULL, $2, 0);

-- name: InsertEvidence :exec
INSERT INTO session_view_evidence (session_id, projection_epoch, entity_cursor, observation_cursor)
            VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: InsertNativeLink :exec
INSERT INTO session_view_native_link
                (session_id, projection_epoch, entity_cursor, observation_cursor, source_sequence)
                VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING;

-- name: UpsertCheckpoint :exec
INSERT INTO session_view_checkpoint (session_id, source_id, projection_epoch, through_cursor)
        VALUES ($1, $2, $3, $4)
        ON CONFLICT (session_id) DO UPDATE SET source_id = EXCLUDED.source_id,
            projection_epoch = EXCLUDED.projection_epoch, through_cursor = EXCLUDED.through_cursor;

-- name: SkipRemovedSuffix :exec
UPDATE session_view_checkpoint SET through_cursor = $2 WHERE session_id = $1;

-- name: MoveEntityCursor :exec
UPDATE session_view_entity SET cursor = $3, revision_cursor = $3
        WHERE session_id = $1 AND projection_epoch = $2 AND entity_kind = $4 AND entity_id = 'current';

-- name: ViewState :one
SELECT state FROM session_view_entity WHERE session_id = $1 AND projection_epoch = $2 AND entity_kind = $3 AND entity_id = 'current';

-- name: ReadOperationalCheckpoint :one
SELECT projection_epoch, through_cursor FROM session_view_checkpoint WHERE session_id = $1;

-- name: SetOperational :execrows
UPDATE session_view_entity SET state = $4
        WHERE session_id = $1 AND projection_epoch = $2 AND entity_kind = $3 AND entity_id = 'current';

-- name: PriorEntities :many
SELECT entity_kind, entity_id, cursor, revision_cursor, pending, state
        FROM session_view_entity WHERE session_id = $1 AND projection_epoch = $2
            AND ((entity_kind = sqlc.arg(item_kind) AND entity_id = ANY(sqlc.arg(item_ids)::text[])) OR (entity_kind = sqlc.arg(command_kind) AND entity_id = ANY(sqlc.arg(command_ids)::text[])));

-- name: PayloadBodies :many
SELECT content, text FROM session_view_payload_chunk WHERE session_id = $1 AND projection_epoch = $2 AND owner_cursor = $3 AND owner_id = $4 AND field = $5
                AND generation = $6 AND chunk_index < $7 ORDER BY chunk_index;

-- name: PayloadExtents :many
SELECT manifest.projection_epoch, manifest.owner_cursor, manifest.owner_id, manifest.field,
            manifest.revision_cursor, manifest.generation, manifest.chunk_count
        FROM session_view_payload_manifest manifest
        JOIN (SELECT unnest(sqlc.arg(epochs)::text[]) AS projection_epoch, unnest(sqlc.arg(owner_cursors)::bigint[]) AS owner_cursor, unnest(sqlc.arg(owners)::text[]) AS owner_id, unnest(sqlc.arg(fields)::text[]) AS field, unnest(sqlc.arg(revision_cursors)::bigint[]) AS revision_cursor, unnest(sqlc.arg(generations)::bigint[]) AS generation) AS wanted
            ON (manifest.projection_epoch, manifest.owner_cursor, manifest.owner_id, manifest.field,
                manifest.revision_cursor, manifest.generation)
            = (wanted.projection_epoch, wanted.owner_cursor, wanted.owner_id, wanted.field, wanted.revision_cursor, wanted.generation)
        WHERE manifest.session_id = $1;

-- name: LastEntityIndex :one
SELECT coalesce(max(entity_index),-1)::bigint FROM session_view_entity WHERE session_id = $1 AND projection_epoch = $2;

-- name: DeleteSettledLinks :exec
DELETE FROM session_view_native_link WHERE session_id = $1 AND projection_epoch = $2
AND entity_cursor = $3 AND EXISTS (SELECT 1 FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo, unnest(sqlc.arg(lasts)::bigint[]) AS hi) settled
WHERE observation_cursor BETWEEN settled.lo AND settled.hi);

-- name: DeleteSettledEvidence :exec
DELETE FROM session_view_evidence WHERE session_id = $1 AND projection_epoch = $2
AND entity_cursor = $3 AND EXISTS (SELECT 1 FROM (SELECT unnest(sqlc.arg(firsts)::bigint[]) AS lo, unnest(sqlc.arg(lasts)::bigint[]) AS hi) settled
WHERE observation_cursor BETWEEN settled.lo AND settled.hi);
