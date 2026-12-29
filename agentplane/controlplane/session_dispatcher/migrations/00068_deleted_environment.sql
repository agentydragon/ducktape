-- +goose Up
ALTER TABLE public.deleted_sandbox RENAME TO deleted_environment;
ALTER TABLE public.deleted_environment RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.deleted_environment RENAME CONSTRAINT deleted_sandbox_pkey TO deleted_environment_pkey;
-- Replicas still serving during the rollout record deletions through this name.
CREATE VIEW public.deleted_sandbox AS SELECT environment_uid AS sandbox_uid FROM public.deleted_environment;

-- +goose Down
DROP VIEW public.deleted_sandbox;
ALTER TABLE public.deleted_environment RENAME CONSTRAINT deleted_environment_pkey TO deleted_sandbox_pkey;
ALTER TABLE public.deleted_environment RENAME COLUMN environment_uid TO sandbox_uid;
ALTER TABLE public.deleted_environment RENAME TO deleted_sandbox;
