-- +goose Up
-- Keep both budget histories and their uniqueness constraints in place.
ALTER TABLE public.wake_attempt RENAME TO identity_wake_reservation;
-- Old writers still supply routing fields. All readers lock and count by Identity UID.
ALTER TABLE public.identity_wake_reservation
    ALTER COLUMN caller_namespace SET DEFAULT '',
    ALTER COLUMN caller_name SET DEFAULT '';
ALTER TABLE public.identity_wake_reservation RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.identity_wake_reservation RENAME CONSTRAINT wake_attempt_pkey TO identity_wake_reservation_pkey;
ALTER TABLE public.identity_wake_reservation RENAME CONSTRAINT wake_attempt_caller_uid_required TO identity_wake_reservation_caller_uid_required;
ALTER INDEX public.ix_wake_attempt_caller_time RENAME TO ix_identity_wake_reservation_caller_time;
ALTER TABLE public.service_wake_attempt RENAME TO service_wake_reservation;
ALTER TABLE public.service_wake_reservation RENAME COLUMN sandbox_uid TO environment_uid;
ALTER TABLE public.service_wake_reservation RENAME CONSTRAINT service_wake_attempt_pkey TO service_wake_reservation_pkey;
ALTER INDEX public.ix_service_wake_attempt_time RENAME TO ix_service_wake_reservation_time;

-- Updatable projections for existing Dispatcher replicas, including expiry deletes.
CREATE VIEW public.wake_attempt AS
SELECT caller_namespace, caller_name, environment_uid AS sandbox_uid, wake_generation, attempted_at, caller_uid
FROM public.identity_wake_reservation;

CREATE VIEW public.service_wake_attempt AS
SELECT service_spiffe_id, environment_uid AS sandbox_uid, wake_generation, attempted_at
FROM public.service_wake_reservation;
