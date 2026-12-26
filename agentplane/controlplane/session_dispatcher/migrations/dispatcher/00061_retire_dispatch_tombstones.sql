-- +goose Up
-- Dispatcher retains commands when an Environment is deleted. All replicas
-- must have stopped deleting standalone commands and reading tombstones.
DROP TRIGGER keep_session_command_on_environment_deletion ON public.dispatch;
DROP FUNCTION public.keep_session_command_on_environment_deletion();
DROP TRIGGER dispatch_retain_deletion ON public.dispatch;
DROP FUNCTION public.dispatch_retain_deletion();

-- Refuse to discard evidence if a legacy writer returned. Hold the lock
-- through DROP and leave dispatch_watch_retention's cursor floor intact.
LOCK TABLE public.dispatch_tombstone IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.dispatch_tombstone) THEN
        RAISE EXCEPTION 'dispatch_tombstone still contains receipts; investigate legacy dispatch deletion before retiring tombstones';
    END IF;
END;
$$;
-- +goose StatementEnd
DROP TABLE public.dispatch_tombstone;
