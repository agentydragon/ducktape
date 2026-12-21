-- +goose Up
SET LOCAL lock_timeout = '250ms';

-- Version 62 writes the new columns directly. Keep github_legacy_projection
-- for its webhook queries and extract only typed fields from the sanitized
-- projection: opaque JSON can contain escapes PostgreSQL text cannot hold.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_current() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    doc jsonb := github_legacy_projection(NEW.payload_json);
BEGIN
    NEW.provider_id := NULLIF(doc->>'id', '')::bigint;
    NEW.observed_at := NULLIF(doc->>'observedAt', '')::timestamptz;
    IF NEW.event = 'check_run' THEN
        NEW.check_app_id := COALESCE(NULLIF(doc->>'appId', '')::bigint, NULLIF(doc->>'checkAppId', '')::bigint);
        NEW.check_status := doc->>'status';
        NEW.check_conclusion := doc->>'conclusion';
        NEW.commit_state := NULL;
    ELSE
        NEW.check_app_id := NULL;
        NEW.check_status := NULL;
        NEW.check_conclusion := NULL;
        NEW.commit_state := COALESCE(doc->>'state', doc->>'status');
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.check_status := CASE WHEN NEW.event = 'check_run'
        THEN github_legacy_projection(NEW.payload_json)->>'status' END;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION project_github_pr_current() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    doc jsonb := github_legacy_projection(NEW.payload_json);
BEGIN
    NEW.action := doc->>'action';
    NEW.pr_state := CASE WHEN NEW.event = 'pull_request' THEN doc->>'state' END;
    NEW.head_sha := CASE WHEN NEW.event = 'pull_request' THEN doc->>'headSha' END;
    NEW.base_ref := CASE WHEN NEW.event = 'pull_request' THEN doc->>'baseRef' END;
    NEW.reviewer_id := CASE WHEN NEW.event = 'pull_request_review' THEN (doc#>>'{reviewer,id}')::bigint END;
    NEW.review_state := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'state' END;
    NEW.commit_sha := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'commitSha' END;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION project_github_pr_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.action := github_legacy_projection(NEW.payload_json)->>'action';
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- DROP EXPRESSION keeps the stored values and avoids rewriting either table.
ALTER TABLE github_pr_state_current
    ALTER COLUMN pr_state DROP EXPRESSION,
    ALTER COLUMN action DROP EXPRESSION,
    ALTER COLUMN head_sha DROP EXPRESSION,
    ALTER COLUMN base_ref DROP EXPRESSION,
    ALTER COLUMN reviewer_id DROP EXPRESSION,
    ALTER COLUMN review_state DROP EXPRESSION,
    ALTER COLUMN commit_sha DROP EXPRESSION;
ALTER TABLE github_pr_state_event ALTER COLUMN action DROP EXPRESSION;

CREATE TRIGGER github_pr_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_pr_state_current
    FOR EACH ROW EXECUTE FUNCTION project_github_pr_current();
CREATE TRIGGER github_pr_event_project_payload
    BEFORE INSERT OR UPDATE OF payload_json ON github_pr_state_event
    FOR EACH ROW EXECUTE FUNCTION project_github_pr_event();
CREATE OR REPLACE TRIGGER github_commit_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_commit_current
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_current();
CREATE OR REPLACE TRIGGER github_commit_event_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_commit_event
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_event();

-- Keep the validated v61 checks until after SET NOT NULL so PostgreSQL
-- can prove non-nullability without scanning under the exclusive lock.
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
        EXECUTE format('DROP TRIGGER copy_document ON %I', target);
        EXECUTE format('ALTER TABLE %I ALTER COLUMN payload_json SET NOT NULL', target);
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT document_present, DROP COLUMN payload', target);
    END LOOP;
END
$$;
-- +goose StatementEnd
ALTER TABLE github_commit_current DROP COLUMN check_name;

DROP TRIGGER copy_document ON github_delivery;
ALTER TABLE github_delivery ALTER COLUMN fact_json SET NOT NULL;
-- Dropping the columns also removes the old matching and expiry indexes.
ALTER TABLE github_delivery DROP COLUMN fact, DROP COLUMN payload;

DROP FUNCTION mirror_github_receipt();
DROP FUNCTION mirror_github_payload();
DROP PROCEDURE github_copy_documents();
