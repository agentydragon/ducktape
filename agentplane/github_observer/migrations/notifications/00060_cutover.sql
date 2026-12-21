-- +goose Up
-- Atomic contract. An incomplete copy must abort before discarding old data.
LOCK TABLE github_delivery, github_commit_current, github_commit_event,
    github_commit_subscription_snapshot, github_pr_state_current,
    github_pr_state_event, github_pr_state_subscription_snapshot,
    github_mergeability_event IN ACCESS EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM github_delivery WHERE payload IS NOT NULL AND raw_body IS NULL)
        OR EXISTS (SELECT FROM github_commit_current WHERE check_name IS NOT NULL AND check_name_bytes IS NULL)
    THEN
        RAISE EXCEPTION 'Incomplete GitHub document copy; check observer writer hold';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TRIGGER invalidate_commit_observation ON github_commit_current;
DROP TRIGGER invalidate_pr_observation ON github_pr_state_current;
DROP FUNCTION invalidate_legacy_observation();
DROP TRIGGER github_commit_current_project_payload ON github_commit_current;
DROP TRIGGER github_commit_event_project_payload ON github_commit_event;

ALTER TABLE github_delivery ALTER COLUMN fact_json SET NOT NULL, DROP COLUMN payload, DROP COLUMN fact;
ALTER TABLE github_delivery RENAME COLUMN fact_json TO fact;
ALTER INDEX ix_delivery_new_body RENAME TO ix_github_delivery_payload_expiry;
ALTER INDEX ix_delivery_new_event RENAME TO ix_github_delivery_match_event_fanout;
ALTER INDEX ix_delivery_new_match RENAME TO ix_github_delivery_match_fanout;

-- Keep the already populated typed fields and constraints without a heap rewrite.
ALTER TABLE github_pr_state_current
    ALTER COLUMN pr_state DROP EXPRESSION, ALTER COLUMN action DROP EXPRESSION,
    ALTER COLUMN head_sha DROP EXPRESSION, ALTER COLUMN base_ref DROP EXPRESSION,
    ALTER COLUMN reviewer_id DROP EXPRESSION, ALTER COLUMN review_state DROP EXPRESSION,
    ALTER COLUMN commit_sha DROP EXPRESSION;
ALTER TABLE github_pr_state_event ALTER COLUMN action DROP EXPRESSION;
ALTER TABLE github_commit_current DROP COLUMN check_name;
ALTER TABLE github_commit_current RENAME COLUMN check_name_bytes TO check_name;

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
        EXECUTE format('ALTER TABLE %I ALTER COLUMN payload_json SET NOT NULL, DROP COLUMN payload', target);
        EXECUTE format('ALTER TABLE %I RENAME COLUMN payload_json TO payload', target);
        EXECUTE format('DROP INDEX IF EXISTS %I', target || '_copy_pending');
    END LOOP;
END
$$;
-- +goose StatementEnd

-- Even unrelated fields with a NUL prevent PostgreSQL JSON extraction.
-- Only use the sanitized value transiently for typed metadata.
ALTER FUNCTION github_legacy_projection(json) RENAME TO github_metadata;

-- +goose StatementBegin
CREATE FUNCTION project_github_pr() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    doc jsonb := github_metadata(NEW.payload);
BEGIN
    NEW.action := doc->>'action';
    IF TG_TABLE_NAME = 'github_pr_state_current' THEN
        NEW.pr_state := CASE WHEN NEW.event = 'pull_request' THEN doc->>'state' END;
        NEW.head_sha := CASE WHEN NEW.event = 'pull_request' THEN doc->>'headSha' END;
        NEW.base_ref := CASE WHEN NEW.event = 'pull_request' THEN doc->>'baseRef' END;
        NEW.reviewer_id := CASE WHEN NEW.event = 'pull_request_review' THEN (doc#>>'{reviewer,id}')::bigint END;
        NEW.review_state := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'state' END;
        NEW.commit_sha := CASE WHEN NEW.event = 'pull_request_review' THEN doc->>'commitSha' END;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER project_pr_current BEFORE INSERT OR UPDATE ON github_pr_state_current
    FOR EACH ROW EXECUTE FUNCTION project_github_pr();
CREATE TRIGGER project_pr_event BEFORE INSERT OR UPDATE ON github_pr_state_event
    FOR EACH ROW EXECUTE FUNCTION project_github_pr();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_current() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    doc jsonb := github_metadata(NEW.payload);
BEGIN
    NEW.provider_id := NULLIF(doc->>'id', '')::bigint;
    NEW.observed_at := NULLIF(doc->>'observedAt', '')::timestamptz;
    IF NEW.event = 'check_run' THEN
        NEW.check_app_id := COALESCE(
            NULLIF(doc->>'appId', '')::bigint,
            NULLIF(doc->>'checkAppId', '')::bigint
        );
        NEW.check_status := doc->>'status';
        NEW.check_conclusion := doc->>'conclusion';
        NEW.commit_state := NULL;
    ELSE
        NEW.check_app_id := NULL;
        NEW.check_name := NULL;
        NEW.check_status := NULL;
        NEW.check_conclusion := NULL;
        NEW.commit_state := COALESCE(doc->>'state', doc->>'status');
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER github_commit_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload ON github_commit_current
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_current();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    doc jsonb := github_metadata(NEW.payload);
BEGIN
    IF NEW.event = 'check_run' THEN
        NEW.check_status := doc->>'status';
    ELSE
        NEW.check_status := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER github_commit_event_project_payload
    BEFORE INSERT OR UPDATE OF event, payload ON github_commit_event
    FOR EACH ROW EXECUTE FUNCTION project_github_commit_event();
