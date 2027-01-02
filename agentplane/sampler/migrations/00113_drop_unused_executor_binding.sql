-- +goose Up
-- The removed command mode was never enabled. Refuse to discard any binding;
-- migration 111 added the empty target column and checks every new reference.
LOCK TABLE sampler_process, sampler_executor_binding IN ACCESS EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM sampler_executor_binding) THEN
        RAISE EXCEPTION 'targeted Sampler executor bindings must be reconciled before removing their schema'
            USING ERRCODE = '55000';
    END IF;
END;
$$;
-- +goose StatementEnd

ALTER TABLE sampler_process DROP COLUMN environment_uid;
DROP TABLE sampler_executor_binding;
