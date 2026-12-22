-- name: LoadProgress :one
SELECT through_sequence FROM action_provider_progress WHERE subscription_id=$1 AND request_id=$2;

-- name: SaveProgress :exec
INSERT INTO action_provider_progress AS p(subscription_id,request_id,through_sequence,expires_at)
 VALUES ($1,$2,$3,$4) ON CONFLICT(subscription_id) DO UPDATE
 SET through_sequence=greatest(p.through_sequence,excluded.through_sequence),expires_at=greatest(p.expires_at,excluded.expires_at);
