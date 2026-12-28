-- name: ReadCheckpoint :one
SELECT projection_epoch, source_id, through_cursor FROM session_view_checkpoint WHERE session_id = $1;

-- name: EntityWindow :many
SELECT entity_index, entity_kind, entity_id, cursor, revision_cursor, pending, state
FROM session_view_entity WHERE session_id = $1 AND projection_epoch = $2 AND
((sqlc.arg(by_index)::boolean AND entity_index BETWEEN sqlc.arg(first_index)::bigint AND sqlc.arg(last_index)::bigint)
OR (entity_kind,entity_id) IN (SELECT unnest(sqlc.arg(kinds)::text[]),unnest(sqlc.arg(ids)::text[])))
ORDER BY entity_index;
