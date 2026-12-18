-- +goose Up
-- Model-change admission compares every recorded route. Store it in typed columns so the
-- reader need not decode request JSON. The 0063 entry point stays for 0064 writers and
-- rollback; its recipes leave the route NULL until 0065 is the rollback floor.
SET LOCAL lock_timeout = '250ms';
ALTER TABLE sampler_request_recipe
    ADD COLUMN api text,
    ADD COLUMN connection text,
    ADD COLUMN provider_model text,
    ADD COLUMN url text;

-- +goose StatementBegin
CREATE FUNCTION sampler_begin_provider_attempt(
    intent uuid, conversation uuid, generation integer, kind text, input json,
    step uuid, attempt smallint, budget smallint, lease_seconds double precision,
    predecessor uuid, command varchar, context text, profile text, source_context text,
    projection text, prefix text[], suffix text[],
    route_api text, route_connection text, route_model text, route_url text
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
            step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids,
            api, connection, provider_model, url
        ) VALUES (
            step, recipe, input, context, profile, source_context, projection, prefix, suffix,
            route_api, route_connection, route_model, route_url
        );
    END IF;
    UPDATE sampler_provider_attempt SET recipe_id = recipe, request_position = nextval('sampler_provider_request_position_seq')
    WHERE intent_id = intent;
END $$;
-- +goose StatementEnd
