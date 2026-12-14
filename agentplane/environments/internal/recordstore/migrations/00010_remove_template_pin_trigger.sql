-- +goose Up
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS pin_sandbox_template ON sandbox_record;
DROP FUNCTION IF EXISTS pin_sandbox_template();
