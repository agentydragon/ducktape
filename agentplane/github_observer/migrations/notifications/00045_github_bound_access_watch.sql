-- +goose Up
-- Diagnostic watches only expose the bound grant. A historical PR revision in
-- another repository must not wake watchers when that repository's access changes.
-- +goose StatementBegin
CREATE FUNCTION notify_github_bound_access_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed_app bigint;
    changed_installation bigint;
    changed_repository bigint;
    affected_session text;
BEGIN
    changed_app := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
    changed_installation := CASE WHEN TG_OP = 'DELETE' THEN OLD.installation_id ELSE NEW.installation_id END;
    IF TG_TABLE_NAME = 'github_repository_access' THEN
        changed_repository := CASE WHEN TG_OP = 'DELETE' THEN OLD.repository_id ELSE NEW.repository_id END;
    END IF;
    FOR affected_session IN
        SELECT DISTINCT session_id FROM subscription
        WHERE github_app_id = changed_app AND github_installation_id = changed_installation
          AND (changed_repository IS NULL OR github_repository_id = changed_repository)
    LOOP
        PERFORM pg_notify('agentplane_notification_subscription', affected_session);
    END LOOP;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER github_access_watch_change
    AFTER INSERT OR DELETE OR UPDATE ON github_repository_access
    FOR EACH ROW EXECUTE FUNCTION notify_github_bound_access_change();
CREATE OR REPLACE TRIGGER github_installation_watch_change
    AFTER INSERT OR DELETE OR UPDATE ON github_installation
    FOR EACH ROW EXECUTE FUNCTION notify_github_bound_access_change();

-- +goose Down
CREATE OR REPLACE TRIGGER github_access_watch_change
    AFTER INSERT OR DELETE OR UPDATE ON github_repository_access
    FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();
CREATE OR REPLACE TRIGGER github_installation_watch_change
    AFTER INSERT OR DELETE OR UPDATE ON github_installation
    FOR EACH ROW EXECUTE FUNCTION notify_github_subscription_change();
DROP FUNCTION notify_github_bound_access_change();
