-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sampler_intent
    ADD COLUMN IF NOT EXISTS effect_kind text,
    ADD COLUMN IF NOT EXISTS provider_result_status text,
    ADD COLUMN IF NOT EXISTS provider_has_result_status boolean,
    ADD COLUMN IF NOT EXISTS provider_failure_class text,
    ADD COLUMN IF NOT EXISTS provider_retry_suppression text,
    ADD COLUMN IF NOT EXISTS provider_has_retry_suppression boolean,
    ADD COLUMN IF NOT EXISTS provider_capacity_retry_until timestamptz;

-- During a rolling upgrade older writers still update the legacy control
-- document. Project their writes too, particularly late retry suppression.
-- Leave existing rows for the bounded backfill, outside startup.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_mirror_effect_control() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    deadline text;
BEGIN
    NEW.effect_kind := COALESCE(NEW.request->>'kind', '');
    IF NEW.effect_kind IN ('sampling', 'compaction') THEN
        NEW.provider_result_status := NEW.result->>'status';
        NEW.provider_has_result_status := COALESCE(NEW.result ? 'status', false);
        NEW.provider_failure_class := NEW.result->>'failure_class';
        NEW.provider_retry_suppression := NEW.result->>'provider_retry_suppressed';
        NEW.provider_has_retry_suppression := COALESCE(NEW.result ? 'provider_retry_suppressed', false);
        NEW.provider_capacity_retry_until := NULL;
        -- This deadline is set by sampler-owned transient failure settlement.
        -- A provider audit may use the same key, so do not parse arbitrary dates.
        IF NEW.provider_result_status = 'abandoned' AND NEW.provider_failure_class = 'transient' THEN
            deadline := NEW.result->>'capacity_retry_until';
            IF deadline ~ '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$' THEN
                BEGIN
                    NEW.provider_capacity_retry_until := deadline::timestamptz;
                EXCEPTION WHEN invalid_datetime_format OR datetime_field_overflow THEN
                    NULL;
                END;
            END IF;
        END IF;
    ELSE
        NEW.provider_result_status := NULL;
        NEW.provider_has_result_status := NULL;
        NEW.provider_failure_class := NULL;
        NEW.provider_retry_suppression := NULL;
        NEW.provider_has_retry_suppression := NULL;
        NEW.provider_capacity_retry_until := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS sampler_mirror_effect_control ON sampler_intent;
CREATE TRIGGER sampler_mirror_effect_control
    BEFORE INSERT OR UPDATE OF request, result ON sampler_intent
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_effect_control();
