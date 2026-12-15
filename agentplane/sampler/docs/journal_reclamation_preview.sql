\set ON_ERROR_STOP on
\if :{?destination}
\else
  \echo Supply the configured Sampler export checkpoint key with -v destination=...
  \quit 1
\endif
\if :{?recent_tail}
\else
  \set recent_tail 256
\endif

-- Start in the History database. Carry only metadata across the two connections.
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '60s';
SELECT statement_timestamp() AS history_snapshot_at, pg_is_in_recovery() AS history_replica,
       pg_last_wal_replay_lsn() AS history_replay_lsn;
SELECT coalesce(json_agg(row_to_json(h)), '[]') AS history_sessions
FROM (
    SELECT sh.id, sh.source_id, sh.last_cursor, sh.protected_through,
           (SELECT min(r.first_cursor) FROM session_event_settled_range r
            WHERE r.session_id = sh.id) AS first_settled,
           (SELECT min(r.first_cursor) FROM session_event_removed_range r
            WHERE r.session_id = sh.id) AS first_removed
    FROM session_history sh
    WHERE sh.writer_service_uri = 'spiffe://agentplane/central-sampler'
) h
\gset
COMMIT;

\connect central_sampler
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '60s';
SELECT statement_timestamp() AS sampler_snapshot_at, pg_is_in_recovery() AS sampler_replica,
       pg_last_wal_replay_lsn() AS sampler_replay_lsn, :'recent_tail'::integer AS recent_tail;
SELECT :'recent_tail'::integer > 0 AS valid_recent_tail
\gset
\if :valid_recent_tail
\else
  \echo The recent tail must be positive.
  ROLLBACK;
  \quit 1
\endif

-- Bounds are cumulative. A row must fit wholly below every earlier bound.
WITH history AS (
    SELECT * FROM json_to_recordset(:'history_sessions'::json) AS h(
        id uuid, source_id text, last_cursor bigint, protected_through bigint,
        first_settled bigint, first_removed bigint
    )
), candidates AS (
    SELECT ss.id, ss.cursor AS tail, cp.cursor AS checkpoint,
           h.last_cursor, h.first_settled, h.first_removed, h.protected_through,
           (SELECT min(b.sequence) FROM sampler_http_body b WHERE b.session_id = ss.id) AS first_body,
           -- Mirror readAuditHeader and auditQuiescenceReasons in journal_audit.go.
           array_remove(ARRAY[
               CASE WHEN ss.setup_state IN (0, 2) THEN 'setup_not_settled' END,
               CASE WHEN ss.active_turn IS NOT NULL THEN 'active_turn' END,
               CASE WHEN ss.active_command IS NOT NULL THEN 'active_command' END,
               CASE WHEN ss.blocked THEN 'recovery_block' END,
               CASE WHEN c.owner IS NOT NULL AND c.lease_until > statement_timestamp() THEN 'live_sampler_owner' END,
               CASE WHEN EXISTS (
                   SELECT FROM sampler_command x WHERE x.session_id = ss.id AND x.outcome = 1) THEN 'queued_command' END,
               CASE WHEN EXISTS (
                   SELECT FROM sampler_intent x WHERE x.conversation_id = c.id AND x.result_json IS NULL) THEN 'unresolved_intent' END,
               CASE WHEN EXISTS (
                   SELECT FROM sampler_cell x WHERE x.conversation_id = c.id AND x.status = 'live') THEN 'live_cell' END,
               CASE WHEN EXISTS (
                   SELECT FROM sampler_process x WHERE x.conversation_id = c.id
                   AND x.status NOT IN ('exited', 'exited_unread', 'abandoned')) THEN 'live_process' END,
               CASE WHEN EXISTS (
                   SELECT FROM sampler_interrupt x WHERE x.conversation_id = c.id AND x.result_json IS NULL) THEN 'pending_interrupt' END
           ], NULL) AS quiescence_reasons
    FROM sampler_session ss
    JOIN sampler_conversation c ON c.id = ss.conversation_id
    LEFT JOIN sampler_export_checkpoint cp ON cp.session_id = ss.id AND cp.destination = :'destination'
    LEFT JOIN history h ON h.id = ss.id::uuid AND h.source_id = ss.source_id
), journal AS (
    SELECT session_id, sequence AS first_sequence, sequence AS last_sequence,
           false AS is_block, octet_length(entry) AS encoded_bytes
    FROM sampler_event
    UNION ALL
    SELECT session_id, first_sequence, last_sequence, true, octet_length(payload)
    FROM sampler_event_block
), ordered AS MATERIALIZED (
    SELECT *, lag(last_sequence, 1, 0) OVER (
        PARTITION BY session_id ORDER BY first_sequence, last_sequence, is_block
    ) AS previous_last
    FROM journal
), coverage AS (
    SELECT session_id, min(first_sequence) AS local_first, max(last_sequence) AS local_last,
           bool_and(first_sequence = previous_last::bigint + 1 AND first_sequence <= last_sequence) AS contiguous
    FROM ordered
    GROUP BY session_id
), tail_bounds AS (
    SELECT c.*, cardinality(c.quiescence_reasons) = 0 AS quiescent,
           c.tail = coalesce(v.local_last, 0) AND coalesce(v.contiguous, true) AS complete,
           coalesce(v.local_first - 1, 0) AS apparent_floor,
           greatest(0, c.tail - :'recent_tail'::integer) AS older_than_tail
    FROM candidates c LEFT JOIN coverage v ON v.session_id = c.id
), export_bounds AS (
    SELECT *, least(older_than_tail, coalesce(checkpoint, 0)) AS exported
    FROM tail_bounds
), history_bounds AS (
    SELECT *, least(exported, coalesce(last_cursor, 0)) AS received
    FROM export_bounds
), diagnostic_bounds AS (
    SELECT *, least(received, first_settled - 1, first_removed - 1) AS before_history_loss
    FROM history_bounds
), bounds AS (
    SELECT *, least(before_history_loss, first_body::bigint - 1) AS before_pending_body
    FROM diagnostic_bounds
), inventory AS (
    SELECT stage, count(DISTINCT j.session_id) AS sessions_with_rows,
           sum(j.last_sequence::bigint - j.first_sequence + 1) AS entries,
           count(*) FILTER (WHERE NOT j.is_block) AS standalone_rows,
           count(*) FILTER (WHERE j.is_block) AS blocks,
           sum(j.encoded_bytes) AS encoded_bytes
    FROM ordered j
    JOIN bounds b ON b.id = j.session_id
    CROSS JOIN LATERAL (VALUES
        (1, true),
        (2, b.complete),
        (3, b.complete AND j.last_sequence <= b.older_than_tail),
        (4, b.complete AND j.last_sequence <= b.exported),
        (5, b.complete AND j.last_sequence <= b.received),
        (6, b.complete AND j.last_sequence <= b.before_history_loss),
        (7, b.complete AND j.last_sequence <= b.before_pending_body),
        (8, b.complete AND b.quiescent AND j.last_sequence <= b.before_pending_body),
        (9, b.complete AND b.quiescent
            AND j.last_sequence <= least(b.before_pending_body, coalesce(b.protected_through, 0)))
    ) AS s(stage, included)
    WHERE included
    GROUP BY stage
), details AS (
    SELECT count(*) AS sessions, count(*) FILTER (WHERE quiescent) AS quiescent_sessions,
           count(*) FILTER (WHERE NOT complete) AS incomplete_local_sessions,
           max(apparent_floor) AS max_apparent_local_floor,
           sum(least(tail, :'recent_tail'::integer)) AS recent_tail_entries,
           sum(older_than_tail - exported) AS export_lag_entries_before_tail,
           count(*) FILTER (WHERE last_cursor IS NULL) AS missing_matching_history_source_sessions,
           count(*) FILTER (WHERE first_settled <= received) AS history_settlement_sessions_in_range,
           count(*) FILTER (WHERE first_removed <= received) AS history_removal_sessions_in_range,
           count(*) FILTER (WHERE first_body <= exported) AS pending_body_sessions_in_range,
           (SELECT count(*) FROM sampler_http_body) AS pending_local_body_rows,
           pg_total_relation_size('sampler_event') AS event_relation_bytes,
           pg_total_relation_size('sampler_event_block') AS block_relation_bytes,
           count(*) FILTER (WHERE protected_through > 0) AS history_protected_sessions,
           coalesce(max(protected_through), 0) AS max_history_protected_through
    FROM bounds
)
SELECT jsonb_pretty(jsonb_build_object(
    'snapshot_counts', (SELECT to_jsonb(d) FROM details d),
    'quiescence_exclusions', (
        SELECT coalesce(jsonb_object_agg(reason, sessions), '{}')
        FROM (
            SELECT reason, count(*) AS sessions
            FROM bounds CROSS JOIN LATERAL unnest(quiescence_reasons) AS q(reason)
            GROUP BY reason
        ) reasons
    ),
    'cumulative_bounds', (
        SELECT jsonb_agg(jsonb_build_object(
            'stage', stages.label, 'sessions_with_rows', coalesce(i.sessions_with_rows, 0),
            'entries', coalesce(i.entries, 0), 'standalone_rows', coalesce(i.standalone_rows, 0),
            'blocks', coalesce(i.blocks, 0), 'encoded_bytes', coalesce(i.encoded_bytes, 0)
        ) ORDER BY stages.stage)
        FROM (VALUES
            (1, 'all local physical records'),
            (2, 'complete local coverage from cursor 1'),
            (3, 'before recent tail'),
            (4, 'through completed export'),
            (5, 'through matching History source cursor'),
            (6, 'before first History settlement or removal'),
            (7, 'before first pending Sampler HTTP body'),
            (8, 'quiescent Sessions'),
            (9, 'through observed History protection')
        ) stages(stage, label)
        LEFT JOIN inventory i ON i.stage = stages.stage
    )
)) AS reclamation_upper_bounds;
ROLLBACK;
