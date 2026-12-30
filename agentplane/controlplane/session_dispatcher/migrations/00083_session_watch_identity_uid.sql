-- +goose Up
-- Session watches route an Identity's changes by its UID. The name:UID key is for the previous image only.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.version_session_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        -- The counter's row lock lasts until commit. A sequence alone lets a later
        -- version commit first and advance a reader past an uncommitted change.
        UPDATE session_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'all');
        PERFORM pg_notify('agentplane_dispatcher_session', 'identity:' || NEW.execution_identity_uid::text);
        PERFORM pg_notify('agentplane_dispatcher_session',
            'identity:' || NEW.execution_identity_name || ':' || NEW.execution_identity_uid::text);
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd
