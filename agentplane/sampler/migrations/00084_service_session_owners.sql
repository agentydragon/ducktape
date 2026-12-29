-- +goose Up
-- sampler_session_owner_kind already requires a service URI and an empty
-- account UID when service_spiffe_id is present. Fail on a retained account.
-- Older Sampler replicas still read and explicitly insert the empty column.
ALTER TABLE public.sampler_session
    ALTER COLUMN service_spiffe_id SET NOT NULL,
    ALTER COLUMN account_uid SET DEFAULT '';
