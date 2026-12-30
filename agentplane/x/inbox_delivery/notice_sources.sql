BEGIN READ ONLY;
SET LOCAL statement_timeout = '20s';
SET LOCAL lock_timeout = '1s';

-- Dispatcher-authored SubmitInput commands. Extract only the two cursors
-- from the notice text embedded in the binary Command.
WITH commands AS MATERIALIZED (
    SELECT session_id, position, state_value,
           regexp_match(encode(command, 'escape'), '"acknowledged_at_preparation":([0-9]+),"through_at_preparation":([0-9]+)') AS bounds
    FROM public.dispatch_record
    WHERE service_spiffe_id = 'spiffe://agentplane/sessions' AND operation_value = 1
      AND created_at >= now() - interval '7 days'
      AND position('Agentplane inbox notice: '::bytea IN command) > 0
), notices AS (
    SELECT *, bounds[1]::bigint AS ack, bounds[2]::bigint AS hi,
           lag(bounds[2]::bigint) OVER (PARTITION BY session_id ORDER BY position) AS prev_hi
    FROM commands
), batches AS (
    SELECT n.session_id, n.position, n.state_value, n.prev_hi > n.ack AS behind, n.hi IS NULL AS missing,
           count(d.cursor) AS entries,
           count(*) FILTER (WHERE d.provider = 'github' AND d.source_event_key ~ '^(observation|webhook):[^:]+:[^:]+:(check_run|check_suite|status|workflow_run):') AS ci,
           count(*) FILTER (WHERE d.provider = 'github') AS github,
           count(*) FILTER (WHERE d.provider = 'threads') AS edits,
           count(*) FILTER (WHERE d.kind = 2) AS direct
    FROM notices n LEFT JOIN public.mailbox_delivery d
      ON d.session_id = n.session_id AND d.cursor > greatest(n.ack, n.prev_hi) AND d.cursor <= n.hi
    GROUP BY n.session_id, n.position, n.state_value, n.prev_hi, n.ack, n.hi
), totals AS (
    SELECT session_id, count(*) AS prompts, count(*) FILTER (WHERE state_value = 3) AS admitted,
           count(*) FILTER (WHERE behind) AS behind, count(*) FILTER (WHERE missing OR entries = 0) AS unmatched,
           count(*) FILTER (WHERE ci = entries AND entries > 0) AS ci_only,
           count(*) FILTER (WHERE github = entries AND entries > 0) AS github_only,
           count(*) FILTER (WHERE edits > 0) AS with_threads,
           count(*) FILTER (WHERE edits > 0 AND ci > 0) AS threads_and_ci,
           count(*) FILTER (WHERE direct > 0) AS with_messages,
           sum(entries) AS entries, sum(ci) AS ci
    FROM batches GROUP BY session_id
), numbered AS (
    SELECT *, row_number() OVER (ORDER BY prompts DESC, ci_only DESC) AS rank FROM totals
)
SELECT least(rank, 11) AS bucket, count(*) AS sessions, sum(prompts), sum(admitted), sum(behind), sum(unmatched),
       sum(ci_only), sum(github_only), sum(with_threads), sum(threads_and_ci), sum(with_messages), sum(entries), sum(ci)
FROM numbered GROUP BY 1 ORDER BY 1;
COMMIT;
