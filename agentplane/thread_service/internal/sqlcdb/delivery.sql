-- name: DeliveryWindow :one
SELECT t.last_change, COALESCE(c.after_change, sqlc.arg(start_change)::bigint)::bigint AS after_change
FROM thread t LEFT JOIN delivery_cursor c
  ON c.subscription_id = sqlc.arg(subscription_id) AND c.thread_id = t.thread_id
WHERE t.thread_id = sqlc.arg(thread_id) AND NOT t.revoked
  AND t.agent_uid = sqlc.arg(agent_uid)::text
  AND (sqlc.arg(agent_name)::text = '' OR t.agent_name = sqlc.arg(agent_name)::text);

-- name: DeliveryChange :one
SELECT r.thread_id, r.message_id, r.change_no, r.revision, r.by_agent
FROM revision r JOIN thread t USING (thread_id)
WHERE r.thread_id = sqlc.arg(thread_id) AND r.change_no = sqlc.arg(change_no)
  AND t.agent_uid = sqlc.arg(agent_uid)::text
  AND (sqlc.arg(agent_name)::text = '' OR t.agent_name = sqlc.arg(agent_name)::text) AND NOT t.revoked;

-- name: AdvanceDelivery :exec
INSERT INTO delivery_cursor (subscription_id, thread_id, after_change)
VALUES ($1, $2, $3)
ON CONFLICT (subscription_id) DO UPDATE SET after_change = EXCLUDED.after_change
WHERE delivery_cursor.after_change < EXCLUDED.after_change;
