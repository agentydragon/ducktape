-- +goose Up
-- The 0059 writer and reader
-- grant must be live before deploying this migration. The 0059 binary is the rollback floor.
SET LOCAL lock_timeout = '250ms';
-- Validate with a lock compatible with application writes before fencing the writer.
ALTER TABLE sampler_intent VALIDATE CONSTRAINT sampler_intent_effect_input_check;

-- Compare a committed snapshot before briefly fencing the 0059 writer.
CREATE TEMP TABLE sampler_request_cutover_position ON COMMIT DROP AS
SELECT max(m.position) AS position, bool_or(
    ROW(m.conversation_id, m.position, m.context_id, m.profile_id, m.source_context_id,
        m.projection_key, m.prefix_ids, m.suffix_ids) IS DISTINCT FROM
    ROW(a.conversation_id, a.request_position, r.context_id, r.profile_id, r.source_context_id,
        r.projection_key, r.prefix_ids, r.suffix_ids)
) AS metadata_differs
FROM sampler_model_request m
LEFT JOIN sampler_provider_attempt a ON a.intent_id = m.id
LEFT JOIN sampler_request_recipe r ON (r.step_id, r.recipe_id) = (a.step_id, a.recipe_id);

-- +goose StatementBegin
DO $$
BEGIN
    IF (SELECT metadata_differs FROM sampler_request_cutover_position) THEN
        RAISE EXCEPTION 'sampler request metadata differs from its frozen recipe; repair before retiring sampler_model_request';
    END IF;
END $$;
-- +goose StatementEnd

-- 0059 writers hold the shared lock in the intent transaction. Take it before changing the
-- writer entry point so no transaction can still use the old function body after the drop.
SELECT pg_advisory_xact_lock(7241822);
LOCK TABLE sampler_model_request IN ACCESS EXCLUSIVE MODE;

CREATE SEQUENCE sampler_provider_request_position_seq;
SELECT setval(
    'sampler_provider_request_position_seq',
    GREATEST(s.last_value, p.position),
    s.is_called OR p.position IS NOT NULL
)
FROM sampler_model_request_position_seq s CROSS JOIN sampler_request_cutover_position p;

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
    INSERT INTO sampler_intent (
        id, conversation_id, generation, effect_kind, request_json, provider_step_id, provider_attempt_no,
        provider_attempt_budget, provider_attempt_lease_until, previous_provider_intent_id, provider_command_id
    ) VALUES (
        intent, conversation, generation, kind,
        CASE WHEN profile IS NULL THEN input END,
        step, attempt, budget, clock_timestamp()+make_interval(secs=>lease_seconds), predecessor, command
    );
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

DROP TABLE sampler_model_request;
DROP FUNCTION sampler_attach_provider_recipe();

-- All supported writers now insert into sampler_tool_call directly.
DROP VIEW sampler_archived_call;
