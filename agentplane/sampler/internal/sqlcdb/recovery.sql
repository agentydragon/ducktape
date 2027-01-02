-- name: RecoveryStats :one
SELECT t.recoveries, t.abandoned_intents, t.abandoned_cells, t.abandoned_processes, t.successful_turns, t.repeated_recoveries,
    (SELECT count(*) FROM sampler_session b WHERE b.blocked) AS blocked_sessions,
    waiting.sessions AS waiting_sessions, waiting.unknown_age AS waiting_unknown_age_sessions,
    (waiting.oldest_since IS NOT NULL)::bool AS has_oldest_waiting,
    COALESCE(EXTRACT(EPOCH FROM statement_timestamp() - waiting.oldest_since)::double precision, 0)::double precision AS oldest_waiting_age_seconds
FROM sampler_native_recovery_totals t
CROSS JOIN (
    SELECT count(*) AS sessions, count(*) FILTER (WHERE w.native_recovery_waiting_since IS NULL) AS unknown_age,
        min(w.native_recovery_waiting_since) AS oldest_since
    FROM sampler_session w WHERE w.awaiting_native_recovery_turn
) waiting;

-- name: CountAutomaticRecovery :exec
UPDATE sampler_native_recovery_totals SET recoveries = recoveries + 1,
    abandoned_intents = abandoned_intents + sqlc.arg(intents)::bigint, abandoned_cells = abandoned_cells + sqlc.arg(cells)::bigint,
    abandoned_processes = abandoned_processes + sqlc.arg(processes)::bigint,
    repeated_recoveries = repeated_recoveries + sqlc.arg(repeated)::boolean::integer;

-- Linked Code Mode calls settle through the worker's durable inbox. The next owner can
-- reconcile the same intent, so it must never be abandoned by legacy boundary recovery.
-- name: LockUnresolvedNonPoolIntents :many
SELECT i.id, i.generation, i.effect_kind, i.request_proto FROM sampler_intent i
WHERE i.conversation_id = sqlc.arg(conversation_id) AND i.result_proto IS NULL
    AND NOT EXISTS (SELECT 1 FROM code_mode_call_intent link WHERE link.intent_id = i.id)
ORDER BY i.id FOR UPDATE;

-- An older generation is fenced out, so its unresolved non-pool intents and live legacy cells
-- cannot settle on their own. A same-generation host failure likewise orphans them.
-- A provider attempt an older generation abandoned at
-- its drain deadline waits for this takeover. settleable_block repeats RecoverableSessions' predicate.
-- name: CodeHostState :one
SELECT c.code_host_instance,
    (EXISTS (SELECT 1 FROM sampler_intent i WHERE i.conversation_id = c.id AND i.result_proto IS NULL AND i.generation < sqlc.arg(generation)
        AND NOT EXISTS (SELECT 1 FROM code_mode_call_intent link WHERE link.intent_id = i.id))
    OR EXISTS (SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id = c.id AND cell.status = 'live' AND cell.generation < sqlc.arg(generation))
    OR EXISTS (SELECT 1 FROM sampler_session s
        JOIN sampler_model_step step ON step.conversation_id = s.conversation_id AND step.command_id = s.active_command
        JOIN sampler_provider_attempt a ON a.step_id = step.step_id
        JOIN sampler_intent i ON i.id = a.intent_id
        WHERE s.conversation_id = c.id AND i.generation < sqlc.arg(generation)
            AND a.failure_class = 'draining' AND NOT a.has_retry_suppression))::bool AS stale_work,
    (ss.blocked AND ss.setup_state = ANY(sqlc.arg(settled_setup_states)::integer[])
        AND NOT EXISTS (SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id = c.id AND intent.result_proto IS NULL
            AND intent.effect_kind <> 'sampling')
        AND NOT EXISTS (SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id = c.id AND cell.status = 'live')
        AND NOT EXISTS (SELECT 1 FROM sampler_process proc
            WHERE proc.conversation_id = c.id AND proc.status NOT IN ('exited', 'exited_unread', 'abandoned'))
        AND (c.pending_intent_kind IS NULL OR c.pending_intent_kind = 'sampling'))::bool AS settleable_block
FROM sampler_conversation c JOIN sampler_session ss ON ss.conversation_id = c.id
WHERE c.id = sqlc.arg(conversation_id);

-- A real host reset changes the model-visible execution context. Preserve attempt ancestry and failure
-- evidence, but suppress a retry of its frozen request.
-- name: SuppressHostLossRetries :exec
UPDATE sampler_provider_attempt a
SET retry_not_before = NULL, retry_suppression = 'host_loss', has_retry_suppression = TRUE
FROM sampler_model_step s
WHERE a.step_id = s.step_id AND s.conversation_id = sqlc.arg(conversation_id) AND s.command_id = sqlc.arg(command_id)::text
    AND (a.retry_not_before IS NOT NULL OR a.failure_class = 'draining');

-- name: HasRecordedCodeHost :one
SELECT (code_host_instance IS NOT NULL)::bool FROM sampler_conversation WHERE id = sqlc.arg(conversation_id);

-- name: ResetCodeHost :exec
UPDATE sampler_conversation SET code_session_epoch = code_session_epoch + 1, code_host_instance = NULL WHERE id = sqlc.arg(conversation_id);

-- name: AbandonLiveCells :many
UPDATE sampler_cell SET status = 'abandoned' WHERE conversation_id = sqlc.arg(conversation_id) AND status = 'live' RETURNING id;

-- name: AbandonLiveProcesses :many
UPDATE sampler_process SET status = 'abandoned'
WHERE conversation_id = sqlc.arg(conversation_id) AND status NOT IN ('exited', 'exited_unread', 'abandoned')
RETURNING id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, omitted_bytes;

-- name: LockLiveProcesses :many
SELECT id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, omitted_bytes
FROM sampler_process WHERE conversation_id = sqlc.arg(conversation_id) AND status NOT IN ('exited', 'exited_unread', 'abandoned')
FOR UPDATE;

-- name: AbandonProcess :exec
UPDATE sampler_process SET status = 'abandoned' WHERE id = sqlc.arg(process_id) AND conversation_id = sqlc.arg(conversation_id);

-- name: ConversationLeaseActive :one
SELECT (owner IS NOT NULL AND lease_until IS NOT NULL AND lease_until > clock_timestamp())::bool
FROM sampler_conversation WHERE id = sqlc.arg(conversation_id);

-- name: SetSessionConfiguration :exec
UPDATE sampler_session SET configuration = sqlc.arg(configuration) WHERE id = sqlc.arg(session_id);

-- name: RebindSessionConfiguration :exec
UPDATE sampler_session SET configuration = sqlc.arg(configuration), workspace_prepared = false WHERE id = sqlc.arg(session_id);

-- name: FenceOperatorRecovery :exec
UPDATE sampler_conversation SET generation = generation + 1, code_session_epoch = code_session_epoch + 1, owner = NULL, lease_until = NULL
WHERE id = sqlc.arg(conversation_id);

-- Fence late completions before queued input can run on a fresh logical host.
-- name: FenceAutomaticRecovery :exec
UPDATE sampler_conversation SET generation = generation + 1, code_session_epoch = code_session_epoch + 1,
    code_host_instance = NULL, owner = NULL, lease_until = NULL
WHERE id = sqlc.arg(conversation_id);

-- name: FrozenCompactionRetry :one
SELECT EXISTS (
    SELECT 1 FROM sampler_model_step step
    JOIN sampler_provider_attempt a ON a.step_id = step.step_id
    WHERE step.conversation_id = sqlc.arg(conversation_id) AND step.command_id = sqlc.arg(command_id)::text
        AND a.retry_not_before IS NOT NULL AND step.kind = 'compaction'
        AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
);

-- Provider requests have no executor mutation to replay. The current owner separately abandons their fenced
-- intent before creating a budgeted successor; native effects must still be reconciled before any command
-- can continue. Linked Code Mode calls have their own reconciliation under the new owner.
-- name: HasEarlierUnresolvedEffect :one
SELECT EXISTS (
    SELECT 1 FROM sampler_intent i
    WHERE i.conversation_id = sqlc.arg(conversation_id) AND i.generation <> sqlc.arg(generation) AND i.result_proto IS NULL
        AND i.effect_kind NOT IN ('sampling', 'compaction')
        AND i.id IS DISTINCT FROM sqlc.narg(resumable_intent_id)::text::uuid
        AND NOT EXISTS (SELECT 1 FROM code_mode_cell cell WHERE cell.origin_intent_id = i.id)
        AND NOT EXISTS (SELECT 1 FROM code_mode_call_intent link WHERE link.intent_id = i.id)
);

-- Work scans select on durable pending work only. The conversation's `stopped` flag stays set after a rejected
-- turn until the next command is processed, so filtering on it hid queued input whose direct wake reached a
-- retiring driver or another replica. RecoverableSessions and OwnedWork share this work predicate.
-- Keep the pool branches in sync with HasCodeModeWork; separate branches match the partial indexes.
--
-- A settleable block holds for a blocked Session that nothing outside the Sampler can still change: setup
-- finished, no cell or process is live, and every unresolved intent is a provider sampling request, which is
-- not an external mutation. Such a block came from a failure around that request, such as a database stall,
-- and settles at the next claim. Compaction keeps its operator boundary. CodeHostState repeats it.
-- name: RecoverableSessions :many
SELECT ss.id FROM sampler_session ss JOIN sampler_conversation c ON c.id = ss.conversation_id
WHERE (c.owner IS NULL OR c.lease_until IS NULL OR c.lease_until <= clock_timestamp())
    AND NOT (ss.id = ANY(sqlc.arg(exclude)::varchar[]))
    AND ((ss.blocked = FALSE OR c.code_host_instance IS NOT NULL AND c.code_host_instance <> sqlc.arg(instance_id)::uuid)
        AND (ss.setup_state = sqlc.arg(running_setup_state)::integer
            OR EXISTS (SELECT 1 FROM sampler_command cmd WHERE cmd.session_id = ss.id AND cmd.outcome = sqlc.arg(accepted_outcome)::integer)
            OR EXISTS (SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id = c.id AND cell.status = 'live')
            OR EXISTS (SELECT 1 FROM sampler_process proc
                WHERE proc.conversation_id = c.id AND proc.status NOT IN ('exited', 'exited_unread', 'abandoned'))
            OR EXISTS (SELECT 1 FROM code_mode_cell cell
                WHERE cell.session_id = ss.id AND cell.claimed_at IS NOT NULL AND cell.finished_at IS NULL)
            OR EXISTS (SELECT 1 FROM code_mode_cell cell
                WHERE cell.session_id = ss.id AND cell.claimed_at IS NULL AND cell.finished_at IS NULL)
            OR EXISTS (SELECT 1 FROM code_mode_cell_event e WHERE e.session_id = ss.id AND e.kind = 'call'
                AND NOT EXISTS (SELECT 1 FROM code_mode_call_result a
                    WHERE a.session_id = e.session_id AND a.cell_id = e.cell_id AND a.seq = e.seq))
            OR EXISTS (SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id = c.id AND intent.result_proto IS NULL))
        OR (ss.blocked AND ss.setup_state = ANY(sqlc.arg(settled_setup_states)::integer[])
            AND NOT EXISTS (SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id = c.id AND intent.result_proto IS NULL
                AND intent.effect_kind <> 'sampling')
            AND NOT EXISTS (SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id = c.id AND cell.status = 'live')
            AND NOT EXISTS (SELECT 1 FROM sampler_process proc
                WHERE proc.conversation_id = c.id AND proc.status NOT IN ('exited', 'exited_unread', 'abandoned'))
            AND (c.pending_intent_kind IS NULL OR c.pending_intent_kind = 'sampling')))
ORDER BY ss.id LIMIT sqlc.arg(row_limit);

-- name: OwnedWork :many
SELECT ss.id FROM sampler_session ss JOIN sampler_conversation c ON c.id = ss.conversation_id
WHERE ss.blocked = FALSE AND c.owner = ANY(sqlc.arg(tokens)::uuid[]) AND c.lease_until > clock_timestamp()
    AND (ss.setup_state = sqlc.arg(running_setup_state)::integer
        OR EXISTS (SELECT 1 FROM sampler_command cmd WHERE cmd.session_id = ss.id AND cmd.outcome = sqlc.arg(accepted_outcome)::integer)
        OR EXISTS (SELECT 1 FROM sampler_cell cell WHERE cell.conversation_id = c.id AND cell.status = 'live')
        OR EXISTS (SELECT 1 FROM sampler_process proc
            WHERE proc.conversation_id = c.id AND proc.status NOT IN ('exited', 'exited_unread', 'abandoned'))
        OR EXISTS (SELECT 1 FROM code_mode_cell cell
            WHERE cell.session_id = ss.id AND cell.claimed_at IS NOT NULL AND cell.finished_at IS NULL)
        OR EXISTS (SELECT 1 FROM code_mode_cell cell
            WHERE cell.session_id = ss.id AND cell.claimed_at IS NULL AND cell.finished_at IS NULL)
        OR EXISTS (SELECT 1 FROM code_mode_cell_event e WHERE e.session_id = ss.id AND e.kind = 'call'
            AND NOT EXISTS (SELECT 1 FROM code_mode_call_result a
                WHERE a.session_id = e.session_id AND a.cell_id = e.cell_id AND a.seq = e.seq))
        OR EXISTS (SELECT 1 FROM sampler_intent intent WHERE intent.conversation_id = c.id AND intent.result_proto IS NULL))
ORDER BY ss.id;
