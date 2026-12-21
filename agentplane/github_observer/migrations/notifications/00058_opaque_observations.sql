-- +goose Up
SET LOCAL lock_timeout = '250ms';
-- New readers prefer the opaque document. Existing typed projections and
-- older readers still use the compatibility copy until those readers drain.
ALTER TABLE github_delivery ADD COLUMN fact_json json;
ALTER TABLE github_commit_event ADD COLUMN payload_json json;
ALTER TABLE github_commit_current ADD COLUMN payload_json json, ADD COLUMN check_name_bytes bytea;
ALTER TABLE github_commit_subscription_snapshot ADD COLUMN payload_json json;
ALTER TABLE github_pr_state_current ADD COLUMN payload_json json;
ALTER TABLE github_pr_state_event ADD COLUMN payload_json json;
ALTER TABLE github_pr_state_subscription_snapshot ADD COLUMN payload_json json;
ALTER TABLE github_mergeability_event ADD COLUMN payload_json json;

-- A pre-rollout replica can supersede a current observation but only writes
-- payload. Immutable events and snapshots never need this invalidation.
-- +goose StatementBegin
CREATE FUNCTION invalidate_legacy_observation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.payload_json := NULL;
    IF TG_TABLE_NAME = 'github_commit_current' THEN
        NEW.check_name_bytes := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER invalidate_commit_observation BEFORE UPDATE OF payload ON github_commit_current
    FOR EACH ROW WHEN (NEW.payload_json::text IS NOT DISTINCT FROM OLD.payload_json::text
        AND NEW.payload IS DISTINCT FROM OLD.payload)
    EXECUTE FUNCTION invalidate_legacy_observation();
CREATE TRIGGER invalidate_pr_observation BEFORE UPDATE OF payload ON github_pr_state_current
    FOR EACH ROW WHEN (NEW.payload_json::text IS NOT DISTINCT FROM OLD.payload_json::text
        AND NEW.payload IS DISTINCT FROM OLD.payload)
    EXECUTE FUNCTION invalidate_legacy_observation();

-- Existing indexes, generated columns and old servers need a jsonb-compatible
-- projection during the overlap. Preserve ordinary escapes (including literal
-- backslashes) and paired surrogates. Only the compatibility copy is lossy.
-- +goose StatementBegin
CREATE FUNCTION github_legacy_projection(document json) RETURNS jsonb
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE WHEN document::text LIKE '%\u%' ESCAPE '' THEN
        regexp_replace(document::text,
            '(?i)(\\\\|\\ud[89ab][0-9a-f]{2}\\ud[cdef][0-9a-f]{2})|\\u(0000|d[89a-f][0-9a-f]{2})',
            '\1', 'g')::jsonb
        ELSE document::jsonb END
$$;
-- +goose StatementEnd
