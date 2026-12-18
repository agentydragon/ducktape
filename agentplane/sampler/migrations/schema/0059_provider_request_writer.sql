-- +goose Up
-- Keep both representations available to the previous release through the writer roll.
-- The next migration switches this entry point to canonical recipe writes.
-- +goose StatementBegin
CREATE FUNCTION sampler_begin_provider_attempt(
    intent uuid, conversation uuid, generation integer, kind text, input json,
    step uuid, attempt smallint, budget smallint, lease_seconds double precision,
    predecessor uuid, command varchar, context text, profile text, source_context text,
    projection text, prefix text[], suffix text[]
) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO sampler_intent (
        id, conversation_id, generation, effect_kind, request_json, provider_step_id, provider_attempt_no,
        provider_attempt_budget, provider_attempt_lease_until, previous_provider_intent_id, provider_command_id
    ) VALUES (
        intent, conversation, generation, kind, input, step, attempt, budget,
        clock_timestamp()+make_interval(secs=>lease_seconds), predecessor, command
    );
    IF profile IS NOT NULL THEN
        INSERT INTO sampler_model_request (
            id, conversation_id, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
        ) VALUES (intent, conversation, context, profile, source_context, projection, prefix, suffix);
    END IF;
END $$;
-- +goose StatementEnd

-- An older writer may reserialize a predecessor's input. Share the recipe only when
-- the actual opaque bytes and typed references agree.
-- +goose StatementBegin
CREATE FUNCTION sampler_matching_provider_recipe(
    predecessor uuid, input json, context text, profile text, source_context text,
    projection text, prefix text[], suffix text[]
) RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT r.recipe_id
    FROM sampler_provider_attempt a JOIN sampler_request_recipe r USING (step_id, recipe_id)
    WHERE a.intent_id = predecessor AND a.retry_suppression IS DISTINCT FROM 'host_loss'
      AND ROW(r.request_json::text, r.context_id, r.profile_id, r.source_context_id, r.projection_key,
          r.prefix_ids, r.suffix_ids) IS NOT DISTINCT FROM
          ROW(input::text, context, profile, source_context, projection, prefix, suffix)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_attach_provider_recipe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    step uuid;
    predecessor uuid;
    recipe uuid;
    input json;
BEGIN
    SELECT a.step_id, a.predecessor_id, i.request_json INTO STRICT step, predecessor, input
    FROM sampler_provider_attempt a JOIN sampler_intent i ON i.id = a.intent_id
    WHERE a.intent_id = NEW.id;

    recipe := sampler_matching_provider_recipe(
        predecessor, input, NEW.context_id, NEW.profile_id, NEW.source_context_id,
        NEW.projection_key, NEW.prefix_ids, NEW.suffix_ids
    );
    IF recipe IS NULL THEN
        recipe := NEW.id;
        INSERT INTO sampler_request_recipe (
            step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
        ) VALUES (
            step, recipe, input, NEW.context_id, NEW.profile_id, NEW.source_context_id,
            NEW.projection_key, NEW.prefix_ids, NEW.suffix_ids
        );
    END IF;
    UPDATE sampler_provider_attempt SET recipe_id = recipe, request_position = NEW.position WHERE intent_id = NEW.id;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- The previous validated check required an input on every row and implies this check
-- for existing rows. Enforce the new rule on writes without a scan under the DDL lock.
SET LOCAL lock_timeout = '250ms';
ALTER TABLE sampler_intent
    DROP CONSTRAINT sampler_intent_effect_input_check,
    ADD CONSTRAINT sampler_intent_effect_input_check CHECK (
        effect_kind IS NOT NULL AND (request_json IS NOT NULL OR effect_kind IN ('sampling', 'compaction'))
    ) NOT VALID;

-- +goose StatementBegin
CREATE FUNCTION sampler_require_provider_input() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    intent uuid;
BEGIN
    IF TG_TABLE_NAME = 'sampler_intent' THEN
        intent := NEW.id;
    ELSE
        intent := OLD.intent_id;
    END IF;
    IF EXISTS (
        SELECT 1 FROM sampler_intent i
        LEFT JOIN sampler_provider_attempt a ON a.intent_id = i.id
        WHERE i.id = intent AND i.request_json IS NULL AND a.recipe_id IS NULL
    ) THEN
        RAISE check_violation USING MESSAGE = 'a sampler intent without its own input requires a frozen recipe';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER sampler_intent_input_needs_recipe
    AFTER INSERT OR UPDATE OF request_json, id ON sampler_intent DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (NEW.request_json IS NULL)
    EXECUTE FUNCTION sampler_require_provider_input();

CREATE CONSTRAINT TRIGGER sampler_input_recipe_detached
    AFTER UPDATE OF intent_id, recipe_id ON sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (
        OLD.recipe_id IS NOT NULL AND (NEW.recipe_id IS NULL OR NEW.intent_id <> OLD.intent_id)
    )
    EXECUTE FUNCTION sampler_require_provider_input();

CREATE CONSTRAINT TRIGGER sampler_input_recipe_deleted
    AFTER DELETE ON sampler_provider_attempt DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.recipe_id IS NOT NULL)
    EXECUTE FUNCTION sampler_require_provider_input();
