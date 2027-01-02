-- name: InsertProcess :exec
INSERT INTO sampler_process (id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, environment_uid)
VALUES (sqlc.arg(process_id), sqlc.arg(conversation_id), sqlc.arg(generation), NULL, 'starting', sqlc.arg(tty), NULL, ''::bytea,
    sqlc.narg(model_session_id), sqlc.narg(environment_uid)::text);

-- name: GetProcess :one
SELECT id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, omitted_bytes, environment_uid
FROM sampler_process WHERE id = sqlc.arg(process_id) AND conversation_id = sqlc.arg(conversation_id)
    AND environment_uid IS NOT DISTINCT FROM sqlc.narg(environment_uid)::text;

-- name: ProcessByModelSession :one
SELECT id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, omitted_bytes, environment_uid
FROM sampler_process
WHERE conversation_id = sqlc.arg(conversation_id) AND model_session_id = sqlc.arg(model_session_id)::integer AND status <> 'exited'
    AND environment_uid IS NOT DISTINCT FROM sqlc.narg(environment_uid)::text;

-- name: LockProcess :one
SELECT id, conversation_id, generation, after_seq, status, tty, exit_code, buffered_output, model_session_id, omitted_bytes, environment_uid
FROM sampler_process WHERE id = sqlc.arg(process_id) AND conversation_id = sqlc.arg(conversation_id)
    AND environment_uid IS NOT DISTINCT FROM sqlc.narg(environment_uid)::text FOR UPDATE;

-- name: UpdateProcess :exec
UPDATE sampler_process SET after_seq = sqlc.narg(after_seq), status = sqlc.arg(status), exit_code = sqlc.narg(exit_code),
    buffered_output = COALESCE(sqlc.narg(buffered_output)::bytea, ''::bytea), omitted_bytes = sqlc.arg(omitted_bytes)
WHERE id = sqlc.arg(process_id) AND conversation_id = sqlc.arg(conversation_id);

-- Handle snapshots and scheduling never inspect buffered output. Keep the payload on the keyed process read
-- path, including for exited handles whose output remains unread. sampler_process_snapshot_idx has this
-- filter as its predicate; change both.
-- name: SnapshotProcesses :many
SELECT id, status, tty, exit_code, model_session_id, environment_uid
FROM sampler_process WHERE conversation_id = sqlc.arg(conversation_id) AND status NOT IN ('exited', 'abandoned');

-- name: UpsertCell :exec
INSERT INTO sampler_cell (id, conversation_id, generation, status)
VALUES (sqlc.arg(cell_id), sqlc.arg(conversation_id), sqlc.arg(generation), sqlc.arg(status))
ON CONFLICT (id, conversation_id, generation) DO UPDATE SET status = EXCLUDED.status;

-- name: LiveCells :many
SELECT id, conversation_id, generation, status FROM sampler_cell WHERE conversation_id = sqlc.arg(conversation_id) AND status = 'live';

-- name: LiveWork :one
SELECT
    ((SELECT count(*) FROM sampler_cell legacy WHERE legacy.conversation_id = sqlc.arg(conversation_id)::uuid AND legacy.status = 'live')
     + (SELECT count(*) FROM code_mode_cell worker JOIN sampler_session s ON s.id = worker.session_id
        WHERE s.conversation_id = sqlc.arg(conversation_id)::uuid AND worker.finished_at IS NULL))::bigint AS live_cells,
    (SELECT count(*) FROM sampler_process p
     WHERE p.conversation_id = sqlc.arg(conversation_id)::uuid AND p.status NOT IN ('exited', 'exited_unread', 'abandoned')) AS live_processes,
    (SELECT count(*) FROM sampler_intent i WHERE i.conversation_id = sqlc.arg(conversation_id)::uuid AND i.result_proto IS NULL) AS unresolved_intents;

-- name: HasLiveCell :one
SELECT EXISTS (SELECT 1 FROM sampler_cell WHERE conversation_id = sqlc.arg(conversation_id) AND status = 'live');

-- name: HasLiveProcess :one
SELECT EXISTS (
    SELECT 1 FROM sampler_process WHERE conversation_id = sqlc.arg(conversation_id) AND status NOT IN ('exited', 'exited_unread', 'abandoned')
);

-- name: AdoptExecutorProcesses :exec
UPDATE sampler_process SET generation = sqlc.arg(generation)
WHERE conversation_id = sqlc.arg(conversation_id)
    AND environment_uid IS NOT DISTINCT FROM sqlc.arg(environment_uid)::text
    AND generation < sqlc.arg(generation)
    AND status NOT IN ('exited', 'exited_unread', 'abandoned');

-- name: ExecutorHasLiveProcess :one
SELECT EXISTS (
    SELECT 1 FROM sampler_process WHERE conversation_id = sqlc.arg(conversation_id)
        AND environment_uid IS NOT DISTINCT FROM sqlc.narg(environment_uid)::text
        AND status NOT IN ('exited', 'exited_unread', 'abandoned')
);

-- name: ConversationOwnerActive :one
SELECT (owner IS NOT NULL AND generation = sqlc.arg(generation) AND lease_until > clock_timestamp())::bool
FROM sampler_conversation WHERE id = sqlc.arg(conversation_id);

-- name: InsertInterrupt :exec
INSERT INTO sampler_interrupt (id, conversation_id, generation, target_turn)
VALUES (sqlc.arg(interrupt_id), sqlc.arg(conversation_id), sqlc.arg(generation), NULL);

-- name: PendingInterrupts :many
SELECT id FROM sampler_interrupt
WHERE conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation) AND result_proto IS NULL ORDER BY id;

-- name: HasPendingInterrupt :one
SELECT EXISTS (
    SELECT 1 FROM sampler_interrupt
    WHERE conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation) AND result_proto IS NULL
);

-- A user interrupt ends the current command's retry chain. Keep its attempt ancestry and failure evidence,
-- but never leave transient retry work runnable.
-- name: SuppressCommandRetries :exec
UPDATE sampler_provider_attempt a
SET retry_not_before = NULL, retry_suppression = 'interrupted', has_retry_suppression = TRUE
FROM sampler_model_step s
WHERE a.step_id = s.step_id AND s.conversation_id = sqlc.arg(conversation_id) AND s.command_id = sqlc.arg(command_id)::text
    AND a.retry_not_before IS NOT NULL;

-- name: SetInterruptResult :execrows
UPDATE sampler_interrupt SET result_proto = sqlc.arg(result)::bytea
WHERE id = sqlc.arg(interrupt_id) AND conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation);

-- An interrupt replaces the result of the turn's pending intent, which may already be settled.
-- name: SetIntentResult :exec
UPDATE sampler_intent SET result_proto = sqlc.arg(result)::bytea WHERE id = sqlc.arg(intent_id);

-- name: InsertInterruptIntent :exec
INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_proto, result_proto)
VALUES (sqlc.arg(intent_id), sqlc.arg(conversation_id), sqlc.arg(generation), 'interrupt', sqlc.arg(request)::bytea,
    sqlc.arg(result)::bytea);

-- name: UnresolvedIntents :many
SELECT id, effect_kind FROM sampler_intent
WHERE conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation) AND result_proto IS NULL;

-- name: SettlePendingInterrupts :exec
UPDATE sampler_interrupt SET result_proto = sqlc.arg(result)::bytea
WHERE conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation) AND result_proto IS NULL;
