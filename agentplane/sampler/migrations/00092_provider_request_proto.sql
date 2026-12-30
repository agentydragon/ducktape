-- +goose Up
-- A recipe stores a binary agentplane.sampler.internal.intentrecord.ProviderRequest. A sampling or compaction intent
-- begun without a provider request stores a NoProviderRequest as its own request. Rows recorded before this
-- migration keep their JSON. The JSON overloads of both functions stay for replicas of the previous release during
-- a roll; the migration that drops request_json drops them.
ALTER TABLE sampler_request_recipe
    ADD COLUMN request_proto bytea,
    ALTER COLUMN request_json DROP NOT NULL,
    ADD CONSTRAINT sampler_request_recipe_one_request_check CHECK ((request_json IS NULL) <> (request_proto IS NULL));

-- +goose StatementBegin
-- Requests are marshalled deterministically, so an identical request has the same bytes; one that does not only
-- records another recipe.
CREATE FUNCTION sampler_matching_provider_recipe(predecessor uuid, input bytea, context text, profile text, source_context text, projection text, prefix text[], suffix text[]) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
    SELECT r.recipe_id
    FROM sampler_provider_attempt a JOIN sampler_request_recipe r USING (step_id, recipe_id)
    WHERE a.intent_id = predecessor AND a.retry_suppression IS DISTINCT FROM 'host_loss'
      AND ROW(r.request_proto, r.context_id, r.profile_id, r.source_context_id, r.projection_key,
          r.prefix_ids, r.suffix_ids) IS NOT DISTINCT FROM
          ROW(input, context, profile, source_context, projection, prefix, suffix)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sampler_begin_provider_attempt(intent uuid, conversation uuid, generation integer, kind text, input bytea, step uuid, attempt smallint, budget smallint, lease_seconds double precision, predecessor uuid, command character varying, context text, profile text, source_context text, projection text, prefix text[], suffix text[], route_api text, route_connection text, route_model text, route_url text) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    recipe uuid;
BEGIN
    INSERT INTO sampler_intent (id, conversation_id, generation, effect_kind, request_proto)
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
            step_id, recipe_id, request_proto, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids,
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
