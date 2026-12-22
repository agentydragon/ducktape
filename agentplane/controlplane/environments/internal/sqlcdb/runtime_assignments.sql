-- name: InsertAssignment :exec
INSERT INTO runtime_assignment
(environment_uid, generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id)
VALUES (sqlc.arg(environment_uid), sqlc.arg(generation), NULLIF(sqlc.arg(incarnation_uid)::text, ''),
    NULLIF(sqlc.arg(host)::text, ''), NULLIF(sqlc.arg(port)::integer, 0), NULLIF(sqlc.arg(expected_peer_uri)::text, ''),
    sqlc.arg(admission), NULLIF(sqlc.arg(accepted_boot_id)::text, ''));

-- name: UpdateAssignment :exec
UPDATE runtime_assignment SET generation = sqlc.arg(generation), incarnation_uid = NULLIF(sqlc.arg(incarnation_uid)::text,
    ''),
host = NULLIF(sqlc.arg(host)::text, ''), port = NULLIF(sqlc.arg(port)::integer, 0),
    expected_peer_uri = NULLIF(sqlc.arg(expected_peer_uri)::text, ''), admission = sqlc.arg(admission),
accepted_boot_id = NULLIF(sqlc.arg(accepted_boot_id)::text, '') WHERE environment_uid = sqlc.arg(environment_uid);

-- name: LockAssignment :one
SELECT generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id
FROM runtime_assignment WHERE environment_uid = $1 FOR UPDATE;
