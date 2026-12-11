-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Readers now use raw payloads and typed control. Keep the old writers' columns
-- in sync during the roll so the prior binary can continue serving and restart.
DROP TRIGGER IF EXISTS sampler_mirror_effect_control ON sampler_intent;
CREATE TRIGGER sampler_mirror_effect_control
    BEFORE INSERT OR UPDATE OF request, result ON sampler_intent
    FOR EACH ROW WHEN (NEW.request IS NOT NULL)
    EXECUTE FUNCTION sampler_mirror_effect_control();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_mirror_raw_intent() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    control jsonb;
    changed_payload boolean;
BEGIN
    IF TG_OP = 'INSERT' THEN
        -- Only the previous writer provides the legacy request column.
        IF NEW.request IS NOT NULL THEN
            RETURN NEW;
        END IF;
        NEW.request := sampler_effect_compat(NEW.request_json, jsonb_build_object('kind', NEW.effect_kind));
        changed_payload := NEW.result_json IS NOT NULL;
    ELSE
        -- The previous writer uses both result columns; its typed projection
        -- is already current. A new writer only changes raw result or control.
        IF NEW.result IS DISTINCT FROM OLD.result THEN
            RETURN NEW;
        END IF;
        changed_payload := NEW.result_json::text IS DISTINCT FROM OLD.result_json::text;
    END IF;

    IF changed_payload THEN
        control := jsonb_strip_nulls(jsonb_build_object(
            'failure_class', NEW.provider_failure_class,
            'provider_retry_suppressed', NEW.provider_retry_suppression,
            'capacity_retry_until', NEW.provider_capacity_retry_until
        ));
        IF NEW.provider_has_result_status THEN
            control := control || jsonb_build_object('status', NEW.provider_result_status);
        END IF;
        NEW.result := sampler_effect_compat(NEW.result_json, control);
    ELSIF TG_OP = 'UPDATE' THEN
        IF NEW.provider_retry_suppression IS DISTINCT FROM OLD.provider_retry_suppression
            AND NEW.provider_retry_suppression IS NOT NULL THEN
            NEW.result := jsonb_set(NEW.result, '{provider_retry_suppressed}',
                to_jsonb(NEW.provider_retry_suppression), TRUE);
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS sampler_mirror_raw_intent ON sampler_intent;
CREATE TRIGGER sampler_mirror_raw_intent
    BEFORE INSERT OR UPDATE OF result_json, provider_retry_suppression ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_raw_intent();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_mirror_raw_interrupt() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.result IS NOT DISTINCT FROM OLD.result THEN
        NEW.result := sampler_effect_compat(NEW.result_json, '{}'::jsonb);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS sampler_mirror_raw_interrupt ON sampler_interrupt;
CREATE TRIGGER sampler_mirror_raw_interrupt
    BEFORE UPDATE OF result_json ON sampler_interrupt
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_raw_interrupt();

-- This interface stays available to the serving binary after the drop so it
-- can serve as the first compatible rollback image.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_effect_backfill_ready() RETURNS boolean
LANGUAGE SQL STABLE AS $$
    SELECT NOT EXISTS (
        SELECT 1 FROM sampler_intent
        WHERE effect_kind IS NULL OR request_json IS NULL
           OR (result IS NULL) <> (result_json IS NULL)
    ) AND NOT EXISTS (
        SELECT 1 FROM sampler_interrupt WHERE (result IS NULL) <> (result_json IS NULL)
    );
$$;
-- +goose StatementEnd
