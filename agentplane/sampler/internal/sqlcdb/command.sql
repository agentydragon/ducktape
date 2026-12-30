-- name: GetCommand :one
SELECT id, payload, outcome FROM sampler_command WHERE session_id = sqlc.arg(session_id) AND id = sqlc.arg(command_id);

-- name: CommandOutcome :one
SELECT outcome FROM sampler_command WHERE session_id = sqlc.arg(session_id) AND id = sqlc.arg(command_id);

-- name: SetCommandOutcome :exec
UPDATE sampler_command SET outcome = sqlc.arg(outcome), failure_reason = sqlc.narg(failure_reason)
WHERE session_id = sqlc.arg(session_id) AND id = sqlc.arg(command_id);

-- name: NextAcceptedCommand :one
SELECT id, payload, outcome FROM sampler_command
WHERE session_id = sqlc.arg(session_id) AND outcome = sqlc.arg(accepted_outcome) ORDER BY admission LIMIT 1 FOR UPDATE;

-- name: LockAcceptedCommands :many
SELECT id, payload, outcome FROM sampler_command
WHERE session_id = sqlc.arg(session_id) AND outcome = sqlc.arg(accepted_outcome) ORDER BY admission FOR UPDATE;

-- name: AcceptedCommandPayloads :many
SELECT payload FROM sampler_command WHERE session_id = sqlc.arg(session_id) AND outcome = sqlc.arg(accepted_outcome) ORDER BY admission;

-- name: TurnInterruptPending :one
SELECT EXISTS (
    SELECT 1 FROM sampler_interrupt
    WHERE conversation_id = sqlc.arg(conversation_id) AND generation = sqlc.arg(generation) AND target_turn = sqlc.arg(turn_id)::text
        AND result_json IS NULL AND result_proto IS NULL
);

-- name: InsertTurnInterrupt :exec
INSERT INTO sampler_interrupt (id, conversation_id, generation, target_turn)
VALUES (sqlc.arg(interrupt_id), sqlc.arg(conversation_id), sqlc.arg(generation), sqlc.arg(turn_id)::text);

-- name: SettleTurnInterrupts :exec
UPDATE sampler_interrupt SET result_proto = sqlc.arg(result)::bytea
WHERE conversation_id = sqlc.arg(conversation_id) AND target_turn = sqlc.arg(turn_id)::text AND result_json IS NULL
    AND result_proto IS NULL;

-- name: CountSuccessfulRecoveryTurn :exec
UPDATE sampler_native_recovery_totals SET successful_turns = successful_turns + 1;

-- Snapshots the live owner, active turn, pending interrupt and queued commands in one statement.
-- name: SteeringSnapshot :one
SELECT
    COALESCE(c.owner = sqlc.arg(holder)::uuid AND c.generation = sqlc.arg(generation)::integer AND c.lease_until > clock_timestamp(), FALSE)::bool AS owner_active,
    (s.id IS NOT NULL)::bool AS session_exists,
    head.payloads::bytea[] AS payloads
FROM sampler_conversation c
LEFT JOIN sampler_session s ON s.conversation_id = c.id AND s.id = sqlc.arg(session_id)::text
LEFT JOIN LATERAL (
    SELECT array_agg(queued.payload ORDER BY queued.admission) AS payloads FROM sampler_command queued
    WHERE s.active_turn IS NOT NULL AND s.active_command = s.active_turn
        AND queued.session_id = s.id
        AND queued.outcome = sqlc.arg(accepted_outcome)::integer
        AND queued.id <> s.active_command
        AND NOT EXISTS (
            SELECT 1 FROM sampler_interrupt pending_interrupt
            WHERE pending_interrupt.conversation_id = c.id AND pending_interrupt.generation = c.generation
                AND pending_interrupt.target_turn = s.active_turn AND pending_interrupt.result_json IS NULL
                AND pending_interrupt.result_proto IS NULL
        )
) head ON TRUE
WHERE c.id = sqlc.arg(conversation_id);

-- name: FirstUnresolvedIntent :one
SELECT id, effect_kind FROM sampler_intent WHERE conversation_id = sqlc.arg(conversation_id) AND result_json IS NULL AND result_proto IS NULL ORDER BY id LIMIT 1;

-- name: FirstLiveCell :one
SELECT id FROM sampler_cell WHERE conversation_id = sqlc.arg(conversation_id) AND status = 'live' ORDER BY id LIMIT 1;

-- name: FirstLiveProcess :one
SELECT id FROM sampler_process
WHERE conversation_id = sqlc.arg(conversation_id) AND status NOT IN ('exited', 'exited_unread', 'abandoned') ORDER BY id LIMIT 1;

-- name: CommandRecord :one
SELECT payload, admission, admission_origin_source_id, admission_event_at_seconds, admission_event_at_nanos, outcome, failure_reason
FROM sampler_command WHERE session_id = sqlc.arg(session_id) AND id = sqlc.arg(command_id);

-- name: InsertCommand :exec
INSERT INTO sampler_command (session_id, id, payload, admission, admission_origin_source_id, admission_event_at_seconds,
    admission_event_at_nanos, outcome, failure_reason)
VALUES (sqlc.arg(session_id), sqlc.arg(command_id), sqlc.arg(payload), sqlc.arg(admission), sqlc.arg(origin_source_id),
    sqlc.arg(event_at_seconds), sqlc.arg(event_at_nanos), sqlc.arg(outcome), NULL);
