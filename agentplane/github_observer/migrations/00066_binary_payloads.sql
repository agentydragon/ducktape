-- +goose Up
-- CLEANUP(added 2026-12-31): after the last JSON writer is gone, the
-- ten jobs finished and the overlap queue is empty, run a background
-- catch-up scan for payload_proto IS NULL (non-null payloads only) and
-- projection_proto IS NULL before dropping JSON columns and triggers.
ALTER TABLE github_commit_event ADD COLUMN payload_proto bytea;
ALTER TABLE github_commit_current ADD COLUMN payload_proto bytea;
ALTER TABLE github_commit_subscription_snapshot ADD COLUMN payload_proto bytea;
ALTER TABLE github_pr_state_event ADD COLUMN payload_proto bytea;
ALTER TABLE github_pr_state_current ADD COLUMN payload_proto bytea;
ALTER TABLE github_pr_state_subscription_snapshot ADD COLUMN payload_proto bytea;
ALTER TABLE github_mergeability_event ADD COLUMN payload_proto bytea;
ALTER TABLE github_comment_event ADD COLUMN payload_proto bytea;

ALTER TABLE github_delivery_work ADD COLUMN projection_proto bytea;
ALTER TABLE github_delivery
    ADD COLUMN fact_proto bytea,
    ADD COLUMN push_ref text,
    ADD COLUMN push_after text,
    ADD COLUMN provider_updated_at timestamptz;

-- Old replicas use the projection function directly and rely on the four
-- triggers for required columns. Run them only for JSON-only writers.
-- An old upsert can replace a new current row without touching its proto.
-- +goose StatementBegin
CREATE FUNCTION github_invalidate_old_current() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.payload_proto IS NOT DISTINCT FROM OLD.payload_proto
        AND NEW.payload_json::text <> OLD.payload_json::text THEN
        NEW.payload_proto := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- PostgreSQL runs same-kind triggers in name order, before project_payload.
CREATE TRIGGER github_commit_current_invalidate
    BEFORE UPDATE OF payload_json ON github_commit_current
    FOR EACH ROW EXECUTE FUNCTION github_invalidate_old_current();
DROP TRIGGER github_commit_current_project_payload ON github_commit_current;
CREATE TRIGGER github_commit_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_commit_current
    FOR EACH ROW WHEN (NEW.payload_proto IS NULL)
    EXECUTE FUNCTION project_github_commit_current();
DROP TRIGGER github_commit_event_project_payload ON github_commit_event;
CREATE TRIGGER github_commit_event_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_commit_event
    FOR EACH ROW WHEN (NEW.payload_proto IS NULL)
    EXECUTE FUNCTION project_github_commit_event();

-- PostgreSQL runs same-kind triggers in name order, before project_payload.
CREATE TRIGGER github_pr_current_invalidate
    BEFORE UPDATE OF payload_json ON github_pr_state_current
    FOR EACH ROW EXECUTE FUNCTION github_invalidate_old_current();
DROP TRIGGER github_pr_current_project_payload ON github_pr_state_current;
CREATE TRIGGER github_pr_current_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_pr_state_current
    FOR EACH ROW WHEN (NEW.payload_proto IS NULL)
    EXECUTE FUNCTION project_github_pr_current();
DROP TRIGGER github_pr_event_project_payload ON github_pr_state_event;
CREATE TRIGGER github_pr_event_project_payload
    BEFORE INSERT OR UPDATE OF event, payload_json ON github_pr_state_event
    FOR EACH ROW WHEN (NEW.payload_proto IS NULL)
    EXECUTE FUNCTION project_github_pr_event();

-- A commit after the background scan passes a key (even after finished_at)
-- must remain discoverable without another scan of github_delivery.
CREATE TABLE github_delivery_overlap (
    position bigint PRIMARY KEY REFERENCES github_delivery(position) ON DELETE CASCADE
);

-- +goose StatementBegin
CREATE FUNCTION github_track_overlap() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO github_delivery_overlap VALUES (NEW.position);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER github_track_overlap AFTER INSERT ON github_delivery
    FOR EACH ROW WHEN (NEW.fact_proto IS NULL)
    EXECUTE FUNCTION github_track_overlap();
