-- +goose Up
-- A fork can be discovered before its first revision or installation is recorded.
-- Keep the last outcome across invalidations so only changes get logged.
CREATE TABLE github_fork_coverage (
    app_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    covered boolean,
    generation bigint NOT NULL DEFAULT 0,
    missing_checked_at timestamptz,
    claim uuid,
    claim_until timestamptz,
    PRIMARY KEY (app_id, repository_id)
);

-- +goose Down
DROP TABLE github_fork_coverage;
