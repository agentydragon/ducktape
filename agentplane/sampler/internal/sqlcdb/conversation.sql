-- Every conversation read selects the columns of GetConversation; lockOwnerWithContextRefs scans them in this
-- order from the lease fence.
-- name: GetConversation :one
SELECT id, generation, owner, pending_intent_id, pending_intent_kind, stopped, executor_session, transcript_context_id,
    active_context_id, transcript_control_proto, active_control_proto, instructions, context_tokens, executor_shell,
    environment_context_proto, api, current_adoption_id
FROM sampler_conversation WHERE id = $1;

-- name: LockConversation :one
SELECT id, generation, owner, pending_intent_id, pending_intent_kind, stopped, executor_session, transcript_context_id,
    active_context_id, transcript_control_proto, active_control_proto, instructions, context_tokens, executor_shell,
    environment_context_proto, api, current_adoption_id
FROM sampler_conversation WHERE id = $1 FOR UPDATE;

-- name: LockSessionConversation :one
SELECT id, generation, owner, pending_intent_id, pending_intent_kind, stopped, executor_session, transcript_context_id,
    active_context_id, transcript_control_proto, active_control_proto, instructions, context_tokens, executor_shell,
    environment_context_proto, api, current_adoption_id
FROM sampler_conversation WHERE id = (SELECT s.conversation_id FROM sampler_session s WHERE s.id = $1) FOR UPDATE;

-- name: ConversationAPI :one
SELECT api FROM sampler_conversation WHERE id = $1;

-- name: InsertSessionConversation :exec
INSERT INTO sampler_conversation (id, generation, owner, lease_until, stopped, executor_session, instructions,
    context_tokens, api)
VALUES (sqlc.arg(conversation_id), 0, NULL, NULL, FALSE, NULL, sqlc.arg(instructions)::text, NULL, sqlc.arg(api));

-- name: InsertConversation :exec
INSERT INTO sampler_conversation (id, generation, owner, lease_until, stopped, executor_session, instructions, context_tokens, api)
VALUES (sqlc.arg(conversation_id), 0, NULL, NULL, FALSE, NULL, sqlc.narg(instructions), NULL, sqlc.arg(api));

-- name: SetCodeHostInstance :exec
UPDATE sampler_conversation SET code_host_instance = sqlc.arg(instance)::uuid WHERE id = sqlc.arg(conversation_id);

-- name: SetConversationStopped :exec
UPDATE sampler_conversation SET stopped = sqlc.arg(stopped) WHERE id = sqlc.arg(conversation_id);

-- name: SetConversationStatus :exec
UPDATE sampler_conversation SET pending_intent_id = sqlc.narg(pending_intent_id), pending_intent_kind = sqlc.narg(pending_intent_kind),
    stopped = sqlc.arg(stopped)
WHERE id = sqlc.arg(conversation_id);

-- name: UpdateConversation :exec
UPDATE sampler_conversation SET pending_intent_id = sqlc.narg(pending_intent_id), pending_intent_kind = sqlc.narg(pending_intent_kind),
    stopped = sqlc.arg(stopped), executor_session = sqlc.narg(executor_session), transcript_context_id = sqlc.narg(transcript_context_id),
    active_context_id = sqlc.narg(active_context_id), transcript_control_proto = sqlc.arg(transcript_control_proto),
    active_control_proto = sqlc.narg(active_control_proto), context_tokens = sqlc.narg(context_tokens),
    executor_shell = sqlc.narg(executor_shell), environment_context_proto = sqlc.narg(environment_context_proto)
WHERE id = sqlc.arg(conversation_id);

-- name: SetExecutorSession :exec
UPDATE sampler_conversation SET executor_session = sqlc.narg(executor_session)::text, executor_shell = sqlc.narg(executor_shell)::text
WHERE id = sqlc.arg(conversation_id);

-- name: AdoptionMatchesBoundary :one
-- An adoption of an empty transcript sealed no prefix.
SELECT (transcript_sequence = 0 OR (transcript_sequence = sqlc.arg(count)::bigint
        AND transcript_context_id = sqlc.arg(head)::text AND turn_complete = sqlc.arg(turn_complete)::bool))::bool
FROM sampler_compaction_adoption WHERE conversation_id = sqlc.arg(conversation_id) AND intent_id = sqlc.arg(intent_id);

-- The conversation owner lock serializes reads and writes for all its bindings.
-- name: ExecutorBinding :one
SELECT conversation_id, environment_uid, incarnation_uid, executor_session, executor_shell
FROM sampler_executor_binding
WHERE conversation_id = sqlc.arg(conversation_id) AND environment_uid = sqlc.arg(environment_uid);

-- name: SaveExecutorBinding :exec
INSERT INTO sampler_executor_binding (conversation_id, environment_uid, incarnation_uid, executor_session, executor_shell)
VALUES (sqlc.arg(conversation_id), sqlc.arg(environment_uid), sqlc.arg(incarnation_uid),
    sqlc.narg(executor_session)::text, sqlc.narg(executor_shell)::text)
ON CONFLICT (conversation_id, environment_uid) DO UPDATE SET
    incarnation_uid = EXCLUDED.incarnation_uid, executor_session = EXCLUDED.executor_session, executor_shell = EXCLUDED.executor_shell;
