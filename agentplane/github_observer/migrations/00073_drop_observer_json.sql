-- +goose Up
-- v71 required the original passes and the v70 catch-up passes. Only
-- deploy after every serving replica runs v72 or newer.
-- Fence inserts before the final queue check. A failure rolls back the DDL.
DROP TRIGGER github_track_overlap ON github_delivery;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM github_delivery_overlap) THEN
        RAISE EXCEPTION 'Cannot remove a nonempty GitHub delivery overlap queue';
    END IF;
END;
$$;
-- +goose StatementEnd
DROP FUNCTION github_track_overlap();
DROP TABLE github_delivery_overlap;

DROP TRIGGER github_commit_current_project_payload ON github_commit_current;
DROP TRIGGER github_commit_event_project_payload ON github_commit_event;
DROP TRIGGER github_pr_current_project_payload ON github_pr_state_current;
DROP TRIGGER github_pr_event_project_payload ON github_pr_state_event;
DROP FUNCTION project_github_commit_current();
DROP FUNCTION project_github_commit_event();
DROP FUNCTION project_github_pr_current();
DROP FUNCTION project_github_pr_event();
DROP FUNCTION github_legacy_projection(json);

ALTER TABLE github_commit_current DROP COLUMN payload_json;
ALTER TABLE github_commit_event DROP COLUMN payload_json;
ALTER TABLE github_commit_subscription_snapshot DROP COLUMN payload_json;
ALTER TABLE github_pr_state_current DROP COLUMN payload_json;
ALTER TABLE github_pr_state_event DROP COLUMN payload_json;
ALTER TABLE github_pr_state_subscription_snapshot DROP COLUMN payload_json;
ALTER TABLE github_mergeability_event DROP COLUMN payload_json;
ALTER TABLE github_delivery_work DROP COLUMN projection;

-- The two old JSON partial indexes go away with fact_json. Fanout looks
-- up candidate positions through subject links and the head SHA index.
ALTER TABLE github_delivery DROP COLUMN fact_json;
ALTER TABLE github_comment_event DROP COLUMN payload;
CREATE INDEX ix_github_comment_event_subject_proto
    ON github_comment_event (app_id, installation_id, repository_id, pull_request_number, sequence)
    WHERE payload_proto IS NOT NULL;
