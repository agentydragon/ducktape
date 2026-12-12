-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_record ALTER COLUMN object TYPE json USING object::json;
ALTER TABLE environment_template ALTER COLUMN spec TYPE json USING spec::json;
