BEGIN READ ONLY;
SET LOCAL statement_timeout = '12s';
SET LOCAL lock_timeout = '1s';
WITH gaps AS (
  SELECT session_id, cursor, created_at - lag(created_at) OVER (PARTITION BY session_id ORDER BY cursor) AS gap
  FROM public.mailbox_delivery
  WHERE created_at >= now() - interval '7 days'
), traces AS (
  SELECT array_agg(least(60000, greatest(0, round(extract(epoch FROM gap) * 1000)))::int ORDER BY cursor) AS ms
  FROM gaps GROUP BY session_id
)
SELECT count(*), sum(cardinality(ms)), json_agg(ms) FROM traces;
COMMIT;
