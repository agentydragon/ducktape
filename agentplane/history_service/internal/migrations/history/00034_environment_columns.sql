-- +goose Up
-- Expand step of renaming History's recorded Sandbox to its environment. Writers from before
-- this migration set only sandbox_{name,uid}; newer writers set only environment_{name,uid}.
-- The trigger mirrors whichever pair a statement changed, so both generations read the same
-- values while they overlap. sandbox_namespace and history_sandbox_complete stay as they were.
-- A later migration drops the trigger and the sandbox_* columns.
ALTER TABLE session_history ADD COLUMN environment_name varchar, ADD COLUMN environment_uid varchar;

-- +goose StatementBegin
CREATE FUNCTION mirror_history_environment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.environment_name := COALESCE(NEW.environment_name, NEW.sandbox_name);
        NEW.environment_uid := COALESCE(NEW.environment_uid, NEW.sandbox_uid);
    ELSE
        IF NEW.environment_name IS NOT DISTINCT FROM OLD.environment_name THEN
            NEW.environment_name := NEW.sandbox_name;
        END IF;
        IF NEW.environment_uid IS NOT DISTINCT FROM OLD.environment_uid THEN
            NEW.environment_uid := NEW.sandbox_uid;
        END IF;
    END IF;
    NEW.sandbox_name := NEW.environment_name;
    NEW.sandbox_uid := NEW.environment_uid;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- CREATE TRIGGER holds SHARE ROW EXCLUSIVE until commit, so no write lands between the
-- trigger and the backfill.
CREATE TRIGGER history_environment_mirror BEFORE INSERT OR UPDATE ON session_history
FOR EACH ROW EXECUTE FUNCTION mirror_history_environment();

UPDATE session_history SET environment_name = sandbox_name, environment_uid = sandbox_uid
WHERE sandbox_name IS NOT NULL OR sandbox_uid IS NOT NULL;
