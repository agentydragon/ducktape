-- +goose Up
UPDATE oauth_registered_client SET metadata_json = metadata::json WHERE metadata_json IS NULL;

ALTER TABLE oauth_registered_client ADD CONSTRAINT oauth_client_metadata_json_not_null
CHECK (metadata_json IS NOT NULL) NOT VALID;
ALTER TABLE oauth_registered_client VALIDATE CONSTRAINT oauth_client_metadata_json_not_null;

-- +goose Down
ALTER TABLE oauth_registered_client DROP CONSTRAINT oauth_client_metadata_json_not_null;
