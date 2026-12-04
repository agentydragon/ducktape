-- +goose Up
-- +goose StatementBegin
-- The Session wake channel is renamed from agentplane_notification_inbox to agentplane_notification_subscription.
-- A replica of the previous image listens only on the old name, and replicas of both images run during a
-- roll, so both triggers notify both channels until the contract step removes the old one. Migrations run
-- before a replica listens, so a replica that listens on the new channel always finds both triggers in place.
CREATE OR REPLACE FUNCTION notify_subscription_session_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('agentplane_notification_inbox', CASE WHEN TG_OP = 'DELETE' THEN OLD.session_id ELSE NEW.session_id END);
    PERFORM pg_notify('agentplane_notification_subscription', CASE WHEN TG_OP = 'DELETE' THEN OLD.session_id ELSE NEW.session_id END);
    RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION notify_github_subscription_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed_repository bigint;
    changed_kind text;
    changed_subject text;
    changed_app bigint;
    changed_installation bigint;
    affected_session text;
BEGIN
    IF TG_TABLE_NAME = 'github_installation' THEN
        changed_app := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
        changed_installation := CASE WHEN TG_OP = 'DELETE' THEN OLD.installation_id ELSE NEW.installation_id END;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_app_id = changed_app AND (s.github_installation_id = changed_installation OR EXISTS (
                SELECT 1 FROM github_subject_revision r JOIN github_repository_access a
                    ON a.repository_id = r.head_repository_id AND a.app_id = changed_app
                       AND a.installation_id = changed_installation
                WHERE r.repository_id = s.github_repository_id AND r.kind = s.github_subject_kind
                  AND r.subject_key = s.github_subject_key))
        LOOP
            PERFORM pg_notify('agentplane_notification_inbox', affected_session);
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    ELSIF TG_TABLE_NAME = 'github_repository_access' THEN
        changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
        changed_app := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_app_id = changed_app AND
                (s.github_repository_id = changed_repository OR EXISTS (
                    SELECT 1 FROM github_subject_revision r
                    WHERE r.repository_id = s.github_repository_id AND r.kind = s.github_subject_kind
                      AND r.subject_key = s.github_subject_key AND r.head_repository_id = changed_repository))
        LOOP
            PERFORM pg_notify('agentplane_notification_inbox', affected_session);
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    ELSE
        changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
        IF TG_TABLE_NAME IN ('github_subject', 'github_subject_revision') THEN
            changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.kind ELSE NEW.kind END;
            changed_subject := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_key ELSE NEW.subject_key END;
        ELSE
            changed_kind := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_kind ELSE NEW.subject_kind END;
            changed_subject := CASE WHEN TG_OP = 'DELETE' THEN OLD.subject_key ELSE NEW.subject_key END;
        END IF;
        FOR affected_session IN
            SELECT DISTINCT s.session_id FROM subscription s
            WHERE s.github_repository_id = changed_repository AND s.github_subject_kind = changed_kind
              AND s.github_subject_key = changed_subject
        LOOP
            PERFORM pg_notify('agentplane_notification_inbox', affected_session);
            PERFORM pg_notify('agentplane_notification_subscription', affected_session);
        END LOOP;
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
