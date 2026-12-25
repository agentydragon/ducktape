-- name: LockHistory :one
SELECT exporter_generation, source_id, last_cursor, protected_through, feed_state, writer_namespace, writer_name, writer_uid, writer_service_uri, environment_uid,
        writer_identity_name, writer_identity_uid, execution_identity_name, execution_identity_uid
        FROM session_history WHERE id = $1 FOR UPDATE;

-- name: HistoryExists :one
SELECT EXISTS (SELECT 1 FROM session_history WHERE id = $1);

-- name: LockWriter :exec
SELECT pg_advisory_xact_lock($1);

-- name: InsertHistory :execrows
INSERT INTO session_history
                (id, writer_namespace, writer_name, writer_uid, environment_name, environment_uid,
                writer_identity_name, writer_identity_uid, writer_service_uri, execution_identity_name, execution_identity_uid, source_id, last_cursor)
                VALUES ($1, $2, $3, $4, $6, $5, $7, $8, $9, $10, $11, NULL, 0) ON CONFLICT DO NOTHING;

-- name: BindWriter :exec
UPDATE session_history SET writer_namespace = $2, writer_name = $3, writer_uid = $4,
                environment_name = COALESCE(environment_name, $6), environment_uid = $5,
                writer_identity_name = $7, writer_identity_uid = $8, writer_service_uri = $9
                WHERE id = $1;

-- name: AdvanceExporter :exec
UPDATE session_history SET exporter_generation=$2, environment_name=$3, environment_uid=$4 WHERE id=$1;

-- name: BindEnvironment :exec
UPDATE session_history SET environment_uid = $2 WHERE id = $1;

-- name: AppendCursor :exec
UPDATE session_history SET source_id = $2, last_cursor = $3 WHERE id = $1;

-- name: MissingCursors :many
SELECT missing.cursor::bigint FROM unnest($2::bigint[]) AS missing(cursor)
        WHERE EXISTS (
            SELECT 1 FROM session_event_settled_range WHERE session_event_settled_range.session_id = $1 AND session_event_settled_range.first_cursor <= missing.cursor AND session_event_settled_range.last_cursor >= missing.cursor
        ) OR EXISTS (
            SELECT 1 FROM session_event_removed_range WHERE session_event_removed_range.session_id = $1 AND session_event_removed_range.first_cursor <= missing.cursor AND session_event_removed_range.last_cursor >= missing.cursor
        );

-- name: TransferNative :exec
UPDATE session_history SET environment_name=$2,
            environment_uid=$3, feed_state=$4 WHERE id=$1;

-- name: RecordFeedState :exec
UPDATE session_history SET feed_state = $2 WHERE id = $1;

-- name: SequenceChunk :many
SELECT requested.sequence::bigint AS sequence, coalesce(candidate.cursor,0)::bigint AS cursor, coalesce(candidate.kind,0)::integer AS kind, coalesce(candidate.size,0)::integer AS size,
            EXISTS (SELECT FROM session_event_settled_range r
                WHERE r.session_id=$1 AND r.first_cursor<=requested.sequence AND r.last_cursor>=requested.sequence)
            OR EXISTS (SELECT FROM session_event_removed_range r
                WHERE r.session_id=$1 AND r.first_cursor<=requested.sequence AND r.last_cursor>=requested.sequence) AS unstored
        FROM unnest(sqlc.arg(sequences)::bigint[]) WITH ORDINALITY AS requested(sequence,position)
        LEFT JOIN LATERAL (
            SELECT cursor,kind,octet_length(payload) AS size FROM session_event WHERE session_event.session_id=$1 AND session_event.cursor>=requested.sequence AND session_event.cursor<=sqlc.arg(last_cursor) ORDER BY cursor LIMIT 1
        ) candidate ON true ORDER BY requested.position;

-- name: SequenceBlocks :many
SELECT DISTINCT b.first_cursor,b.kind,b.cursors,b.sizes,b.stored_bytes
        FROM unnest(sqlc.arg(sequences)::bigint[]) requested(sequence) CROSS JOIN unnest(sqlc.arg(kinds)::integer[]) requested_kind(kind)
        CROSS JOIN LATERAL (
            (SELECT first_cursor,kind,cursors,sizes,octet_length(payload) AS stored_bytes FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=requested_kind.kind AND session_event_block.first_cursor<=requested.sequence
                ORDER BY first_cursor DESC LIMIT 1)
            UNION ALL
            (SELECT first_cursor,kind,cursors,sizes,octet_length(payload) AS stored_bytes FROM session_event_block WHERE session_event_block.session_id=$1 AND session_event_block.kind=requested_kind.kind AND session_event_block.first_cursor>requested.sequence AND session_event_block.first_cursor<=sqlc.arg(last_cursor)
                ORDER BY first_cursor LIMIT 1)
        ) b;

-- name: Settlements :many
SELECT payload FROM session_event_settlement WHERE session_event_settlement.session_id = $1 AND completion_cursor IN (
            SELECT completion_cursor FROM session_event_settled_range WHERE session_event_settled_range.session_id = $1 AND session_event_settled_range.first_cursor <= $3 AND session_event_settled_range.last_cursor > $2
            UNION
            SELECT completion_cursor FROM session_event_settlement WHERE session_event_settlement.session_id = $1 AND session_event_settlement.completion_cursor > $2 AND session_event_settlement.completion_cursor <= $3)
        ORDER BY completion_cursor;

-- name: InsertSettlement :exec
INSERT INTO session_event_settlement (session_id, completion_cursor, payload) VALUES ($1, $2, $3);

-- name: SettleRange :exec
INSERT INTO session_event_settled_range (session_id, first_cursor, last_cursor, completion_cursor)
            VALUES ($1, $2, $3, $4);

-- name: RecordedSessions :many
SELECT id, recorded_position FROM session_history WHERE recorded_position > $1 ORDER BY recorded_position LIMIT $2;

-- name: OwnedSessions :many
WITH owned AS (
    SELECT h.id, row_number() OVER (ORDER BY h.recorded_position)::bigint AS recorded_position
    FROM session_history h WHERE
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[]))
)
SELECT owned.id, owned.recorded_position FROM owned WHERE owned.recorded_position > sqlc.arg(after_position)::bigint
ORDER BY owned.recorded_position LIMIT sqlc.arg(page_size)::int;

-- name: VisibleFeed :one
SELECT h.last_cursor,h.feed_state,h.writer_service_uri FROM session_history h WHERE h.id = sqlc.arg(id) AND (sqlc.arg(unrestricted)::boolean OR
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[])));

-- Include parked fold work, which may not be reflected in the runner's most recent cycle result.
-- Every replica observes the same database; dashboards deduplicate the resulting gauge with max().
-- name: SamplerFoldBacklog :one
SELECT COALESCE(SUM(GREATEST(h.last_cursor - COALESCE(t.through_cursor, 0), 0)), 0)::bigint AS pending_entries
FROM session_fold_pending p
JOIN session_history h ON h.id = p.session_id
LEFT JOIN thread_checkpoint t ON t.thread_id = p.session_id
WHERE h.writer_service_uri = sqlc.arg(sampler_actor)::text;

-- name: VisibleCursor :one
SELECT h.last_cursor FROM session_history h WHERE h.id = sqlc.arg(id) AND (sqlc.arg(unrestricted)::boolean OR
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[])));

-- name: RemovedRanges :many
SELECT first_cursor, last_cursor FROM session_event_removed_range WHERE session_event_removed_range.session_id = sqlc.arg(id) AND session_event_removed_range.first_cursor <= sqlc.arg(through_cursor) AND session_event_removed_range.last_cursor > sqlc.arg(after_cursor) ORDER BY first_cursor;

-- name: SettledRanges :many
SELECT first_cursor, last_cursor FROM (
                SELECT first_cursor, last_cursor FROM session_event_settled_range WHERE session_event_settled_range.session_id = sqlc.arg(id) AND session_event_settled_range.first_cursor <= sqlc.arg(through_cursor) AND session_event_settled_range.last_cursor > sqlc.arg(after_cursor)
                UNION ALL
                SELECT first_cursor, last_cursor FROM session_event_removed_range WHERE session_event_removed_range.session_id = sqlc.arg(id) AND session_event_removed_range.first_cursor <= sqlc.arg(through_cursor) AND session_event_removed_range.last_cursor > sqlc.arg(after_cursor)) ranges
            ORDER BY first_cursor, last_cursor;

-- name: FindSessions :many
SELECT h.id, h.environment_name, h.environment_uid FROM session_history h
WHERE (h.environment_name = sqlc.narg(exact_name)::text
    OR h.environment_name ILIKE '%' || sqlc.narg(partial_name)::text || '%'
    OR h.environment_uid = sqlc.narg(exact_uid)::text)
AND (sqlc.narg(after_id)::uuid IS NULL OR h.id > sqlc.narg(after_id)::uuid)
AND (sqlc.arg(unrestricted)::boolean OR
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[]))) ORDER BY h.id LIMIT sqlc.arg(page_size)::int;

-- name: SessionSummaries :many
SELECT h.id, h.last_cursor, h.environment_name, h.environment_uid,
            c.projection_epoch, c.through_cursor, s.first_event_at, s.last_event_at, s.last_model_activity_at,
            s.idle_since, s.last_turn_status, s.attached, s."end"
        FROM session_history h
        LEFT JOIN thread_history_summary s ON s.thread_id = h.id
        LEFT JOIN thread_checkpoint c ON c.thread_id = h.id
        WHERE h.id = ANY(sqlc.arg(session_ids)::uuid[]) AND (sqlc.arg(unrestricted)::boolean OR
    (h.execution_identity_name, h.execution_identity_uid) IN
    (SELECT unnest(sqlc.arg(names)::text[]), unnest(sqlc.arg(uids)::text[]))) ORDER BY h.id;
