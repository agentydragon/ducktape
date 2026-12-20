-- +goose Up
-- Zero lets pre-migration rows and overlapping writers participate without a backfill.
-- Receipt positions are monotonic and do not need to survive as foreign keys.
ALTER TABLE github_commit_current ADD COLUMN poll_through_position bigint NOT NULL DEFAULT 0;
ALTER TABLE github_pr_state_current ADD COLUMN poll_through_position bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE github_pr_state_current DROP COLUMN poll_through_position;
ALTER TABLE github_commit_current DROP COLUMN poll_through_position;
