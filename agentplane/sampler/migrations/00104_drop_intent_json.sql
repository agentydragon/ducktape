-- +goose Up
-- Goose 99-101 required every intent, interrupt and recipe to hold its request and result as a proto, and the
-- release that stopped reading and writing the JSON columns serves every replica, so they go with everything
-- that names them.
DROP FUNCTION sampler_begin_provider_attempt(uuid, uuid, integer, text, json, uuid, smallint, smallint,
    double precision, uuid, character varying, text, text, text, text, text[], text[], text, text, text, text);
DROP FUNCTION sampler_matching_provider_recipe(uuid, json, text, text, text, text, text[], text[]);

DROP TRIGGER sampler_activity_intent_resolution ON sampler_intent;
CREATE TRIGGER sampler_activity_intent_resolution AFTER UPDATE OF result_proto, effect_kind ON sampler_intent
    FOR EACH ROW WHEN ((OLD.result_proto IS NULL) <> (NEW.result_proto IS NULL) OR OLD.effect_kind IS DISTINCT FROM NEW.effect_kind)
    EXECUTE FUNCTION notify_sampler_activity();

DROP TRIGGER sampler_intent_input_needs_recipe ON sampler_intent;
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
        WHERE i.id = intent AND i.request_proto IS NULL AND a.recipe_id IS NULL
    ) THEN
        RAISE check_violation USING MESSAGE = 'a sampler intent without its own input requires a frozen recipe';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER sampler_intent_input_needs_recipe AFTER INSERT OR UPDATE OF request_proto, id ON sampler_intent
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.request_proto IS NULL)
    EXECUTE FUNCTION sampler_require_provider_input();

-- Every row met the check this replaces with request_json NULL, so this one holds without a validating scan.
ALTER TABLE sampler_intent
    DROP CONSTRAINT sampler_intent_effect_input_check,
    DROP CONSTRAINT sampler_intent_one_request_check,
    DROP CONSTRAINT sampler_intent_one_result_check,
    ADD CONSTRAINT sampler_intent_effect_input_check
        CHECK (effect_kind IS NOT NULL AND (request_proto IS NOT NULL OR effect_kind IN ('sampling', 'compaction'))) NOT VALID;
DROP INDEX sampler_intent_unresolved_json_idx;
ALTER TABLE sampler_intent DROP COLUMN request_json, DROP COLUMN result_json;

ALTER TABLE sampler_interrupt DROP CONSTRAINT sampler_interrupt_one_result_check;
DROP INDEX sampler_interrupt_pending_json_idx;
ALTER TABLE sampler_interrupt DROP COLUMN result_json;

ALTER TABLE sampler_request_recipe
    DROP CONSTRAINT sampler_request_recipe_one_request_check,
    DROP COLUMN request_json,
    ALTER COLUMN request_proto SET NOT NULL;
