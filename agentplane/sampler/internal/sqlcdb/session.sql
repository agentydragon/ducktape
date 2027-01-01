-- Every Session read selects the columns of GetSession.
-- name: GetSession :one
SELECT id, conversation_id, service_spiffe_id AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = $1;

-- name: LockSession :one
-- Session row locks are NO KEY UPDATE: the Sampler never changes a Session's id, and FOR UPDATE would also block
-- the KEY SHARE that Code Mode supervisor foreign-key checks take while holding a cell, which Sampler
-- transactions lock after the Session.
SELECT id, conversation_id, service_spiffe_id AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = $1 FOR NO KEY UPDATE;

-- name: LockConversationSession :one
-- NO KEY UPDATE, as in LockSession.
SELECT id, conversation_id, service_spiffe_id AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE id = sqlc.arg(session_id) AND conversation_id = sqlc.arg(conversation_id) FOR NO KEY UPDATE;

-- name: LockSessionOfConversation :one
-- NO KEY UPDATE, as in LockSession.
SELECT id, conversation_id, service_spiffe_id AS owner_key, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
    awaiting_native_recovery_turn
FROM sampler_session WHERE conversation_id = $1 FOR NO KEY UPDATE;

-- name: LockSessionCreation :exec
SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(session_id)::text));

-- name: InsertSession :exec
INSERT INTO sampler_session (id, conversation_id, service_spiffe_id, configuration, model, effort,
    source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked)
VALUES (sqlc.arg(session_id), sqlc.arg(conversation_id), sqlc.arg(service_spiffe_id), sqlc.arg(configuration),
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
    (SELECT count(*) FROM sampler_command q
        WHERE q.session_id = s.id AND q.outcome = sqlc.arg(accepted_outcome)::integer AND q.id IS DISTINCT FROM s.active_command)::integer AS pending_commands
FROM sampler_session s JOIN sampler_conversation c ON c.id = s.conversation_id
WHERE s.service_spiffe_id = sqlc.arg(owner_key)::text
    AND (sqlc.arg(ids)::text[] IS NULL OR s.id = ANY(sqlc.arg(ids)::text[]))
ORDER BY s.id;

-- name: CountSessions :one
SELECT count(*) FROM sampler_session;

-- name: AuditHeader :one
SELECT ss.id, ss.source_id, ss.cursor, ss.configuration, ss.setup_state, ss.blocked, ss.active_turn, ss.active_command,
    (c.owner IS NOT NULL AND c.lease_until > statement_timestamp())::bool AS live_owner,
    EXISTS (SELECT 1 FROM sampler_command x WHERE x.session_id = ss.id AND x.outcome = sqlc.arg(accepted_outcome)::integer) AS queued,
    EXISTS (SELECT 1 FROM sampler_intent x WHERE x.conversation_id = c.id AND x.result_proto IS NULL) AS intent,
    EXISTS (SELECT 1 FROM sampler_cell x WHERE x.conversation_id = c.id AND x.status = 'live') AS cell,
    EXISTS (SELECT 1 FROM sampler_process x WHERE x.conversation_id = c.id AND x.status NOT IN ('exited', 'exited_unread', 'abandoned')) AS process,
    EXISTS (SELECT 1 FROM sampler_interrupt x WHERE x.conversation_id = c.id AND x.result_proto IS NULL)
        AS interrupt
FROM sampler_session ss JOIN sampler_conversation c ON c.id = ss.conversation_id WHERE ss.id = sqlc.arg(session_id)::text;
