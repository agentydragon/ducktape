-- +goose Up
-- Every App replica uses the relations migrations 17 and 18 renamed.
DROP VIEW public.thread;
DROP VIEW public.command_notice_acknowledgement;
DROP VIEW public.execution_failure_acknowledgement;
DROP VIEW public.thread_draft_revision;
DROP VIEW public.thread_draft_replay;
