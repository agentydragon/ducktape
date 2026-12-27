-- +goose Up
-- Deploy only after every live and rollback writer omits bootstrap_utf8.
-- Check the small current inventory under the same lock as the drop.
LOCK TABLE environment_spec IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM environment_spec WHERE octet_length(bootstrap_utf8) > 0) THEN
        RAISE EXCEPTION 'environment_spec still contains launch scripts. Investigate before retiring bootstrap_utf8';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE environment_spec DROP COLUMN bootstrap_utf8;
