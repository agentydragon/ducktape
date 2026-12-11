-- +goose Up
LOCK TABLE oauth_registered_client IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER oauth_client_mirror_json ON oauth_registered_client;
ALTER TABLE oauth_registered_client ALTER COLUMN metadata_json SET NOT NULL, ALTER COLUMN metadata DROP NOT NULL;
ALTER TABLE oauth_registered_client RENAME COLUMN metadata TO metadata_jsonb;
ALTER TABLE oauth_registered_client RENAME COLUMN metadata_json TO metadata;

-- +goose Down
-- A schema downgrade is allowed only while every live value fits jsonb.
LOCK TABLE oauth_registered_client IN ACCESS EXCLUSIVE MODE;
UPDATE oauth_registered_client SET metadata_jsonb = metadata::jsonb;
ALTER TABLE oauth_registered_client RENAME COLUMN metadata TO metadata_json;
ALTER TABLE oauth_registered_client RENAME COLUMN metadata_jsonb TO metadata;
ALTER TABLE oauth_registered_client ALTER COLUMN metadata SET NOT NULL, ALTER COLUMN metadata_json DROP NOT NULL;
CREATE TRIGGER oauth_client_mirror_json BEFORE INSERT OR UPDATE OF metadata ON oauth_registered_client
FOR EACH ROW EXECUTE FUNCTION oauth_client_mirror_json();
