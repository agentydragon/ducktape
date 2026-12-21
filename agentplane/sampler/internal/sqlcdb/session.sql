-- Every Session read selects the columns of GetSession.
-- name: GetSession :one
SELECT id, conversation_id, COALESCE(service_spiffe_id, account_uid)::text AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = $1;

-- name: LockSession :one
SELECT id, conversation_id, COALESCE(service_spiffe_id, account_uid)::text AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = $1 FOR UPDATE;

-- name: LockConversationSession :one
SELECT id, conversation_id, COALESCE(service_spiffe_id, account_uid)::text AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = sqlc.arg(session_id) AND conversation_id = sqlc.arg(conversation_id) FOR UPDATE;

-- name: LockSessionOfConversation :one
SELECT id, conversation_id, COALESCE(service_spiffe_id, account_uid)::text AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE conversation_id = $1 FOR UPDATE;

-- name: LockSessionCreation :exec
SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(session_id)::text));

-- name: InsertSession :exec
INSERT INTO sampler_session (id, conversation_id, account_uid, service_spiffe_id, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked)
VALUES (sqlc.arg(session_id), sqlc.arg(conversation_id), sqlc.arg(account_uid), sqlc.narg(service_spiffe_id), sqlc.arg(configuration),
    sqlc.arg(model), sqlc.arg(effort), sqlc.arg(source_id), 0, NULL, NULL, FALSE, sqlc.arg(setup_state), FALSE, FALSE);

-- name: SessionActiveTurn :one
SELECT id, active_turn FROM sampler_session WHERE conversation_id = $1;

-- name: UpdateSession :exec
UPDATE sampler_session SET model = sqlc.arg(model)::text, effort = sqlc.arg(effort)::text,
    active_turn = sqlc.narg(active_turn)::text, active_command = sqlc.narg(active_command)::text,
    workspace_prepared = sqlc.arg(workspace_prepared), setup_state = sqlc.arg(setup_state), setup_started = sqlc.arg(setup_started),
    blocked = sqlc.arg(blocked), blocked_reason = sqlc.narg(blocked_reason)::text, cursor = sqlc.arg(cursor)::integer,
    awaiting_native_recovery_turn = sqlc.arg(awaiting_native_recovery_turn)
WHERE id = sqlc.arg(session_id)::text;

-- name: HostSessions :many
SELECT s.id, s.conversation_id, s.active_turn, s.setup_state, s.blocked, s.blocked_reason, c.pending_intent_id, c.pending_intent_kind,
    COALESCE(retry.attempt_no, 0)::smallint AS provider_retry_attempt,
    retry.retry_not_before AS provider_retry_not_before,
    retry.result_json AS provider_retry_result_json,
    (SELECT count(*) FROM sampler_command q
        WHERE q.session_id = s.id AND q.outcome = sqlc.arg(accepted_outcome)::integer AND q.id IS DISTINCT FROM s.active_command)::integer AS pending_commands
FROM sampler_session s JOIN sampler_conversation c ON c.id = s.conversation_id
LEFT JOIN LATERAL (
    SELECT a.attempt_no, a.retry_not_before, i.result_json
    FROM sampler_model_step step
    JOIN sampler_provider_attempt a ON a.step_id = step.step_id
    JOIN sampler_intent i ON i.id = a.intent_id
    WHERE step.conversation_id = c.id AND step.command_id = s.active_command
        AND NOT s.blocked AND c.pending_intent_id IS NULL
        AND a.result_status = 'abandoned' AND a.retry_suppression IS NULL
        AND COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before IS NOT NULL AND a.attempt_no < step.budget
        AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
        AND NOT EXISTS (SELECT 1 FROM sampler_interrupt
            WHERE conversation_id = c.id AND generation = c.generation AND result_json IS NULL)
    ORDER BY i.id LIMIT 1
) retry ON TRUE
WHERE COALESCE(s.service_spiffe_id, s.account_uid) = sqlc.arg(owner_key)::text ORDER BY s.id;

-- name: CountSessions :one
SELECT count(*) FROM sampler_session;

-- name: AuditHeader :one
SELECT ss.id, ss.source_id, ss.cursor, ss.configuration, ss.setup_state, ss.blocked, ss.active_turn, ss.active_command,
    (c.owner IS NOT NULL AND c.lease_until > statement_timestamp())::bool AS live_owner,
    EXISTS (SELECT 1 FROM sampler_command x WHERE x.session_id = ss.id AND x.outcome = sqlc.arg(accepted_outcome)::integer) AS queued,
    EXISTS (SELECT 1 FROM sampler_intent x WHERE x.conversation_id = c.id AND x.result_json IS NULL) AS intent,
    EXISTS (SELECT 1 FROM sampler_cell x WHERE x.conversation_id = c.id AND x.status = 'live') AS cell,
    EXISTS (SELECT 1 FROM sampler_process x WHERE x.conversation_id = c.id AND x.status NOT IN ('exited', 'exited_unread', 'abandoned')) AS process,
    EXISTS (SELECT 1 FROM sampler_interrupt x WHERE x.conversation_id = c.id AND x.result_json IS NULL) AS interrupt
FROM sampler_session ss JOIN sampler_conversation c ON c.id = ss.conversation_id WHERE ss.id = sqlc.arg(session_id)::text;
