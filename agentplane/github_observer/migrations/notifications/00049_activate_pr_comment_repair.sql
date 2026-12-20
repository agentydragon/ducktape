-- +goose Up
-- Deploy the migration 48 writer on all replicas first. During its mixed roll
-- an older worker could deliver a raw comment without recording a version.
-- Start existing watches at activation to avoid replaying those comments.
-- A subscription inserted concurrently already gets its own start time.
UPDATE subscription SET github_comments_since = statement_timestamp()
WHERE github_subject_kind = 'pull_request' AND NOT cancelled;

-- +goose Down
-- A rollback stops polling. Preserve the boundary so retries cannot replay old threads.
