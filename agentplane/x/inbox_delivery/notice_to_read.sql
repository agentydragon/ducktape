-- Run with psql connected to actions. Keep the intermediate join keys in
-- this client. The two databases must describe the same deployment.
BEGIN READ ONLY;
SET LOCAL statement_timeout = '25s';
SET LOCAL lock_timeout = '1s';
SELECT now() AS cutoff \gset
WITH pages AS MATERIALIZED (
    SELECT r.provenance_session_id AS sid, r.created_at AS requested, e.completed_at AS done,
           e.result -> 'entries' AS items,
           coalesce((e.result -> 'mailbox' ->> 'acknowledged')::bigint, 0) AS acknowledged
    FROM public.action_request r JOIN public.action_execution e ON e.request_id = r.id
    WHERE r.action_group = 'sessions' AND r.action_name = 'ReadMailbox'
      AND r.created_at >= :'cutoff'::timestamptz - interval '7 days'
      AND r.arguments ->> 'session_id' = r.provenance_session_id::text
      AND e.state = 'succeeded'
), first_reads AS (
    SELECT DISTINCT ON (sid, item ->> 'cursor')
           sid, (item ->> 'cursor')::bigint AS endpoint, requested, done
    FROM pages CROSS JOIN LATERAL json_array_elements(items) AS item
    WHERE item -> 'event' ->> 'provider' = 'threads'
      AND item -> 'event' ->> 'source_event_key' ~ '^thread:[^:]+:[0-9]+$'
      AND (item ->> 'created_at')::timestamptz >= :'cutoff'::timestamptz - interval '7 days'
      AND (item ->> 'cursor')::bigint > acknowledged
    ORDER BY sid, item ->> 'cursor', done, requested
)
SELECT coalesce(json_agg(first_reads), '[]'::json) AS observations FROM first_reads \gset
COMMIT;

\connect session_dispatcher
BEGIN READ ONLY;
SET LOCAL statement_timeout = '25s';
SET LOCAL lock_timeout = '1s';
WITH reads AS (
    SELECT * FROM json_to_recordset(:'observations'::json)
        AS r(sid text, endpoint bigint, requested timestamptz, done timestamptz)
), commands AS MATERIALIZED (
    SELECT session_id, command_id, position, created_at,
           regexp_match(encode(command, 'escape'), '"acknowledged_at_preparation":([0-9]+),"through_at_preparation":([0-9]+)') AS bounds
    FROM public.dispatch_record
    WHERE service_spiffe_id = 'spiffe://agentplane/sessions' AND operation_value = 1
      AND created_at >= :'cutoff'::timestamptz - interval '7 days' AND created_at < :'cutoff'::timestamptz
      AND position('Agentplane inbox notice: '::bytea IN command) > 0
), notices AS (
    SELECT *, bounds[1]::bigint AS ack, bounds[2]::bigint AS hi,
           lag(bounds[2]::bigint) OVER (PARTITION BY session_id ORDER BY position) AS prev_hi
    FROM commands
), paired AS (
    SELECT d.session_id, n.command_id, d.created_at AS arrived, n.created_at AS prepared, r.requested, r.done
    FROM public.mailbox_delivery d
    LEFT JOIN notices n ON d.session_id = n.session_id
      AND d.cursor > greatest(n.ack, n.prev_hi) AND d.cursor <= n.hi
    LEFT JOIN reads r ON d.session_id = r.sid AND d.cursor = r.endpoint
    WHERE d.created_at >= :'cutoff'::timestamptz - interval '7 days' AND d.created_at < :'cutoff'::timestamptz
      AND d.provider = 'threads' AND d.source_event_key ~ '^thread:[^:]+:[0-9]+$'
)
SELECT coalesce(json_agg(paired), '[]'::json) AS matches FROM paired \gset
\unset observations
COMMIT;

-- Set -v sampler=1 to include central sampler command journal times.
\if :{?sampler}
\connect central_sampler
\endif
BEGIN READ ONLY;
SET LOCAL statement_timeout = '15s';
SET LOCAL lock_timeout = '1s';
WITH matched AS (
    SELECT * FROM json_to_recordset(:'matches'::json) AS m(
        session_id text, command_id text, arrived timestamptz, prepared timestamptz,
        requested timestamptz, done timestamptz)
), paired AS (
\if :{?sampler}
    SELECT m.*, to_timestamp(c.admission_event_at_seconds + c.admission_event_at_nanos / 1e9) AS admitted
    FROM matched m LEFT JOIN public.sampler_command c
      ON c.session_id = m.session_id AND c.id = m.command_id
\else
    SELECT *, NULL::timestamptz AS admitted FROM matched
\endif
)
SELECT count(*) AS deliveries, count(prepared) AS announced, count(done) AS observed,
       count(DISTINCT session_id) FILTER (WHERE done IS NOT NULL) AS reading_mailboxes,
       count(done - prepared) AS matched, count(*) FILTER (WHERE requested < prepared) AS already_requested,
       count(*) FILTER (WHERE done < prepared) AS already_read,
       count(*) FILTER (WHERE done - prepared > interval '10 seconds') AS over_10s,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY prepared - arrived) AS preparation,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY requested - prepared) AS until_request,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY done - requested) AS action_duration,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY done - prepared) AS until_read,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY done - arrived) AS end_to_end,
       count(admitted) AS journaled, count(requested - admitted) AS journaled_with_read,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY admitted - prepared) AS to_admission,
       percentile_disc(ARRAY[0.5,0.95,1]) WITHIN GROUP (ORDER BY requested - admitted) AS admission_to_request
FROM paired;
\unset matches
COMMIT;
