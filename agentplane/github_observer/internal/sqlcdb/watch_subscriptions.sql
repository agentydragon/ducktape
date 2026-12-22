-- name: HasWatch :one
SELECT EXISTS(SELECT FROM subscription WHERE id=$1);

-- name: WatchExpired :one
SELECT expires_at<=now() FROM subscription WHERE id=$1 AND owner_identity_name=$2 AND owner_identity_uid=$3 FOR UPDATE;

-- name: ExtendWatch :exec
UPDATE subscription SET expires_at=$2, next_attempt=now(), due_reason=$3, due_reason_at=now() WHERE id=$1;

-- name: RefreshWatch :exec
UPDATE subscription SET expires_at=$2 WHERE id=$1;
