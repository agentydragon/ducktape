-- +goose Up
-- A refresh can be retried on another replica. Access validation reads both
-- the repository as an installation and the installation as the App.
ALTER TABLE github_repository_access
    ADD COLUMN api_wait_since timestamptz,
    ADD COLUMN app_api_wait_since timestamptz;
ALTER TABLE github_subject ADD COLUMN api_wait_since timestamptz;
ALTER TABLE github_commit_refresh ADD COLUMN api_wait_since timestamptz;
ALTER TABLE github_review_refresh ADD COLUMN api_wait_since timestamptz;
ALTER TABLE github_comment_refresh ADD COLUMN api_wait_since timestamptz;

-- +goose Down
ALTER TABLE github_comment_refresh DROP COLUMN api_wait_since;
ALTER TABLE github_review_refresh DROP COLUMN api_wait_since;
ALTER TABLE github_commit_refresh DROP COLUMN api_wait_since;
ALTER TABLE github_subject DROP COLUMN api_wait_since;
ALTER TABLE github_repository_access DROP COLUMN api_wait_since, DROP COLUMN app_api_wait_since;
