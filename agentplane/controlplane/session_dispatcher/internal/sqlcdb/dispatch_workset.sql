-- ReadDispatchWorkset merges only the top rows of each recent state. The latest same-Session receipt
-- wins when old Dispatchers reused an ID; a newer live row can also supersede a tombstone. Literal state
-- sets let PostgreSQL use the matching partial indexes with generic plans: active is QUEUED_IN_DISPATCHER
-- (1) and DELIVERING_TO_RUNNER (2); bucket 1 (issues) is FAILED (6) and UNKNOWN (8); bucket 2 is
-- RUNNER_ADMITTED (3) and CANCELLED_IN_DISPATCHER (7). An absent reason reads as empty, as in DescribeDispatch.
-- name: DispatchWorkset :many
WITH visible AS (
    SELECT o.session_id, o.sandbox_name, o.sandbox_uid FROM session o
    WHERE o.session_id = sqlc.arg(session_id)
        AND (sqlc.arg(privileged)::bool OR (o.execution_identity_name, o.execution_identity_uid::text) IN
            (SELECT unnest(sqlc.arg(owner_names)::text[]), unnest(sqlc.arg(owner_uids)::text[])))
), active AS (
    SELECT d.command_id, d.operation_value, d.state_value, COALESCE(LEFT(d.reason, 256), '') AS reason,
        COALESCE(length(d.reason) > 256, false) AS reason_truncated, d.admission IS NOT NULL AS journal_admitted,
        d.created_at, d.updated_at, d.version AS receipt_version, d.position AS rank, false AS legacy_deletion_receipt, 0 AS bucket
    FROM dispatch d JOIN visible o ON o.session_id = d.session_id AND o.sandbox_name = d.sandbox_name AND o.sandbox_uid = d.sandbox_uid
    WHERE d.state_value IN (1, 2)
    ORDER BY d.position LIMIT sqlc.arg(active_limit)
), recent AS (
    SELECT candidate.command_id, candidate.operation_value, candidate.state_value, candidate.reason, candidate.reason_truncated,
        candidate.journal_admitted, candidate.created_at, candidate.updated_at, candidate.receipt_version, candidate.rank,
        candidate.legacy_deletion_receipt, states.bucket
    FROM visible o CROSS JOIN (SELECT unnest(ARRAY[6, 8, 3, 7]) AS state_value, unnest(ARRAY[1, 1, 2, 2]) AS bucket) AS states
    CROSS JOIN LATERAL (
        (SELECT d.command_id, d.operation_value, d.state_value, COALESCE(LEFT(d.reason, 256), '') AS reason,
            COALESCE(length(d.reason) > 256, false) AS reason_truncated, d.admission IS NOT NULL AS journal_admitted,
            d.created_at, d.updated_at, d.version AS receipt_version, d.version AS rank, false AS legacy_deletion_receipt
        FROM dispatch d
        WHERE d.session_id = o.session_id AND d.sandbox_name = o.sandbox_name AND d.sandbox_uid = o.sandbox_uid
            AND d.state_value IN (3, 6, 7, 8)
            AND d.state_value = states.state_value ORDER BY d.version DESC LIMIT sqlc.arg(recent_limit))
        UNION ALL
        (SELECT d.command_id, d.operation_value, d.state_value, COALESCE(LEFT(d.reason, 256), '') AS reason,
            COALESCE(length(d.reason) > 256, false) AS reason_truncated, d.admission IS NOT NULL AS journal_admitted,
            d.created_at, d.updated_at, d.version AS receipt_version, d.version AS rank, true AS legacy_deletion_receipt
        FROM dispatch_tombstone d
        WHERE d.session_id = o.session_id AND d.state_value = states.state_value
            AND NOT EXISTS (
                SELECT 1 FROM dispatch live
                WHERE live.command_id = d.command_id AND live.session_id = o.session_id
                    AND live.sandbox_name = o.sandbox_name AND live.sandbox_uid = o.sandbox_uid)
            AND NOT EXISTS (
                SELECT 1 FROM dispatch_tombstone newer
                WHERE newer.command_id = d.command_id AND newer.session_id = d.session_id AND newer.version > d.version)
        ORDER BY d.version DESC LIMIT sqlc.arg(recent_limit))
    ) candidate
)
SELECT workset.command_id::text AS command_id, COALESCE(workset.operation_value, 0)::integer AS operation_value,
    COALESCE(workset.state_value, 0)::integer AS state_value, workset.reason::text AS reason,
    workset.reason_truncated::bool AS reason_truncated, workset.journal_admitted::bool AS journal_admitted,
    workset.created_at::timestamptz AS created_at, workset.updated_at::timestamptz AS updated_at,
    workset.receipt_version::bigint AS receipt_version, workset.legacy_deletion_receipt::bool AS legacy_deletion_receipt,
    workset.bucket::integer AS bucket
FROM (SELECT * FROM active UNION ALL SELECT * FROM recent) workset
ORDER BY workset.bucket, CASE WHEN workset.bucket = 0 THEN workset.rank ELSE -workset.rank END;
