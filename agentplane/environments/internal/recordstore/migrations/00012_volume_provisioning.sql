-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Never grant recovery authority retroactively to an unconfirmed create.
ALTER TABLE environment_volume ADD COLUMN provision_id uuid;
ALTER TABLE environment_volume ALTER COLUMN provision_id SET DEFAULT gen_random_uuid();

-- +goose Down
ALTER TABLE environment_volume DROP COLUMN provision_id;
