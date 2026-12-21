-- name: MailboxRetryCounts :many
SELECT error, count(*) FROM subscription WHERE expires_at > now() AND next_attempt IS NOT NULL
  AND error_kind = $1 AND error IN ($2, $3, $4)
GROUP BY error;
