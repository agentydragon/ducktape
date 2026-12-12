-- +goose Up
CREATE TABLE historical_thread (
    session_id text PRIMARY KEY CHECK (session_id = session_id::uuid::text),
    archived boolean NOT NULL,
    version bigint NOT NULL
);
CREATE UNIQUE INDEX historical_thread_version_idx ON historical_thread (version);
CREATE TABLE historical_thread_watch_version (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    version bigint NOT NULL CHECK (version >= 0)
);
INSERT INTO historical_thread_watch_version (version) VALUES (0);

-- Both tables claim from the same primary key. AFTER triggers fire only for rows
-- actually changed, including writes from replicas predating the historical catalog.
CREATE TABLE dispatcher_thread_id (
    session_id text CONSTRAINT dispatcher_thread_id_pkey PRIMARY KEY
);

-- +goose StatementBegin
CREATE FUNCTION claim_dispatcher_thread_id() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER claim_session_id AFTER INSERT OR UPDATE OF session_id OR DELETE ON session
    FOR EACH ROW EXECUTE FUNCTION claim_dispatcher_thread_id();
CREATE TRIGGER claim_historical_thread_id AFTER INSERT OR UPDATE OF session_id OR DELETE ON historical_thread
    FOR EACH ROW EXECUTE FUNCTION claim_dispatcher_thread_id();
-- Installing the trigger holds the Session table's writer lock until migration commit.
INSERT INTO dispatcher_thread_id SELECT session_id FROM session;

-- Serialize version allocation through commit so a watcher cannot skip an uncommitted revision.
-- +goose StatementBegin
CREATE FUNCTION version_historical_thread_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE historical_thread_watch_version SET version = version + 1
        WHERE singleton RETURNING version INTO NEW.version;
    PERFORM pg_notify('agentplane_dispatcher_session', 'historical_threads');
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER historical_thread_version BEFORE INSERT OR UPDATE ON historical_thread
    FOR EACH ROW EXECUTE FUNCTION version_historical_thread_write();
