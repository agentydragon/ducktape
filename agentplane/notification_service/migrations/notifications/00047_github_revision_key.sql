-- +goose Up
-- Deploy the writer from migration 46 everywhere before applying this migration.
-- Roll back to that image with this schema in place. Earlier writers name the
-- removed column and cannot run against this schema.
DROP TRIGGER github_revision_repository ON github_subject_revision;
DROP FUNCTION fill_github_revision_repository();
ALTER TABLE github_subject_revision
    DROP CONSTRAINT github_subject_revision_pkey,
    DROP COLUMN head_repository_id,
    ADD PRIMARY KEY (repository_id, kind, subject_key, sha);

-- A subscription started before migration 46 could still have committed a
-- snapshot from the old links while that migration was deleting them.
DELETE FROM github_commit_subscription_snapshot AS snapshot USING subscription AS s
WHERE snapshot.subscription_id = s.id AND snapshot.repository_id <> s.github_repository_id;

-- Installation and repository access triggers use notify_github_bound_access_change
-- since migration 45. Only subject changes and their refreshes reach this function.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_github_subscription_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed_repository bigint;
    changed_kind text;
    changed_subject text;
    affected_session text;
BEGIN
    changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
    changed_subject := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_key ELSE NEW.subject_key END;
    IF TG_TABLE_NAME IN ('github_subject', 'github_subject_revision') THEN
        changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.kind ELSE NEW.kind END;
    ELSE
        changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_kind ELSE NEW.subject_kind END;
    END IF;
    FOR affected_session IN
        SELECT DISTINCT session_id FROM subscription
        WHERE github_repository_id = changed_repository AND github_subject_kind = changed_kind
          AND github_subject_key = changed_subject
    LOOP
        PERFORM pg_notify('agentplane_notification_subscription', affected_session);
    END LOOP;
    RETURN NULL;
END $$;
-- +goose StatementEnd
