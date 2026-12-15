-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Serialize insert-trigger installation and the backfill with Session writers.
-- Keep the creation receipt and watch version untouched, including deleted hosts.
LOCK TABLE session IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE session_placement (
    session_id varchar PRIMARY KEY REFERENCES session(session_id) ON DELETE CASCADE,
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    environment_name varchar,
    environment_uid uuid,
    CHECK ((environment_name IS NULL) = (environment_uid IS NULL))
);

-- Older replicas also create the placement in the same transaction as the Session.
-- +goose StatementBegin
CREATE FUNCTION initialize_session_placement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO session_placement (session_id, environment_name, environment_uid)
    VALUES (NEW.session_id, NEW.sandbox_name, NEW.sandbox_uid);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER initialize_session_placement AFTER INSERT ON session
    FOR EACH ROW EXECUTE FUNCTION initialize_session_placement();

INSERT INTO session_placement (session_id, environment_name, environment_uid)
SELECT session_id, sandbox_name, sandbox_uid FROM session;
