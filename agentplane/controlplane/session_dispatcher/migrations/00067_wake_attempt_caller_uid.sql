-- +goose Up
ALTER TABLE public.wake_attempt
    ALTER COLUMN caller_uid DROP DEFAULT,
    ADD CONSTRAINT wake_attempt_caller_uid_required CHECK (caller_uid <> '');
