-- +goose Up
-- Counts mergeability rechecks of one (base_ref, head_sha, state). The previous release neither reads nor writes it.
ALTER TABLE github_pull_request
    ADD COLUMN mergeability_head_rechecks integer DEFAULT 0 NOT NULL
        CONSTRAINT github_pull_request_mergeability_head_rechecks_check CHECK (mergeability_head_rechecks >= 0);
