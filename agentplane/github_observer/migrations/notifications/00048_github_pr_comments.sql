-- +goose Up
-- All writers get the subscription boundary, including older replicas.
-- The activation migration advances pre-existing PR watches past the mixed roll.
ALTER TABLE subscription ADD COLUMN github_comments_since timestamptz NOT NULL DEFAULT statement_timestamp();

CREATE INDEX ix_subscription_github_comment_start
    ON subscription (github_repository_id, github_subject_kind, github_subject_key,
                     github_app_id, github_installation_id, github_comments_since)
    WHERE NOT cancelled;

-- Only followers that were eligible for the recovered version suppress a
-- matching late webhook. Keep that decision after event retention expires.
ALTER TABLE github_delivery ADD COLUMN comment_covered_through timestamptz;

CREATE TABLE github_comment_refresh (
    LIKE github_review_refresh INCLUDING CONSTRAINTS,
    event text NOT NULL CHECK (event IN ('issue_comment', 'pull_request_review_comment')),
    PRIMARY KEY (app_id, installation_id, repository_id, subject_kind, subject_key, event),
    FOREIGN KEY (app_id, installation_id, repository_id)
        REFERENCES github_repository_access(app_id, installation_id, repository_id),
    FOREIGN KEY (repository_id, subject_kind, subject_key)
        REFERENCES github_subject(repository_id, kind, subject_key)
);

CREATE TRIGGER github_comment_refresh_watch_change
    AFTER INSERT OR DELETE OR UPDATE ON github_comment_refresh
    FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();

-- A webhook that wins the race keeps its raw identity and stores only a version
-- marker here. A poll that wins keeps an immutable payload for mailbox retries.
CREATE TABLE github_comment_event (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    app_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL REFERENCES github_repository(repository_id),
    pull_request_number bigint NOT NULL CHECK (pull_request_number > 0),
    event text NOT NULL CHECK (event IN ('issue_comment', 'pull_request_review_comment')),
    comment_id bigint NOT NULL CHECK (comment_id > 0),
    updated_at timestamptz NOT NULL,
    body_digest bytea NOT NULL,
    payload json,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    UNIQUE (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest)
);

CREATE INDEX ix_github_comment_event_subject
    ON github_comment_event (app_id, installation_id, repository_id, pull_request_number, sequence)
    WHERE payload IS NOT NULL;
CREATE INDEX ix_github_comment_event_created_at ON github_comment_event (created_at, sequence);

-- +goose Down
DROP TABLE github_comment_event;
DROP TABLE github_comment_refresh;
ALTER TABLE github_delivery DROP COLUMN comment_covered_through;
ALTER TABLE subscription DROP COLUMN github_comments_since;
