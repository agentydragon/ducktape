-- +goose Up
-- Legacy replicas still use the old tables, identify collisions by the original
-- primary key name, and subscribe using the historical_threads notification key.
ALTER TABLE dispatcher_thread_id RENAME TO dispatcher_session_id;
CREATE VIEW dispatcher_thread_id AS SELECT session_id FROM dispatcher_session_id;
ALTER TABLE historical_thread RENAME TO historical_session;
CREATE VIEW historical_thread AS SELECT session_id, archived, version FROM historical_session;
ALTER TABLE historical_thread_watch_version RENAME TO historical_session_watch_version;
CREATE VIEW historical_thread_watch_version AS SELECT singleton, version FROM historical_session_watch_version;
ALTER FUNCTION claim_dispatcher_thread_id() RENAME TO claim_dispatcher_session_id;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION claim_dispatcher_session_id() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        IF TG_OP = 'UPDATE' AND OLD.session_id = NEW.session_id THEN
            RETURN NULL;
        END IF;
        IF TG_OP IN ('UPDATE', 'DELETE') THEN
            DELETE FROM dispatcher_session_id WHERE session_id = OLD.session_id;
        END IF;
        IF TG_OP IN ('UPDATE', 'INSERT') THEN
            INSERT INTO dispatcher_session_id VALUES (NEW.session_id);
        END IF;
        RETURN NULL;
    END;
    $$;
-- +goose StatementEnd
ALTER FUNCTION version_historical_thread_write() RENAME TO version_historical_session_write;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION version_historical_session_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        UPDATE historical_session_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'historical_threads');
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd

-- +goose Down
DROP VIEW dispatcher_thread_id;
ALTER TABLE dispatcher_session_id RENAME TO dispatcher_thread_id;
DROP VIEW historical_thread;
ALTER TABLE historical_session RENAME TO historical_thread;
DROP VIEW historical_thread_watch_version;
ALTER TABLE historical_session_watch_version RENAME TO historical_thread_watch_version;
ALTER FUNCTION claim_dispatcher_session_id() RENAME TO claim_dispatcher_thread_id;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION claim_dispatcher_thread_id() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        IF TG_OP = 'UPDATE' AND OLD.session_id = NEW.session_id THEN
            RETURN NULL;
        END IF;
        IF TG_OP IN ('UPDATE', 'DELETE') THEN
            DELETE FROM dispatcher_thread_id WHERE session_id = OLD.session_id;
        END IF;
        IF TG_OP IN ('UPDATE', 'INSERT') THEN
            INSERT INTO dispatcher_thread_id VALUES (NEW.session_id);
        END IF;
        RETURN NULL;
    END;
    $$;
-- +goose StatementEnd
ALTER FUNCTION version_historical_session_write() RENAME TO version_historical_thread_write;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION version_historical_thread_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        UPDATE historical_thread_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'historical_threads');
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd
