-- +goose Up
-- Both generations use these SQL column names. json accepts assignment from jsonb, so
-- old writers' explicitly typed parameters still work for the values they supported.
LOCK TABLE action_request, action_execution IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER action_request_mirror_json ON action_request;
DROP TRIGGER action_execution_mirror_json ON action_execution;
ALTER TABLE action_request ALTER COLUMN arguments_json SET NOT NULL, ALTER COLUMN arguments DROP NOT NULL;
ALTER TABLE action_request RENAME COLUMN arguments TO arguments_jsonb;
ALTER TABLE action_request RENAME COLUMN arguments_json TO arguments;
ALTER TABLE action_execution RENAME COLUMN result TO result_jsonb;
ALTER TABLE action_execution RENAME COLUMN result_json TO result;
ALTER TABLE action_execution RENAME COLUMN error TO error_jsonb;
ALTER TABLE action_execution RENAME COLUMN error_json TO error;

-- +goose Down
-- Roll back the binary on the expanded schema. A schema downgrade cannot represent every
-- new payload; fail the entire transaction if any live value cannot convert.
LOCK TABLE action_request, action_execution IN ACCESS EXCLUSIVE MODE;
UPDATE action_request SET arguments_jsonb = arguments::jsonb;
UPDATE action_execution SET result_jsonb = result::jsonb, error_jsonb = error::jsonb;
ALTER TABLE action_request RENAME COLUMN arguments TO arguments_json;
ALTER TABLE action_request RENAME COLUMN arguments_jsonb TO arguments;
ALTER TABLE action_request ALTER COLUMN arguments SET NOT NULL, ALTER COLUMN arguments_json DROP NOT NULL;
ALTER TABLE action_execution RENAME COLUMN result TO result_json;
ALTER TABLE action_execution RENAME COLUMN result_jsonb TO result;
ALTER TABLE action_execution RENAME COLUMN error TO error_json;
ALTER TABLE action_execution RENAME COLUMN error_jsonb TO error;
CREATE TRIGGER action_request_mirror_json BEFORE INSERT OR UPDATE OF arguments ON action_request
FOR EACH ROW EXECUTE FUNCTION action_request_mirror_json();
CREATE TRIGGER action_execution_mirror_json BEFORE INSERT OR UPDATE OF result, error ON action_execution
FOR EACH ROW EXECUTE FUNCTION action_execution_mirror_json();
