-- name: LockCodeModeRetentionSession :one
-- Begin a wait and commit its reply under this same conversation lock.
SELECT (c.pending_intent_kind IS DISTINCT FROM 'cell')::bool AS can_expire
FROM sampler_conversation c
JOIN sampler_session s ON s.conversation_id = c.id
WHERE s.id = $1
FOR UPDATE OF c;

-- name: ExpireCodeModeResults :many
WITH retained AS (
    SELECT c.cell_id, c.finished_at,
        EXISTS (
            SELECT 1 FROM code_mode_cell_event e
            WHERE (e.session_id, e.cell_id) = (c.session_id, c.cell_id) AND e.kind = 'call'
                AND NOT EXISTS (SELECT 1 FROM code_mode_call_result r
                    WHERE (r.session_id, r.cell_id, r.seq) = (e.session_id, e.cell_id, e.seq))
        ) AS unsettled,
        sum(octet_length(c.start_proto)::bigint
            + (SELECT COALESCE(sum(octet_length(e.event_proto)), 0)
                FROM code_mode_cell_event e WHERE (e.session_id, e.cell_id) = (c.session_id, c.cell_id))
            + (SELECT COALESCE(sum(octet_length(r.result_proto)), 0)
                FROM code_mode_call_result r WHERE (r.session_id, r.cell_id) = (c.session_id, c.cell_id)))
        OVER (ORDER BY c.finished_at DESC, c.cell_id DESC ROWS UNBOUNDED PRECEDING) AS bytes_from_newest
    FROM code_mode_cell c
    WHERE c.session_id = sqlc.arg(session_id) AND c.finished_at IS NOT NULL
        AND c.result_collected_at IS NULL AND c.result_expired_at IS NULL
), victims AS (
    SELECT c.cell_id FROM retained c
    WHERE NOT c.unsettled AND (
        c.finished_at <= statement_timestamp() - make_interval(secs => sqlc.arg(retention_seconds)::double precision)
        OR (
            c.bytes_from_newest > sqlc.arg(session_bytes)::bigint
            AND NOT EXISTS (SELECT 1 FROM retained older WHERE older.unsettled
                AND (older.finished_at, older.cell_id) < (c.finished_at, c.cell_id))
        )
    )
    ORDER BY c.finished_at, c.cell_id
    LIMIT sqlc.arg(batch_cells)::integer
)
UPDATE code_mode_cell AS c
SET result_expired_at = statement_timestamp(), start_proto = NULL, catalog_digest = NULL, unread_output_bytes = 0
FROM victims
WHERE c.session_id = sqlc.arg(session_id) AND c.cell_id = victims.cell_id
    AND c.result_collected_at IS NULL AND c.result_expired_at IS NULL
RETURNING c.cell_id;

-- name: DeleteRetiredCodeModeEvents :exec
DELETE FROM code_mode_cell_event AS e
USING code_mode_cell AS c
WHERE c.session_id = sqlc.arg(session_id) AND c.cell_id = ANY(sqlc.arg(cell_ids)::text[])
    AND (c.result_expired_at IS NOT NULL OR c.result_collected_at IS NOT NULL)
    AND (e.session_id, e.cell_id) = (c.session_id, c.cell_id);

-- name: MarkCodeModeResultCollected :execrows
UPDATE code_mode_cell c
SET result_collected_at = statement_timestamp(), start_proto = NULL, catalog_digest = NULL
WHERE c.session_id = $1 AND c.cell_id = $2 AND c.finished_at IS NOT NULL
    AND c.read_event_seq = c.last_event_seq AND c.unread_output_bytes = 0
    AND c.result_expired_at IS NULL AND c.result_collected_at IS NULL
    AND NOT EXISTS (
        SELECT 1 FROM code_mode_cell_event e
        WHERE (e.session_id, e.cell_id) = (c.session_id, c.cell_id) AND e.kind = 'call'
            AND NOT EXISTS (SELECT 1 FROM code_mode_call_result r
                WHERE (r.session_id, r.cell_id, r.seq) = (e.session_id, e.cell_id, e.seq))
    );

-- name: LockUnreferencedCodeModeCatalogs :many
SELECT cat.digest FROM code_mode_catalog cat
WHERE NOT EXISTS (SELECT 1 FROM code_mode_cell c WHERE c.catalog_digest = cat.digest)
ORDER BY cat.digest
LIMIT $1
FOR UPDATE SKIP LOCKED;

-- name: DeleteUnreferencedCodeModeCatalogs :execrows
DELETE FROM code_mode_catalog cat WHERE cat.digest = ANY(sqlc.arg(digests)::text[])
    AND NOT EXISTS (SELECT 1 FROM code_mode_cell c WHERE c.catalog_digest = cat.digest);
