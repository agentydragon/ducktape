-- name: AdvanceThreadSeen :execrows
INSERT INTO operator_thread_state (operator_issuer, operator_subject, thread_id, seen_change)
VALUES ($1, $2, $3, $4)
ON CONFLICT (operator_issuer, operator_subject, thread_id) DO UPDATE
SET seen_change = EXCLUDED.seen_change
WHERE operator_thread_state.seen_change < EXCLUDED.seen_change;

-- name: OperatorThreadStates :many
SELECT thread_id, seen_change, title FROM operator_thread_state
WHERE operator_issuer = $1 AND operator_subject = $2;

-- name: SetThreadTitle :execrows
WITH renamed AS (
    INSERT INTO operator_thread_state AS p (operator_issuer, operator_subject, thread_id, title, title_revision)
    VALUES ($1, $2, $3, $4, 1)
    ON CONFLICT (operator_issuer, operator_subject, thread_id) DO UPDATE
    SET title = EXCLUDED.title, title_revision = p.title_revision + 1
    WHERE p.title <> EXCLUDED.title
    RETURNING operator_issuer, operator_subject, thread_id, title_revision, title
)
INSERT INTO authored_thread_title_revision (operator_issuer, operator_subject, thread_id, revision, title)
SELECT operator_issuer, operator_subject, thread_id, title_revision, title FROM renamed;
