-- +goose Up
ALTER TABLE thread_history_summary ADD COLUMN attached_json json, ADD COLUMN end_json json;

-- +goose StatementBegin
CREATE FUNCTION history_summary_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.attached_json := NEW.attached::json;
    NEW.end_json := NEW."end"::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER history_summary_mirror_json BEFORE INSERT OR UPDATE OF attached, "end" ON thread_history_summary
FOR EACH ROW EXECUTE FUNCTION history_summary_mirror_json();

-- +goose Down
DROP TRIGGER history_summary_mirror_json ON thread_history_summary;
DROP FUNCTION history_summary_mirror_json();
ALTER TABLE thread_history_summary DROP COLUMN attached_json, DROP COLUMN end_json;
