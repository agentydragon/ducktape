-- sqlc expands embed(session) into explicit column references. Stop selecting
-- these columns one rollout before the Dispatcher migration removes them.
ALTER TABLE public.session
    DROP COLUMN execution_account_namespace,
    DROP COLUMN execution_account_name,
    DROP COLUMN execution_account_uid;
