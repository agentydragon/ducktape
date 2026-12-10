-- +goose Up
ALTER TABLE action_request ADD COLUMN arguments_json json;
ALTER TABLE action_execution ADD COLUMN result_json json, ADD COLUMN error_json json;

-- +goose StatementBegin
CREATE FUNCTION action_request_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.arguments_json := NEW.arguments::json;
    RETURN NEW;
END;
$$;

CREATE FUNCTION action_execution_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.result_json := NEW.result::json;
    NEW.error_json := NEW.error::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER action_request_mirror_json BEFORE INSERT OR UPDATE OF arguments ON action_request
FOR EACH ROW EXECUTE FUNCTION action_request_mirror_json();
CREATE TRIGGER action_execution_mirror_json BEFORE INSERT OR UPDATE OF result, error ON action_execution
FOR EACH ROW EXECUTE FUNCTION action_execution_mirror_json();

-- +goose Down
DROP TRIGGER action_request_mirror_json ON action_request;
DROP TRIGGER action_execution_mirror_json ON action_execution;
DROP FUNCTION action_request_mirror_json();
DROP FUNCTION action_execution_mirror_json();
ALTER TABLE action_request DROP COLUMN arguments_json;
ALTER TABLE action_execution DROP COLUMN result_json, DROP COLUMN error_json;
