-- +goose Up
-- Nothing subscribes to agentplane_notification_subscription: the Session watch
-- streams it woke moved to the Dispatcher. Its triggers key the payload by
-- session_id, which is being retired. The previous release only LISTENs to the
-- channel, so it serves the same without these triggers.
DROP TRIGGER subscription_watch_change ON subscription;
DROP TRIGGER github_access_watch_change ON github_repository_access;
DROP TRIGGER github_installation_watch_change ON github_installation;
DROP TRIGGER github_commit_refresh_watch_change ON github_commit_refresh;
DROP TRIGGER github_review_refresh_watch_change ON github_review_refresh;
DROP TRIGGER github_comment_refresh_watch_change ON github_comment_refresh;
DROP TRIGGER github_subject_watch_change ON github_subject;
DROP TRIGGER github_subject_revision_watch_change ON github_subject_revision;
DROP FUNCTION notify_subscription_session_change();
DROP FUNCTION notify_github_subscription_change();
DROP FUNCTION notify_github_bound_access_change();

-- No writer sets cancelled, and this release no longer filters on it. Keep an
-- index the comment-start read can use; the previous release's read, which
-- still filters on cancelled, can use it too.
CREATE INDEX ix_subscription_github_comment_subject
    ON subscription (github_repository_id, github_subject_kind, github_subject_key,
                     github_app_id, github_installation_id, github_comments_since);
DROP INDEX ix_subscription_github_comment_start;
