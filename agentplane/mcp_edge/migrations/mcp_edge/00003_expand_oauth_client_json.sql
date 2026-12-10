-- +goose Up
ALTER TABLE oauth_registered_client ADD COLUMN metadata_json json;

-- +goose StatementBegin
CREATE FUNCTION oauth_client_mirror_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.metadata_json := NEW.metadata::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER oauth_client_mirror_json BEFORE INSERT OR UPDATE OF metadata ON oauth_registered_client
FOR EACH ROW EXECUTE FUNCTION oauth_client_mirror_json();

-- +goose Down
DROP TRIGGER oauth_client_mirror_json ON oauth_registered_client;
DROP FUNCTION oauth_client_mirror_json();
ALTER TABLE oauth_registered_client DROP COLUMN metadata_json;
