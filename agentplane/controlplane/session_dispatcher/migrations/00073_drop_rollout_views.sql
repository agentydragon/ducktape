-- +goose Up
-- Every Dispatcher replica uses the relations migrations 66, 68, 69 and 71 renamed.
DROP VIEW public.dispatcher_thread_id;
DROP VIEW public.historical_thread;
DROP VIEW public.historical_thread_watch_version;
DROP VIEW public.deleted_sandbox;
DROP VIEW public.sandbox_activity_watch;
DROP VIEW public.mailbox_entry;
