-- +goose Up
ALTER TABLE thread_entity ADD COLUMN state_json json;

-- +goose StatementBegin
CREATE FUNCTION history_entity_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.state_json := NEW.state::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER history_entity_mirror_json BEFORE INSERT OR UPDATE OF state ON thread_entity
FOR EACH ROW EXECUTE FUNCTION history_entity_mirror_json();

-- +goose Down
DROP TRIGGER history_entity_mirror_json ON thread_entity;
DROP FUNCTION history_entity_mirror_json();
ALTER TABLE thread_entity DROP COLUMN state_json;
