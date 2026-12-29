-- +goose Up
-- Both the central sampler and Environment hosts lease their Session activity
-- watches here. Existing holders keep their lease and stream epoch.
ALTER TABLE public.sandbox_activity_watch RENAME TO session_activity_watch;
ALTER TABLE public.session_activity_watch RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.session_activity_watch RENAME CONSTRAINT sandbox_activity_watch_central_sampler_key TO session_activity_watch_central_sampler_key;
ALTER TABLE public.session_activity_watch RENAME CONSTRAINT sandbox_activity_watch_sandbox_uid_key TO session_activity_watch_environment_uid_key;
ALTER INDEX public.sandbox_activity_stream_epoch RENAME TO session_activity_stream_epoch;
CREATE VIEW public.sandbox_activity_watch AS
SELECT environment_uid AS sandbox_uid, holder, expires_at, stream_epoch, central_sampler FROM public.session_activity_watch;

-- +goose Down
DROP VIEW public.sandbox_activity_watch;
ALTER INDEX public.session_activity_stream_epoch RENAME TO sandbox_activity_stream_epoch;
ALTER TABLE public.session_activity_watch RENAME CONSTRAINT session_activity_watch_environment_uid_key TO sandbox_activity_watch_sandbox_uid_key;
ALTER TABLE public.session_activity_watch RENAME CONSTRAINT session_activity_watch_central_sampler_key TO sandbox_activity_watch_central_sampler_key;
ALTER TABLE public.session_activity_watch RENAME COLUMN environment_uid TO sandbox_uid;
ALTER TABLE public.session_activity_watch RENAME TO sandbox_activity_watch;
