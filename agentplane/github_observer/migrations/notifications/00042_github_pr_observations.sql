-- +goose Up
-- These are derived columns so both old payload-only writers and current writers keep
-- producing the same projection while deployments overlap. The event payload remains
-- the immutable presentation and replay record.
ALTER TABLE github_pr_state_current
    ADD COLUMN pr_state text GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request' THEN payload->>'state' END
    ) STORED,
    ADD COLUMN action text GENERATED ALWAYS AS (payload->>'action') STORED,
    ADD COLUMN head_sha text GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request' THEN payload->>'headSha' END
    ) STORED,
    ADD COLUMN base_ref text GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request' THEN payload->>'baseRef' END
    ) STORED,
    ADD COLUMN reviewer_id bigint GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request_review' THEN (payload#>>'{reviewer,id}')::bigint END
    ) STORED,
    ADD COLUMN review_state text GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request_review' THEN payload->>'state' END
    ) STORED,
    ADD COLUMN commit_sha text GENERATED ALWAYS AS (
        CASE WHEN event = 'pull_request_review' THEN payload->>'commitSha' END
    ) STORED;

ALTER TABLE github_pr_state_event
    ADD COLUMN action text GENERATED ALWAYS AS (payload->>'action') STORED;

-- The per-event constraint validates all backfilled values and keeps older payload-only writers
-- constrained to the fields required by the typed readers.
ALTER TABLE github_pr_state_current
    ADD CONSTRAINT github_pr_state_current_projection_check CHECK (
        (event = 'pull_request'
            AND pr_state IS NOT NULL AND pr_state IN ('OPEN', 'CLOSED', 'MERGED')
            AND head_sha IS NOT NULL AND base_ref IS NOT NULL
            AND reviewer_id IS NULL AND review_state IS NULL AND commit_sha IS NULL)
        OR
        (event = 'pull_request_review'
            AND pr_state IS NULL AND head_sha IS NULL AND base_ref IS NULL
            AND reviewer_id IS NOT NULL AND reviewer_id > 0
            AND review_state IS NOT NULL AND review_state IN ('APPROVED', 'CHANGES_REQUESTED', 'COMMENTED', 'DISMISSED')
            AND commit_sha IS NOT NULL AND commit_sha ~ '^[0-9a-f]{40}$')
    ) NOT VALID;

ALTER TABLE github_pr_state_current
    VALIDATE CONSTRAINT github_pr_state_current_projection_check;

-- +goose Down
ALTER TABLE github_pr_state_event DROP COLUMN action;
ALTER TABLE github_pr_state_current
    DROP CONSTRAINT github_pr_state_current_projection_check,
    DROP COLUMN pr_state,
    DROP COLUMN action,
    DROP COLUMN head_sha,
    DROP COLUMN base_ref,
    DROP COLUMN reviewer_id,
    DROP COLUMN review_state,
    DROP COLUMN commit_sha;
