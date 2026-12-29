-- name: LockSessionPlacementGeneration :one
SELECT generation FROM session_placement WHERE session_id = $1 FOR SHARE;

-- name: SessionEnvironmentUID :one
SELECT environment_uid FROM session_record WHERE session_id = $1;

-- Lock after the lease, through settlement. A placement writer must use the same order.
-- name: LockPlacementMatches :one
SELECT (p.generation = sqlc.arg(generation) AND p.environment_uid IS NOT DISTINCT FROM s.environment_uid
    AND p.environment_name IS NOT DISTINCT FROM s.environment_name)::bool AS current
FROM session_placement p JOIN session_record s ON s.session_id = p.session_id WHERE p.session_id = sqlc.arg(session_id) FOR SHARE OF p;
