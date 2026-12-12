-- +goose Up
SET LOCAL lock_timeout = '5s';
-- An older writer can still insert and look up the text keys it supports.
ALTER TABLE environment_template_create_key
    DROP CONSTRAINT environment_template_create_key_pkey,
    ALTER COLUMN key DROP NOT NULL,
    ADD COLUMN key_bytes bytea,
    ADD CHECK (num_nonnulls(key, key_bytes) = 1),
    ADD CHECK (key_bytes IS NULL OR
        (octet_length(key_bytes) BETWEEN 1 AND 800 AND position(decode('00', 'hex') in key_bytes) > 0)),
    ADD UNIQUE NULLS NOT DISTINCT (name, caller, key, key_bytes);
