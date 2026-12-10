-- +goose Up
-- Deploy the writer that compares typed view state before applying this migration.
LOCK TABLE thread_entity IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER history_entity_mirror_json ON thread_entity;
ALTER TABLE thread_entity ALTER COLUMN state_json SET NOT NULL, ALTER COLUMN state DROP NOT NULL;
ALTER TABLE thread_entity RENAME COLUMN state TO state_jsonb;
ALTER TABLE thread_entity RENAME COLUMN state_json TO state;

-- +goose Down
-- The deployed compatible writer can roll back without downgrading data. A schema
-- downgrade is lossless only when every live value is representable as jsonb.
LOCK TABLE thread_entity IN ACCESS EXCLUSIVE MODE;
UPDATE thread_entity SET state_jsonb = state::jsonb;
ALTER TABLE thread_entity RENAME COLUMN state TO state_json;
ALTER TABLE thread_entity RENAME COLUMN state_jsonb TO state;
ALTER TABLE thread_entity ALTER COLUMN state SET NOT NULL, ALTER COLUMN state_json DROP NOT NULL;
CREATE TRIGGER history_entity_mirror_json BEFORE INSERT OR UPDATE OF state ON thread_entity
FOR EACH ROW EXECUTE FUNCTION history_entity_mirror_json();
