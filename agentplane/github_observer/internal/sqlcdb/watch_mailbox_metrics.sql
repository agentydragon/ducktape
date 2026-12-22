-- name: MailboxRetryCounts :many
SELECT error, count(*) FROM subscription WHERE expires_at > now() AND next_attempt IS NOT NULL
  AND error_kind = $1 AND error IN (sqlc.arg(closed), sqlc.arg(missing), sqlc.arg(failed))
GROUP BY error;
