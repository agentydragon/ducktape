-- A statement has one set of counters, even when several CTEs write. Match the
-- first write at a statement or CTE boundary, including the main DML after WITH.
-- Materialize once so each CASE arm doesn't re-run the regex at scrape time.
WITH targets AS MATERIALIZED (
    SELECT d.datname, s.wal_bytes, s.wal_fpi, s.calls, s.rows,
           -- With track=top, the intent, step, attempt and recipe writes
           -- inside this function appear only under the calling SELECT.
           left(s.query, 128) ~* '^\s*select\s+(?:public\.)?sampler_begin_provider_attempt\s*\(' AS begins_attempt,
           regexp_match(lower(left(s.query, 4096)), '(?x)
               (?:^|[()]) \s*
               ((?:insert|merge)\s+into | update | delete\s+from) \s+
               (?:only\s+)? (?:"?public"?\.)? "?([a-z_][a-z0-9_$]*)"? (?=\s|[()]|$)
           ') AS target
    FROM pg_stat_statements AS s
    JOIN pg_catalog.pg_database AS d ON d.oid = s.dbid
    WHERE s.toplevel AND d.datname IN ('central_sampler', 'sandbox_service', 'notifications')
), writes AS (
    SELECT datname, wal_bytes, wal_fpi, calls, rows, begins_attempt,
           target[1] LIKE 'insert%' AS inserting, target[2] AS relation
    FROM targets
)
SELECT datname,
       COALESCE(CASE datname
           WHEN 'central_sampler' THEN CASE
               WHEN inserting AND relation = 'sampler_event' THEN 'journal_append'
               WHEN inserting AND relation = 'sampler_event_block' THEN 'journal_pack'
               WHEN relation IN ('sampler_event', 'sampler_event_block') THEN 'journal_maintenance'
               WHEN inserting AND relation = 'sampler_intent' THEN 'intent_insert'
               WHEN relation IN ('sampler_intent', 'sampler_intent_started_item', 'sampler_intent_source') THEN 'intent_state'
               WHEN relation IN ('sampler_content', 'sampler_context', 'sampler_request_recipe',
                                 'sampler_compaction_adoption') THEN 'context'
               WHEN begins_attempt OR relation IN ('sampler_provider_attempt', 'sampler_model_step') THEN 'provider'
               WHEN relation IN ('sampler_tool_call', 'sampler_tool_dispatch', 'sampler_tool_output',
                                 'sampler_cell', 'sampler_process', 'sampler_nested_execution') THEN 'tools'
               WHEN relation IN ('sampler_session', 'sampler_conversation', 'sampler_command', 'sampler_interrupt',
                                 'sampler_notification', 'sampler_export_checkpoint', 'sampler_journal_protection',
                                 'sampler_native_recovery_totals') THEN 'session'
           END
           WHEN 'sandbox_service' THEN CASE
               WHEN inserting AND relation = 'session_event' THEN 'journal_append'
               WHEN inserting AND relation = 'session_event_block' THEN 'journal_pack'
               WHEN relation IN ('session_event', 'session_event_block') THEN 'journal_maintenance'
               WHEN relation IN ('session_event_settlement', 'session_event_settled_range',
                                 'session_event_removed_range') THEN 'settlement'
               WHEN relation = 'session_history' THEN 'session'
               WHEN relation IN ('thread_payload_chunk', 'thread_payload_manifest') THEN 'thread_payload'
               WHEN relation IN ('session_fold_pending', 'session_projection_lease', 'thread_checkpoint',
                                 'thread_entity', 'thread_evidence', 'thread_history_summary', 'thread_native_link')
                   THEN 'projection'
           END
           WHEN 'notifications' THEN CASE
               WHEN inserting AND relation = 'github_delivery' THEN 'receipt_ingest'
               WHEN relation IN ('github_delivery', 'github_delivery_work', 'github_delivery_subject') THEN 'receipt_state'
               WHEN relation = 'subscription' THEN 'subscriptions'
               WHEN relation IN ('github_commit_refresh', 'github_comment_refresh', 'github_review_refresh',
                                 'github_pr_api_budget') THEN 'refresh'
               WHEN relation IN ('github_subscription_observation', 'github_subscription_delivery',
                                 'github_branch_subscription_checkpoint', 'github_commit_subscription_snapshot',
                                 'github_pr_state_subscription_snapshot') THEN 'publication'
               WHEN relation IN ('github_subject', 'github_subject_revision', 'github_pull_request',
                                 'github_installation', 'github_repository', 'github_repository_access') THEN 'subjects'
               WHEN relation IN ('github_branch_observation', 'github_comment_event', 'github_commit_current',
                                 'github_commit_event', 'github_mergeability_event', 'github_pr_state_current',
                                 'github_pr_state_event') THEN 'github_state'
           END
       END, 'other') AS family,
       sum(wal_bytes)::bigint AS bytes_total,
       sum(wal_fpi)::bigint AS fpi_total,
       sum(calls)::bigint AS calls_total,
       sum(rows)::bigint AS rows_total
FROM writes
GROUP BY datname, family
