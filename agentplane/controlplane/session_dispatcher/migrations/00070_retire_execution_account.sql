-- +goose Up
-- All Dispatcher replicas must have stopped selecting these columns.
LOCK TABLE public.session IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.session WHERE execution_account_namespace IS NOT NULL
        OR execution_account_name IS NOT NULL OR execution_account_uid IS NOT NULL) THEN
        RAISE EXCEPTION 'Session execution account data remains';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE public.session
    DROP CONSTRAINT ck_session_opening_execution_account,
    DROP COLUMN execution_account_namespace,
    DROP COLUMN execution_account_name,
    DROP COLUMN execution_account_uid;
