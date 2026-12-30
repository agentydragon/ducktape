-- +goose Up
-- The Dispatcher neither reads nor writes the Environment names it once copied next to their UIDs.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION initialize_session_placement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO session_placement (session_id, environment_uid) VALUES (NEW.session_id, NEW.environment_uid);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
ALTER TABLE session_record DROP COLUMN environment_name;
ALTER TABLE session_placement DROP COLUMN environment_name;
ALTER TABLE session_handoff DROP COLUMN destination_name;
-- Also drops ix_dispatch_environment_name.
ALTER TABLE dispatch_record DROP COLUMN environment_name, DROP COLUMN receipt_name;
