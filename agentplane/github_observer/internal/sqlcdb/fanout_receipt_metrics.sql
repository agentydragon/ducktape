-- name: ReceiptMetrics :one
SELECT q.depth, greatest(0, extract(epoch FROM now() - d.received_at))::double precision AS oldest_seconds
FROM (SELECT count(*) AS depth, min(delivery_position) AS head FROM github_delivery_work) q
LEFT JOIN github_delivery d ON d.position = q.head;
