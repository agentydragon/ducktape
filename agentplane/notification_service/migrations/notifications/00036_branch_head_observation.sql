-- +goose Up
-- A branch's current observation is separate from the retained set of revisions used for matching.
-- Its globally increasing version distinguishes a return to an earlier SHA from an unchanged head.
-- Keep the sequence across a down/up cycle: mailbox event keys can outlive these tables.
CREATE SEQUENCE IF NOT EXISTS github_branch_observation_version;
CREATE TABLE github_branch_observation (
    repository_id bigint NOT NULL REFERENCES github_repository (repository_id) ON DELETE CASCADE,
    app_id bigint NOT NULL,
    repository_name text NOT NULL,
    branch_name text NOT NULL,
    version bigint NOT NULL DEFAULT nextval('github_branch_observation_version'),
    head_sha text,
    previous_head_sha text,
    observed_at timestamptz NOT NULL,
    checked_at timestamptz NOT NULL,
    webhook_seen boolean,
    PRIMARY KEY (repository_id, branch_name),
    UNIQUE (version)
);

-- Checkpoints are advanced after the idempotent mailbox append, not before it.
CREATE TABLE github_branch_subscription_checkpoint (
    subscription_id uuid PRIMARY KEY REFERENCES subscription (id) ON DELETE CASCADE,
    version bigint NOT NULL
);

-- +goose Down
DROP TABLE github_branch_subscription_checkpoint;
DROP TABLE github_branch_observation;
