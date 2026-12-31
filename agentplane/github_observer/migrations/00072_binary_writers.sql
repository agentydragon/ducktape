-- +goose Up
-- Every v69+ writer supplies a proto. Never proceed past an outstanding
-- receipt from a v65 writer: its fact would disappear from fanout.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM github_delivery_overlap) THEN
        RAISE EXCEPTION 'GitHub delivery overlap queue must drain before binary cutover';
    END IF;
END;
$$;
-- +goose StatementEnd

-- v65 is gone. Do not invalidate a proto if a v69 writer refreshes a row
-- created by a binary-only writer with an identical proto.
DROP TRIGGER github_commit_current_invalidate ON github_commit_current;
DROP TRIGGER github_pr_current_invalidate ON github_pr_state_current;
DROP FUNCTION github_invalidate_old_current();

-- CLEANUP(added 2026-12-31): remove these columns after v70 and older
-- images leave staging. During overlap they scan a non-SQL-NULL JSON
-- document (and filter comments on IS NOT NULL), then prefer the proto.
ALTER TABLE github_commit_event ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_commit_current ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_commit_subscription_snapshot ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_pr_state_event ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_pr_state_current ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_pr_state_subscription_snapshot ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_mergeability_event ALTER COLUMN payload_json SET DEFAULT 'null'::json;
ALTER TABLE github_comment_event ALTER COLUMN payload SET DEFAULT 'null'::json;
ALTER TABLE github_delivery_work ALTER COLUMN projection SET DEFAULT 'null'::json;
ALTER TABLE github_delivery ALTER COLUMN fact_json SET DEFAULT 'null'::json;
