-- +goose Up
-- Executor intents store a binary agentplane.sampler.internal.executorintent.Request and Result. An intent is
-- unresolved while it has neither result. Executor intents recorded before this migration keep their JSON.
ALTER TABLE sampler_intent
    ADD COLUMN request_proto bytea,
    ADD COLUMN result_proto bytea,
    DROP CONSTRAINT sampler_intent_effect_input_check,
    ADD CONSTRAINT sampler_intent_effect_input_check CHECK (effect_kind IS NOT NULL
        AND (request_json IS NOT NULL OR request_proto IS NOT NULL OR effect_kind IN ('sampling', 'compaction'))),
    ADD CONSTRAINT sampler_intent_one_request_check CHECK (request_json IS NULL OR request_proto IS NULL),
    ADD CONSTRAINT sampler_intent_one_result_check CHECK (result_json IS NULL OR result_proto IS NULL);

DROP INDEX sampler_intent_raw_unresolved_idx;
CREATE INDEX sampler_intent_unresolved_idx ON sampler_intent (conversation_id) WHERE result_json IS NULL AND result_proto IS NULL;

DROP TRIGGER sampler_activity_intent ON sampler_intent;
CREATE TRIGGER sampler_activity_intent AFTER INSERT OR DELETE OR UPDATE OF result_json, result_proto, effect_kind ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION notify_sampler_activity();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_require_provider_input() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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
        WHERE i.id = intent AND i.request_json IS NULL AND i.request_proto IS NULL AND a.recipe_id IS NULL
    ) THEN
        RAISE check_violation USING MESSAGE = 'a sampler intent without its own input requires a frozen recipe';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

DROP TRIGGER sampler_intent_input_needs_recipe ON sampler_intent;
CREATE CONSTRAINT TRIGGER sampler_intent_input_needs_recipe AFTER INSERT OR UPDATE OF request_json, request_proto, id ON sampler_intent
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.request_json IS NULL AND NEW.request_proto IS NULL)
    EXECUTE FUNCTION sampler_require_provider_input();
