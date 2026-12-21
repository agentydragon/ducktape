-- +goose Up
SET LOCAL lock_timeout = '250ms';

-- Version 59 must be everywhere before this release. Its writers supply both
-- formats. Mirror the new writer's JSON into the columns still used by those
-- replicas, generated PR fields and commit projections until they are retired.
DROP TRIGGER invalidate_commit_observation ON github_commit_current;
DROP TRIGGER invalidate_pr_observation ON github_pr_state_current;
DROP FUNCTION invalidate_legacy_observation();

-- +goose StatementBegin
CREATE FUNCTION mirror_github_payload() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.payload := github_legacy_projection(NEW.payload_json);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- NOT VALID enforces the invariant for new writes immediately. Validate old
-- rows separately after releasing these short-lived exclusive DDL locks.
-- +goose StatementBegin
DO $$
DECLARE
    target text;
BEGIN
    FOREACH target IN ARRAY ARRAY[
        'github_commit_current', 'github_commit_event', 'github_commit_subscription_snapshot',
        'github_pr_state_current', 'github_pr_state_event', 'github_pr_state_subscription_snapshot',
        'github_mergeability_event'
    ] LOOP
        -- PostgreSQL orders same-kind triggers by name. Copy before github_commit_*_project_payload.
        EXECUTE format('CREATE TRIGGER copy_document BEFORE INSERT OR UPDATE OF payload_json ON %I
            FOR EACH ROW EXECUTE FUNCTION mirror_github_payload()', target);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT document_present
            CHECK (payload_json IS NOT NULL) NOT VALID', target);
    END LOOP;
END
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER github_commit_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload, payload_json ON github_commit_current
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_current();
CREATE OR REPLACE TRIGGER github_commit_event_project_payload
    BEFORE INSERT OR UPDATE OF event, payload, payload_json ON github_commit_event
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_event();
ALTER TABLE github_commit_current ADD CONSTRAINT check_name_copied
    CHECK (check_name IS NULL OR check_name_bytes IS NOT NULL) NOT VALID;

-- Expiry must clear the legacy body too: otherwise an older replica can
-- still serve it or a retried backfill could restore an expired body.
-- +goose StatementBegin
CREATE FUNCTION mirror_github_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' OR NEW.fact_json::text IS DISTINCT FROM OLD.fact_json::text THEN
        NEW.fact := github_legacy_projection(NEW.fact_json);
    END IF;
    IF NEW.raw_body IS NULL THEN
        NEW.payload := NULL;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER copy_document BEFORE INSERT OR UPDATE OF fact_json, raw_body ON github_delivery
    FOR EACH ROW EXECUTE FUNCTION mirror_github_receipt();
ALTER TABLE github_delivery ADD CONSTRAINT document_present
    CHECK (fact_json IS NOT NULL AND (payload IS NULL OR raw_body IS NOT NULL)) NOT VALID;
