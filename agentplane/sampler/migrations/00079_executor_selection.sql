-- +goose Up
-- Only reviewed Sessions enter the migration. Do not discover targets at startup.
CREATE TABLE sampler_executor_selection (
    session_id varchar PRIMARY KEY REFERENCES sampler_session(id) ON DELETE CASCADE,
    source_id varchar NOT NULL CHECK (source_id <> ''),
    identity_name varchar NOT NULL CHECK (identity_name <> ''),
    identity_uid varchar NOT NULL CHECK (identity_uid <> ''),
    environment_uid uuid NOT NULL,
    environment_name varchar NOT NULL CHECK (environment_name <> ''),
    environment_namespace varchar NOT NULL
);

-- The runner locks the progress row for each batch. Restart the scan under that
-- same lock so a new selection behind the cursor cannot be missed. Keep the
-- lease, fencing generation and cumulative rewrite count.
-- +goose StatementBegin
CREATE FUNCTION enqueue_executor_selection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM added) THEN
        INSERT INTO central_sampler_background_migration AS progress (name)
        VALUES ('session_executor_uids')
        ON CONFLICT (name) DO UPDATE SET cursor=NULL, pass_skipped=0,
            pass=progress.pass+1, finished_at=NULL;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER enqueue_executor_selection AFTER INSERT ON sampler_executor_selection
    REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION enqueue_executor_selection();
