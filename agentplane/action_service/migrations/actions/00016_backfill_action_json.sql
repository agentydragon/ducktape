-- +goose Up
UPDATE action_request SET arguments_json = arguments::json WHERE arguments_json IS NULL;
UPDATE action_execution SET result_json = result::json, error_json = error::json
WHERE (result_json IS NULL AND result IS NOT NULL) OR (error_json IS NULL AND error IS NOT NULL);

ALTER TABLE action_request ADD CONSTRAINT action_request_arguments_json_not_null
CHECK (arguments_json IS NOT NULL) NOT VALID;
ALTER TABLE action_request VALIDATE CONSTRAINT action_request_arguments_json_not_null;

-- +goose Down
ALTER TABLE action_request DROP CONSTRAINT action_request_arguments_json_not_null;
