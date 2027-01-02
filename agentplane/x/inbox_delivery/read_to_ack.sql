BEGIN READ ONLY;
SET LOCAL statement_timeout = '25s';
SET LOCAL lock_timeout = '1s';

-- Only successful Actions targeting the calling Session's own mailbox.
WITH calls AS MATERIALIZED (
    SELECT r.provenance_session_id AS sid, e.completed_at AS at_time, r.action_name AS op,
           CASE WHEN r.action_name = 'ReadMailbox'
                THEN (e.result -> 'entries' -> -1 ->> 'cursor')::bigint
                ELSE (r.arguments ->> 'through_cursor')::bigint END AS endpoint,
           coalesce((e.result -> 'mailbox' ->> 'acknowledged')::bigint, 0) AS acknowledged
    FROM public.action_request r JOIN public.action_execution e ON e.request_id = r.id
    WHERE r.action_group = 'sessions'
      AND r.action_name IN ('ReadMailbox', 'AcknowledgeMailbox')
      AND r.created_at >= now() - interval '7 days'
      AND r.arguments ->> 'session_id' = r.provenance_session_id::text
      AND e.state = 'succeeded'
), reads AS (
    SELECT sid, endpoint, min(at_time) AS read_at
    FROM calls
    WHERE op = 'ReadMailbox' AND endpoint > acknowledged
    GROUP BY sid, endpoint
), acks AS (
    SELECT sid, endpoint, at_time FROM calls WHERE op = 'AcknowledgeMailbox'
), paired AS (
    SELECT r.sid, r.endpoint,
           extract(epoch FROM min(a.at_time) - r.read_at) AS seconds
    FROM reads r LEFT JOIN acks a
      ON a.sid = r.sid AND a.endpoint >= r.endpoint AND a.at_time >= r.read_at
    GROUP BY r.sid, r.endpoint, r.read_at
)
SELECT (SELECT count(*) FROM calls WHERE op = 'ReadMailbox') AS total_reads,
       (SELECT count(*) FROM calls WHERE op = 'ReadMailbox' AND endpoint IS NULL) AS empty_reads,
       (SELECT count(*) FROM acks) AS total_acks,
       count(DISTINCT sid) AS mailboxes, count(*) AS endpoints,
       count(seconds) AS matched, count(DISTINCT sid) FILTER (WHERE seconds IS NOT NULL) AS matched_mailboxes,
       percentile_disc(ARRAY[0.25, 0.5, 0.75, 0.95]) WITHIN GROUP (ORDER BY seconds) AS seconds,
       count(*) FILTER (WHERE seconds <= 3) AS within_3s,
       count(*) FILTER (WHERE seconds > 10) AS over_10s
FROM paired;
COMMIT;
