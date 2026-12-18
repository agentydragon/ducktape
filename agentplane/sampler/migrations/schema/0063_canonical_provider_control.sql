-- +goose Up
-- Rollback floor: 0062 on every writer. The projection and retry triggers keep
-- the columns in sync until the DDL fence. Do the scans before taking that fence.
SET LOCAL lock_timeout = '250ms';

-- Only superseded attempts need a historical budget. The frontier always reads
-- the step. New retries already capture the predecessor budget as of 0062.
UPDATE sampler_provider_attempt a SET budget_at_retry = i.provider_attempt_budget
FROM sampler_intent i JOIN sampler_provider_attempt successor ON successor.predecessor_id = i.id
WHERE a.intent_id = i.id AND a.budget_at_retry IS NULL;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM sampler_intent WHERE provider_step_id IS NULL AND
            num_nonnulls(provider_result_status, provider_has_result_status, provider_failure_class,
                provider_retry_suppression, provider_has_retry_suppression, provider_capacity_retry_until) > 0
    ) THEN
        RAISE EXCEPTION 'unexpected provider controls on a non-provider effect';
    END IF;
    IF EXISTS (
        SELECT FROM (SELECT * FROM sampler_intent WHERE provider_step_id IS NOT NULL) i
        FULL JOIN sampler_provider_attempt a ON a.intent_id = i.id
        LEFT JOIN sampler_model_step s ON s.step_id = a.step_id
        LEFT JOIN sampler_provider_attempt successor ON successor.predecessor_id = a.intent_id
        WHERE (successor.intent_id IS NULL) <> (a.budget_at_retry IS NULL)
            OR ROW(i.id, i.conversation_id, i.effect_kind, i.provider_command_id, i.provider_step_id,
                   i.provider_attempt_no, i.previous_provider_intent_id, i.provider_attempt_budget,
                   i.provider_attempt_lease_until, i.provider_retry_not_before, i.provider_result_status,
                   i.provider_has_result_status, i.provider_failure_class, i.provider_retry_suppression,
                   i.provider_has_retry_suppression, i.provider_capacity_retry_until)
            IS DISTINCT FROM
               ROW(a.intent_id, a.conversation_id, s.kind, s.command_id, a.step_id,
                   a.attempt_no, a.predecessor_id, COALESCE(a.budget_at_retry, s.budget),
                   a.lease_until, a.retry_not_before, a.result_status,
                   a.has_result_status, a.failure_class, a.retry_suppression,
                   a.has_retry_suppression, a.capacity_retry_until)
    ) THEN
        RAISE EXCEPTION 'provider step or attempt differs from legacy intent controls';
    END IF;
END $$;
-- +goose StatementEnd

-- A waiting 0062 writer must resolve the new admission function after commit.
SELECT pg_advisory_xact_lock(7241822);
LOCK TABLE sampler_conversation, sampler_intent, sampler_provider_attempt, sampler_model_step IN ACCESS EXCLUSIVE MODE;

-- Every supported writer now publishes the producing adoption in the same
-- transaction. Only pre-0055 writers needed the old result-based invalidation.
DROP TRIGGER sampler_clear_adoption ON sampler_conversation;
DROP FUNCTION sampler_clear_adoption();

-- Already-running 0062 replicas can still write during a rollout or rollback.
CREATE OR REPLACE VIEW sampler_attempt_writer AS
SELECT intent_id, step_id, lease_until, retry_not_before, result_status, has_result_status,
    failure_class, retry_suppression, has_retry_suppression, capacity_retry_until
FROM sampler_provider_attempt;
CREATE OR REPLACE VIEW sampler_budget_writer AS SELECT step_id, budget FROM sampler_model_step;

DROP TRIGGER sampler_capture_retry_budget ON sampler_provider_attempt;
DROP FUNCTION sampler_capture_retry_budget();
DROP TRIGGER sampler_insert_provider_attempt ON sampler_intent;
DROP TRIGGER sampler_update_provider_attempt ON sampler_intent;
DROP FUNCTION sampler_project_provider_attempt();

ALTER TABLE sampler_intent
    DROP COLUMN provider_step_id,
    DROP COLUMN provider_attempt_no,
    DROP COLUMN provider_attempt_budget,
    DROP COLUMN provider_attempt_lease_until,
    DROP COLUMN provider_retry_not_before,
    DROP COLUMN previous_provider_intent_id,
    DROP COLUMN provider_command_id,
    DROP COLUMN provider_result_status,
    DROP COLUMN provider_has_result_status,
    DROP COLUMN provider_failure_class,
    DROP COLUMN provider_retry_suppression,
    DROP COLUMN provider_has_retry_suppression,
    DROP COLUMN provider_capacity_retry_until;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_begin_provider_attempt(
    intent uuid, conversation uuid, generation integer, kind text, input json,
    step uuid, attempt smallint, budget smallint, lease_seconds double precision,
    predecessor uuid, command varchar, context text, profile text, source_context text,
    projection text, prefix text[], suffix text[]
) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    recipe uuid;
BEGIN
    INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_json)
    VALUES (intent, conversation, generation, kind, CASE WHEN profile IS NULL THEN input END);
    IF attempt = 1 THEN
        INSERT INTO sampler_model_step (step_id, conversation_id, command_id, kind, budget)
        VALUES (step, conversation, command, kind, budget);
    ELSE
        UPDATE sampler_provider_attempt a SET budget_at_retry = s.budget
        FROM sampler_model_step s
        WHERE s.step_id = step AND a.step_id = step AND a.intent_id = predecessor
            AND a.attempt_no = attempt - 1 AND a.budget_at_retry IS NULL
            AND s.command_id IS NOT DISTINCT FROM command AND s.kind = sampler_begin_provider_attempt.kind
            AND s.budget = sampler_begin_provider_attempt.budget AND s.budget >= attempt;
        IF NOT FOUND THEN
            RAISE check_violation USING MESSAGE = 'invalid provider retry frontier or budget';
        END IF;
    END IF;
    INSERT INTO sampler_provider_attempt (intent_id, step_id, conversation_id, attempt_no, predecessor_id, lease_until)
    VALUES (intent, step, conversation, attempt, predecessor, clock_timestamp()+make_interval(secs=>lease_seconds));
    IF profile IS NULL THEN
        RETURN;
    END IF;

    recipe := sampler_matching_provider_recipe(predecessor, input, context, profile, source_context, projection, prefix, suffix);
    IF recipe IS NULL THEN
        recipe := intent;
        INSERT INTO sampler_request_recipe (
            step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
        ) VALUES (step, recipe, input, context, profile, source_context, projection, prefix, suffix);
    END IF;
    UPDATE sampler_provider_attempt SET recipe_id = recipe, request_position = nextval('sampler_provider_request_position_seq')
    WHERE intent_id = intent;
END $$;
-- +goose StatementEnd

-- Preserve the provider-only intent invariant even for unfrozen attempts.
-- +goose StatementBegin
CREATE FUNCTION sampler_require_provider_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target uuid;
BEGIN
    IF TG_TABLE_NAME = 'sampler_intent' THEN
        target := NEW.id;
    ELSE
        target := OLD.intent_id;
    END IF;
    IF EXISTS (
        SELECT FROM sampler_intent i
        LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
        LEFT JOIN sampler_model_step s USING (step_id)
        WHERE i.id = target AND (i.effect_kind IN ('sampling', 'compaction') OR a.intent_id IS NOT NULL)
            AND ROW(i.conversation_id, i.effect_kind) IS DISTINCT FROM ROW(a.conversation_id, s.kind)
    ) THEN
        RAISE check_violation USING MESSAGE = 'provider effect requires a matching provider attempt';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER sampler_intent_requires_attempt
    AFTER INSERT ON sampler_intent DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (NEW.effect_kind IN ('sampling', 'compaction'))
    EXECUTE FUNCTION sampler_require_provider_attempt();
CREATE CONSTRAINT TRIGGER sampler_effect_kind_matches_attempt
    AFTER UPDATE OF id, conversation_id, effect_kind ON sampler_intent DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION sampler_require_provider_attempt();
CREATE CONSTRAINT TRIGGER sampler_attempt_detached
    AFTER DELETE OR UPDATE OF intent_id ON sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION sampler_require_provider_attempt();

-- The old per-intent constraint also rejected attempts beyond the step budget.
-- Check both directions when admission and grants have separate write targets.
-- +goose StatementBegin
CREATE FUNCTION sampler_check_attempt_budget() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'sampler_model_step' THEN
        IF EXISTS (SELECT FROM sampler_provider_attempt WHERE step_id = NEW.step_id AND attempt_no > NEW.budget) THEN
            RAISE check_violation USING MESSAGE = 'provider budget below an existing attempt';
        END IF;
    ELSIF NOT EXISTS (
        SELECT FROM sampler_model_step s JOIN sampler_intent i ON i.id = NEW.intent_id
        WHERE s.step_id = NEW.step_id AND s.kind = i.effect_kind AND i.conversation_id = NEW.conversation_id
            AND s.budget >= NEW.attempt_no
    ) THEN
        RAISE check_violation USING MESSAGE = 'invalid provider effect or attempt beyond its step budget';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sampler_step_budget_floor
    BEFORE UPDATE OF budget ON sampler_model_step FOR EACH ROW EXECUTE FUNCTION sampler_check_attempt_budget();
CREATE TRIGGER sampler_check_attempt_step
    BEFORE INSERT OR UPDATE OF step_id, intent_id, conversation_id, attempt_no ON sampler_provider_attempt
    FOR EACH ROW EXECUTE FUNCTION sampler_check_attempt_budget();
