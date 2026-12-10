-- +goose Up
ALTER TABLE policy_object ADD COLUMN object_json json, ADD COLUMN binding_expires_at timestamptz;

-- +goose StatementBegin
CREATE FUNCTION policy_object_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.object_json := NEW.object::json;
    NEW.binding_expires_at := CASE WHEN NEW.kind = 'PolicyBinding'
        THEN (NEW.object #>> '{spec,expiresAt}')::timestamptz END;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER policy_object_mirror_json BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW EXECUTE FUNCTION policy_object_mirror_json();

-- +goose Down
DROP TRIGGER policy_object_mirror_json ON policy_object;
DROP FUNCTION policy_object_mirror_json();
ALTER TABLE policy_object DROP COLUMN object_json, DROP COLUMN binding_expires_at;
