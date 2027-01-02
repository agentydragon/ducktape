-- Recovery frontier and due retry share the CurrentProviderAttempt projection.

-- name: CurrentProviderAttempt :one
SELECT a.intent_id, a.step_id, COALESCE(a.predecessor_id::text, '')::text AS predecessor_id,
    COALESCE(step.command_id, '')::text AS command_id, step.kind, a.attempt_no, step.budget, i.generation,
    (a.lease_until <= clock_timestamp())::bool AS expired, COALESCE(a.failure_class, '')::text AS failure_class,
    COALESCE(a.retry_suppression, '')::text AS retry_suppression,
    (COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before IS NOT NULL AND a.attempt_no < step.budget)::bool AS retryable,
    COALESCE(COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before <= clock_timestamp() AND a.attempt_no < step.budget,
        FALSE)::bool AS ready,
    GREATEST(COALESCE(EXTRACT(EPOCH FROM (a.retry_not_before - clock_timestamp())), 0), 0)::double precision AS retry_in_seconds,
    COALESCE(a.recipe_id::text, '')::text AS recipe_id, i.result_proto
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND step.conversation_id = sqlc.arg(conversation_id) AND i.result_proto IS NULL
    AND step.kind = sqlc.arg(kind);

-- name: ProviderRecoveryFrontier :one
SELECT a.intent_id, a.step_id, COALESCE(a.predecessor_id::text, '')::text AS predecessor_id,
    COALESCE(step.command_id, '')::text AS command_id, step.kind, a.attempt_no, step.budget, i.generation,
    (a.lease_until <= clock_timestamp())::bool AS expired, COALESCE(a.failure_class, '')::text AS failure_class,
    COALESCE(a.retry_suppression, '')::text AS retry_suppression,
    (COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before IS NOT NULL AND a.attempt_no < step.budget)::bool AS retryable,
    COALESCE(COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before <= clock_timestamp() AND a.attempt_no < step.budget,
        FALSE)::bool AS ready,
    GREATEST(COALESCE(EXTRACT(EPOCH FROM (a.retry_not_before - clock_timestamp())), 0), 0)::double precision AS retry_in_seconds,
    COALESCE(a.recipe_id::text, '')::text AS recipe_id, i.result_proto
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE step.conversation_id = sqlc.arg(conversation_id) AND step.command_id = sqlc.arg(command_id)::text
    AND a.result_status = 'abandoned'
    AND (a.failure_class IS NOT NULL OR a.retry_suppression = 'host_loss')
    AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
    AND NOT EXISTS (SELECT 1 FROM sampler_interrupt pi
        WHERE pi.conversation_id = sqlc.arg(conversation_id) AND pi.generation = sqlc.arg(generation) AND pi.result_proto IS NULL)
    AND EXISTS (SELECT 1 FROM sampler_command cmd
        WHERE cmd.session_id = sqlc.arg(session_id) AND cmd.id = sqlc.arg(command_id)::text AND cmd.outcome = sqlc.arg(accepted_outcome))
ORDER BY i.id LIMIT 1;

-- A transient attempt's successor may start once its retry is due.
-- name: LockDueProviderRetry :one
SELECT a.intent_id, a.step_id, COALESCE(a.predecessor_id::text, '')::text AS predecessor_id,
    COALESCE(step.command_id, '')::text AS command_id, step.kind, a.attempt_no, step.budget, i.generation,
    (a.lease_until <= clock_timestamp())::bool AS expired, COALESCE(a.failure_class, '')::text AS failure_class,
    COALESCE(a.retry_suppression, '')::text AS retry_suppression,
    (COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before IS NOT NULL AND a.attempt_no < step.budget)::bool AS retryable,
    COALESCE(COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before <= clock_timestamp() AND a.attempt_no < step.budget,
        FALSE)::bool AS ready,
    GREATEST(COALESCE(EXTRACT(EPOCH FROM (a.retry_not_before - clock_timestamp())), 0), 0)::double precision AS retry_in_seconds,
    COALESCE(a.recipe_id::text, '')::text AS recipe_id, i.result_proto
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND step.conversation_id = sqlc.arg(conversation_id) AND a.result_status = 'abandoned'
    AND COALESCE(a.failure_class, '') = 'transient' AND a.retry_not_before <= clock_timestamp() AND a.attempt_no < step.budget
    AND step.command_id = sqlc.arg(command_id)::text
    AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
FOR UPDATE OF i;

-- name: LockHostLossPredecessor :one
SELECT a.intent_id, a.step_id, a.attempt_no, step.budget, COALESCE(a.failure_class, '')::text AS failure_class
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND step.conversation_id = sqlc.arg(conversation_id) AND step.kind = sqlc.arg(kind)
    AND a.result_status = 'abandoned' AND a.retry_suppression = 'host_loss'
    AND step.command_id = sqlc.arg(command_id)::text
    AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
FOR UPDATE OF i;

-- name: BeginProviderAttempt :exec
SELECT sampler_begin_provider_attempt(
    sqlc.arg(intent_id)::uuid, sqlc.arg(conversation_id)::uuid, sqlc.arg(generation)::integer, sqlc.arg(kind)::text,
    sqlc.arg(input)::bytea, sqlc.arg(step_id)::uuid, sqlc.arg(attempt)::smallint, sqlc.arg(budget)::smallint,
    sqlc.arg(lease_seconds)::double precision, sqlc.narg(predecessor)::text::uuid, sqlc.narg(command_id)::text,
    sqlc.narg(context_id)::text, sqlc.narg(profile_id)::text, sqlc.narg(source_context_id)::text, sqlc.narg(projection_key)::text,
    sqlc.narg(prefix_ids)::text[], sqlc.narg(suffix_ids)::text[], sqlc.narg(route_api)::text, sqlc.narg(route_connection)::text,
    sqlc.narg(route_model)::text, sqlc.narg(route_url)::text, sqlc.narg(retry_context_id)::text,
    sqlc.narg(retry_pending_effort)::text, sqlc.arg(reuse_recipe)::boolean
);

-- name: ProviderRecipe :one
SELECT request_proto, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids, api, connection,
    provider_model, url, retry_context_id, retry_pending_effort
FROM sampler_request_recipe WHERE step_id = sqlc.arg(step_id) AND recipe_id = sqlc.arg(recipe_id);

-- name: LockProviderAttemptLease :one
SELECT a.lease_until FROM sampler_provider_attempt a JOIN sampler_intent i ON i.id = a.intent_id
WHERE i.id = sqlc.arg(intent_id) AND i.result_proto IS NULL FOR UPDATE OF i;

-- The lease is compared after its lock is held.
-- name: LeaseLive :one
SELECT (sqlc.arg(lease_until)::timestamptz > clock_timestamp())::bool;

-- name: SettleProviderIntent :execrows
WITH settled AS (
    UPDATE sampler_intent SET result_proto = sqlc.arg(result)::bytea
    WHERE id = sqlc.arg(intent_id) AND (sqlc.arg(overwrite)::boolean OR result_proto IS NULL) RETURNING id
)
UPDATE sampler_provider_attempt a
SET result_status = sqlc.narg(result_status), has_result_status = sqlc.arg(has_result_status)::bool,
    failure_class = sqlc.narg(failure_class), retry_suppression = sqlc.narg(retry_suppression),
    has_retry_suppression = sqlc.arg(has_retry_suppression)::bool,
    capacity_retry_until = sqlc.narg(capacity_retry_until)::timestamptz
FROM settled WHERE a.intent_id = settled.id;

-- name: LockProviderSessionState :one
-- NO KEY UPDATE, as in LockSession.
SELECT conversation_id, active_command, active_turn, blocked FROM sampler_session WHERE id = sqlc.arg(session_id) FOR NO KEY UPDATE;

-- name: ProviderAdvanceFlags :one
SELECT
    EXISTS (SELECT 1 FROM sampler_cell c WHERE c.conversation_id = sqlc.arg(conversation_id) AND c.status = 'live') AS live_cells_present,
    EXISTS (SELECT 1 FROM sampler_cell c
        WHERE c.conversation_id = sqlc.arg(conversation_id) AND c.status = 'live' AND c.generation <> sqlc.arg(generation)) AS live_cell_generation_mismatch,
    EXISTS (SELECT 1 FROM sampler_notification n WHERE n.conversation_id = sqlc.arg(conversation_id)) AS notifications_queued,
    EXISTS (SELECT 1 FROM sampler_command cmd
        WHERE cmd.session_id = sqlc.arg(session_id) AND cmd.id IS DISTINCT FROM sqlc.narg(active_command)::text
            AND cmd.outcome = sqlc.arg(accepted_outcome)) AS commands_queued;

-- name: ProviderCall :one
SELECT step_id, attempt_no FROM sampler_provider_attempt WHERE intent_id = sqlc.arg(intent_id);

-- A steered step gives its immediate successor an uncuttable request, including retries of that successor.
-- name: ProviderSteeringReplacement :one
SELECT COALESCE((
    SELECT older.result_status = 'steered'
    FROM sampler_provider_attempt older
    JOIN sampler_model_step prior ON prior.step_id = older.step_id
    WHERE older.conversation_id = current_attempt.conversation_id
        AND prior.command_id = step.command_id AND prior.kind = 'sampling'
        AND older.step_id <> step.step_id AND older.request_position < current_attempt.request_position
    ORDER BY older.request_position DESC LIMIT 1
), FALSE)::bool
FROM sampler_provider_attempt current_attempt
JOIN sampler_model_step step ON step.step_id = current_attempt.step_id
WHERE current_attempt.intent_id = sqlc.arg(intent_id);

-- name: LockAbandonableProviderAttempt :one
SELECT a.step_id, a.attempt_no, step.budget, step.command_id, step.kind, COALESCE(a.recipe_id::text, '')::text AS recipe_id
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND i.result_proto IS NULL FOR UPDATE OF i;

-- Pin one deadline for all transient failures of a step across replica changes.
-- name: CapacityRetryDeadline :one
SELECT COALESCE(
    (SELECT pa.capacity_retry_until FROM sampler_provider_attempt pa
     WHERE pa.step_id = sqlc.arg(step_id) AND pa.capacity_retry_until IS NOT NULL ORDER BY pa.attempt_no LIMIT 1),
    statement_timestamp() + make_interval(secs => sqlc.arg(window_seconds)::double precision))::timestamptz AS deadline,
    statement_timestamp()::timestamptz AS now;

-- name: SetStepBudget :exec
UPDATE sampler_model_step SET budget = sqlc.arg(budget) WHERE step_id = sqlc.arg(step_id);

-- name: ScheduleProviderRetry :exec
UPDATE sampler_provider_attempt SET retry_not_before = clock_timestamp() + make_interval(secs => sqlc.arg(delay_seconds)::double precision)
WHERE intent_id = sqlc.arg(intent_id);

-- name: ClearProviderRetry :exec
UPDATE sampler_provider_attempt SET retry_not_before = NULL WHERE intent_id = sqlc.arg(intent_id);

-- name: ProviderFinishState :one
SELECT step.kind, i.generation, (i.result_proto IS NULL)::bool AS unresolved, COALESCE(a.result_status, '')::text AS result_status,
    COALESCE(a.has_result_status, FALSE)::bool AS has_result_status
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND step.conversation_id = sqlc.arg(conversation_id);

-- name: LockAbandonedProviderFrontier :one
SELECT step.kind, a.result_status, COALESCE(a.failure_class, '')::text AS failure_class,
    COALESCE(a.retry_suppression, '')::text AS retry_suppression, a.attempt_no, step.budget, step.command_id
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE i.id = sqlc.arg(intent_id) AND step.conversation_id = sqlc.arg(conversation_id) AND a.result_status = 'abandoned'
    AND NOT EXISTS (SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id = a.intent_id)
FOR UPDATE OF i;

-- name: SessionExists :one
SELECT EXISTS (SELECT 1 FROM sampler_session WHERE id = sqlc.arg(session_id));

-- Rendering can take time for long contexts. Check the attempt and owner again from the current committed
-- state before returning the bytes for dispatch.
-- name: ProviderRequestReady :one
SELECT EXISTS (
    SELECT 1 FROM sampler_conversation c
    JOIN sampler_intent i ON i.conversation_id = c.id AND i.generation = c.generation
    JOIN sampler_provider_attempt a ON a.intent_id = i.id
    WHERE c.id = sqlc.arg(conversation_id) AND c.owner = sqlc.arg(holder)::uuid AND c.generation = sqlc.arg(generation)
        AND c.lease_until > clock_timestamp()
        AND c.pending_intent_id = i.id AND c.pending_intent_kind = i.effect_kind
        AND i.id = sqlc.arg(intent_id) AND i.result_proto IS NULL AND a.lease_until > clock_timestamp()
);

-- Authorization is rooted in Session ownership; content hashes are never public read handles.
-- name: OwnedProviderRequest :one
SELECT step.kind, r.step_id, r.recipe_id
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_request_recipe r ON (r.step_id, r.recipe_id) = (a.step_id, a.recipe_id)
JOIN sampler_model_step step ON step.step_id = a.step_id
JOIN sampler_session s ON s.conversation_id = step.conversation_id
WHERE s.id = sqlc.arg(session_id) AND s.service_spiffe_id = sqlc.arg(owner_key)::text
    AND a.intent_id = sqlc.arg(intent_id);

-- name: PreviousProjection :one
SELECT r.source_context_id, r.context_id
FROM sampler_provider_attempt a
JOIN sampler_request_recipe r ON r.step_id = a.step_id AND r.recipe_id = a.recipe_id
WHERE a.conversation_id = sqlc.arg(conversation_id) AND a.request_position IS NOT NULL
    AND r.projection_key = sqlc.arg(projection_key)::text AND r.source_context_id IS NOT NULL
ORDER BY a.request_position DESC LIMIT 1;

-- name: PreviousRequest :one
SELECT r.profile_id, r.context_id, r.prefix_ids
FROM sampler_provider_attempt a
JOIN sampler_request_recipe r ON r.step_id = a.step_id AND r.recipe_id = a.recipe_id
JOIN sampler_model_step step ON step.step_id = a.step_id
WHERE a.conversation_id = sqlc.arg(conversation_id) AND a.request_position IS NOT NULL
    AND (sqlc.arg(kind)::text = '' OR step.kind = sqlc.arg(kind)::text)
ORDER BY a.request_position DESC LIMIT 1;

-- name: ProviderRoutes :many
-- Every route the conversation's recipes recorded, including retired routes.
SELECT DISTINCT r.api, r.connection, r.provider_model, r.url, r.projection_key
FROM sampler_model_step step
JOIN sampler_request_recipe r ON r.step_id = step.step_id
WHERE step.conversation_id = sqlc.arg(conversation_id);

-- name: RenewProviderEvidenceLease :one
-- checked counts completed UPDATE rows before locked_session takes its row lock (NO KEY UPDATE, as in LockSession).
WITH live AS MATERIALIZED (
    SELECT i.id, a.lease_until,
        CASE WHEN sqlc.arg(semantic_progress)::boolean THEN to_timestamp(
            ceil(extract(epoch FROM (statement_timestamp() + make_interval(secs => sqlc.arg(progress_lease_seconds)::float8)))
                / sqlc.arg(coalescing_seconds)::float8::numeric) * sqlc.arg(coalescing_seconds)::float8::numeric
        ) ELSE a.lease_until END AS deadline
    FROM sampler_provider_attempt a JOIN sampler_intent i ON i.id = a.intent_id
    WHERE i.id = sqlc.arg(intent_id) AND i.conversation_id = sqlc.arg(conversation_id) AND i.generation = sqlc.arg(generation)
        AND i.result_proto IS NULL AND i.effect_kind = sqlc.arg(effect_kind)::text
        AND a.lease_until > clock_timestamp()
), renewed AS (
    UPDATE sampler_provider_attempt a SET lease_until = live.deadline
    FROM live WHERE a.intent_id = live.id AND live.lease_until <> live.deadline
    RETURNING a.intent_id
), checked AS MATERIALIZED (
    SELECT EXISTS (SELECT 1 FROM live) AS attempt_live, (SELECT count(*) FROM renewed) AS renewals
), locked_session AS MATERIALIZED (
    SELECT s.id, s.source_id, s.cursor, s.active_turn
    FROM sampler_session s CROSS JOIN checked
    WHERE s.conversation_id = sqlc.arg(conversation_id) AND checked.attempt_live
    FOR NO KEY UPDATE OF s
)
SELECT checked.attempt_live, checked.renewals, locked_session.id AS session_id, locked_session.source_id,
    locked_session.cursor, locked_session.active_turn
FROM checked LEFT JOIN locked_session ON TRUE;
