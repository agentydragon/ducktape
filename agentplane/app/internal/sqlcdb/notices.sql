-- name: AckFailure :exec
INSERT INTO session_execution_failure_acknowledgement
(session_id,operator_issuer,operator_subject,command_id,outcome_cursor) VALUES ($1,$2,$3,$4,$5)
ON CONFLICT DO NOTHING;

-- name: AckReceipt :exec
INSERT INTO session_command_notice_acknowledgement
(session_id,operator_issuer,operator_subject,command_id,receipt_version) VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (session_id,operator_issuer,operator_subject,command_id,receipt_version) DO NOTHING;

-- name: FindNotices :many
SELECT acknowledgement_id, command_id, receipt_version, 0::bigint AS outcome_cursor, acknowledged_at
    FROM session_command_notice_acknowledgement WHERE session_command_notice_acknowledgement.session_id=sqlc.arg(session_id)
    AND session_command_notice_acknowledgement.operator_issuer=sqlc.arg(operator_issuer)
    AND session_command_notice_acknowledgement.operator_subject=sqlc.arg(operator_subject) AND (command_id,
    receipt_version) IN (SELECT unnest(sqlc.arg(commands)::text[]), unnest(sqlc.arg(versions)::bigint[]))
UNION ALL
SELECT acknowledgement_id, command_id, 0::bigint AS receipt_version, outcome_cursor, acknowledged_at
    FROM session_execution_failure_acknowledgement WHERE session_execution_failure_acknowledgement.session_id=sqlc.arg(session_id)
    AND session_execution_failure_acknowledgement.operator_issuer=sqlc.arg(operator_issuer)
    AND session_execution_failure_acknowledgement.operator_subject=sqlc.arg(operator_subject) AND (command_id,
    outcome_cursor) IN (SELECT unnest(sqlc.arg(commands)::text[]), unnest(sqlc.arg(outcomes)::bigint[]));

-- name: ListNotices :many
SELECT * FROM (
SELECT acknowledgement_id, command_id, receipt_version, 0::bigint AS outcome_cursor, acknowledged_at
    FROM session_command_notice_acknowledgement WHERE session_command_notice_acknowledgement.session_id=sqlc.arg(session_id)
    AND session_command_notice_acknowledgement.operator_issuer=sqlc.arg(operator_issuer)
    AND session_command_notice_acknowledgement.operator_subject=sqlc.arg(operator_subject) AND NOT sqlc.arg(execution)::boolean
UNION ALL
SELECT acknowledgement_id, command_id, 0::bigint AS receipt_version, outcome_cursor, acknowledged_at
    FROM session_execution_failure_acknowledgement WHERE session_execution_failure_acknowledgement.session_id=sqlc.arg(session_id)
    AND session_execution_failure_acknowledgement.operator_issuer=sqlc.arg(operator_issuer)
    AND session_execution_failure_acknowledgement.operator_subject=sqlc.arg(operator_subject) AND sqlc.arg(execution)::boolean
) AS notices WHERE (NOT sqlc.arg(has_before)::boolean OR acknowledgement_id <= sqlc.arg(before_id)::bigint)
    ORDER BY acknowledgement_id DESC LIMIT sqlc.arg(page_size);
